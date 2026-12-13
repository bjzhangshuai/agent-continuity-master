-- One activation clock per database, shared by all pods. Upgrades receive
-- the same evaluation window as new installations. Never reset on rollout.
CREATE TABLE IF NOT EXISTS deployment_license (
 singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
 deployment_id TEXT NOT NULL,
 started_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 signed_lease TEXT NOT NULL DEFAULT ''
);
INSERT INTO deployment_license (deployment_id)
VALUES ('acp_' || replace(gen_random_uuid()::text, '-', ''))
ON CONFLICT (singleton) DO NOTHING;
