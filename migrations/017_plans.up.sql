BEGIN;
-- A policy applies to the entire deployment. Confirmed invoice snapshots are immutable.
CREATE TABLE plan_policy(singleton boolean PRIMARY KEY CHECK(singleton), free jsonb NOT NULL, test_mode boolean NOT NULL);
INSERT INTO plan_policy VALUES(true,'{"daily_messages":10,"cloud_bytes":67108864,"bytes_per_second":524288,"daily_bot_replies":3,"bot_roles":["assistant","companion"],"bot_models":["basic"]}',true);
CREATE TABLE plan_grants(
 invoice_id text PRIMARY KEY REFERENCES billing_documents(invoice_id), scope text NOT NULL,
 test_mode boolean NOT NULL, active boolean NOT NULL, starts_at timestamptz NOT NULL, expires_at timestamptz NOT NULL,
 snapshot jsonb NOT NULL, spent bigint NOT NULL DEFAULT 0 CHECK(spent>=0)
);
CREATE INDEX plan_grants_active ON plan_grants(scope,test_mode,expires_at) WHERE active;
CREATE TABLE plan_daily(scope text NOT NULL, day date NOT NULL, messages bigint NOT NULL DEFAULT 0, replies bigint NOT NULL DEFAULT 0, PRIMARY KEY(scope,day));
CREATE TABLE plan_storage(scope text PRIMARY KEY, reserved bigint NOT NULL CHECK(reserved>=0));
CREATE TABLE plan_transfer(scope text PRIMARY KEY, next_at timestamptz NOT NULL);
CREATE INDEX bot_turns_task ON workflow_operations(resource_id,updated_at DESC) WHERE kind='bot' AND status='completed';
CREATE FUNCTION plan_scope(a text,o text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
 SELECT CASE WHEN COALESCE(o,'')='' THEN 'account:'||a ELSE 'org:'||o END
$$;
-- Include existing retained and pending versions without blocking reads on downgrade.
INSERT INTO plan_storage SELECT scope,sum(size) FROM (
 SELECT plan_scope(account_id,organization_id) scope,size FROM archive_jobs WHERE source_kind='artifact' AND deleted_at IS NULL
 UNION ALL SELECT plan_scope(t.account_id,t.organization_id),a.size FROM artifact_versions a JOIN tasks t USING(task_id) WHERE storage_reference LIKE 's3://%'
) x GROUP BY scope;
ALTER TABLE archive_jobs ADD COLUMN plan_covered boolean NOT NULL DEFAULT false;
ALTER TABLE archive_jobs ALTER COLUMN plan_covered SET DEFAULT true;
CREATE FUNCTION plan_capacity() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k text; cap numeric; total bigint;
BEGIN
 IF TG_TABLE_NAME='archive_jobs' THEN
  IF NEW.source_kind<>'artifact' THEN RETURN NEW; END IF;
  k:=plan_scope(NEW.account_id,NEW.organization_id);
  IF TG_OP='UPDATE' THEN
    IF OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN
     UPDATE plan_storage SET reserved=reserved-OLD.size WHERE scope=k;
    END IF;
    RETURN NEW;
  END IF;
 ELSE
  IF NEW.storage_reference NOT LIKE 's3://%' THEN RETURN NEW; END IF;
  SELECT plan_scope(account_id,organization_id) INTO k FROM tasks WHERE task_id=NEW.task_id;
 END IF;
 SELECT (p.free->>'cloud_bytes')::bigint + COALESCE((SELECT sum((g.snapshot->'benefits'->>'cloud_bytes')::bigint) FROM plan_grants g
 WHERE g.scope=k AND g.active AND g.test_mode=p.test_mode AND g.starts_at<=now() AND g.expires_at>now()),0)
 INTO STRICT cap FROM plan_policy p WHERE singleton;
 INSERT INTO plan_storage VALUES(k,NEW.size) ON CONFLICT(scope) DO UPDATE SET reserved=plan_storage.reserved+EXCLUDED.reserved RETURNING reserved INTO total;
 IF cap IS NULL OR total>cap THEN RAISE EXCEPTION 'cloud_quota_exceeded' USING ERRCODE='P0001'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER plan_archive AFTER INSERT OR UPDATE OF deleted_at ON archive_jobs FOR EACH ROW EXECUTE FUNCTION plan_capacity();
CREATE TRIGGER plan_direct_s3 AFTER INSERT ON artifact_versions FOR EACH ROW EXECUTE FUNCTION plan_capacity();
INSERT INTO schema_migrations(version) VALUES('017_plans') ON CONFLICT DO NOTHING;
COMMIT;
