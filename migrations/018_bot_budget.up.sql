BEGIN;
ALTER TABLE plan_daily ADD COLUMN model_tokens bigint NOT NULL DEFAULT 0 CHECK(model_tokens>=0),
 ADD COLUMN cost_micros bigint NOT NULL DEFAULT 0 CHECK(cost_micros>=0);
-- Preserve existing values when upgrading an older deployment.
UPDATE plan_policy SET free='{"bot_slots":1,"group_slots":0,"daily_tokens":30000,"daily_cost_micros":100000}'::jsonb || free WHERE singleton;
INSERT INTO schema_migrations(version) VALUES ('018_bot_budget') ON CONFLICT DO NOTHING;
COMMIT;
