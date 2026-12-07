-- M11: the demo org (code 'demo') is regenerated nightly; only an org marked is_demo may be purged by that job.
ALTER TABLE orgs ADD COLUMN is_demo boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX orgs_one_demo ON orgs(is_demo) WHERE is_demo;

-- Store readiness: an owner can ask to delete the whole farm. After ACCOUNT_DELETION_GRACE the worker purges it
-- (orgs.Purge). Who asked is in audit_log (org.deletion_requested), not here.
ALTER TABLE orgs ADD COLUMN deletion_requested_at timestamptz;
CREATE INDEX orgs_deletion ON orgs(deletion_requested_at) WHERE deletion_requested_at IS NOT NULL;
