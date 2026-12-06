-- 0011: insights (M8). metric_facts = precomputed metrics (nightly + on-demand recompute of one entity;
-- dashboards read only this, RULES §13). alerts = anomaly/alert rule results (RULES §6), one open row per
-- (rule, dedupe key); the nightly job opens, refreshes and auto-resolves them. No personal data in either table
-- except alerts.title (generated from item/party/task names, which may name a person) and alerts.assignee_id.

CREATE TABLE metric_facts (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  period       text NOT NULL CHECK (period IN ('day','week','month','season','year')),
  period_key   text NOT NULL CHECK (length(period_key) <= 20),        -- '2026', '2026-03', '2026-kharif'
  level        text NOT NULL CHECK (level IN ('org','farm','block','field','plot','plant','batch','asset','person')),
  entity_id    uuid NOT NULL,
  key          text NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{1,40}$'),
  value        numeric,                                               -- null = cannot be computed (see missing)
  unit         text NOT NULL DEFAULT '',
  completeness numeric NOT NULL DEFAULT 1 CHECK (completeness BETWEEN 0 AND 1),
  missing      jsonb NOT NULL DEFAULT '[]',
  computed_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (org_id, period, period_key, level, entity_id, key)
);
CREATE INDEX metric_facts_entity ON metric_facts(org_id, level, entity_id, key, period_key);

CREATE TABLE alerts (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  rule         text NOT NULL CHECK (rule ~ '^[a-z][a-z0-9_]{1,40}$'),
  dedupe_key   text NOT NULL,                                         -- rule-specific, e.g. the item id
  severity     text NOT NULL CHECK (severity IN ('low','medium','high')),
  entity       text NOT NULL DEFAULT '',                              -- table name of the subject
  entity_id    uuid,
  title        text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
  params       jsonb NOT NULL DEFAULT '{}',                           -- evidence numbers
  module       text NOT NULL,                                         -- perm module that may see it (stock, budgets…)
  status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open','ack','resolved','muted')),
  assignee_id  uuid REFERENCES users(id) ON DELETE SET NULL,
  opened_at    timestamptz NOT NULL DEFAULT now(),
  resolved_at  timestamptz,
  version      int NOT NULL DEFAULT 1,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid
);
CREATE TRIGGER alerts_updated BEFORE UPDATE ON alerts FOR EACH ROW EXECUTE FUNCTION set_updated_at();
-- one live alert per subject; resolved ones are history
CREATE UNIQUE INDEX alerts_live ON alerts(org_id, rule, dedupe_key) WHERE status <> 'resolved';
CREATE INDEX alerts_list ON alerts(org_id, opened_at DESC, id DESC);
COMMENT ON COLUMN alerts.title IS 'pii=free_text(T1, copied party/task names) basis=contract retention=org+grace';
COMMENT ON COLUMN alerts.assignee_id IS 'pii=member_ref(T1) basis=contract retention=org+grace';

-- Per-org thresholds for the alert rules (RULES §6 "editable per org"); {} = defaults in internal/insights.
ALTER TABLE orgs ADD COLUMN alert_thresholds jsonb NOT NULL DEFAULT '{}';

-- New permission module "alerts" (perm.Registry). Pre-launch: give existing template roles what the templates give.
UPDATE roles SET permissions = permissions || ARRAY['alerts.view','alerts.edit'], version = version + 1
WHERE name IN ('Partner','Manager','Supervisor') AND NOT is_owner AND NOT ('alerts.view' = ANY(permissions));
UPDATE roles SET permissions = array_append(permissions, 'alerts.view'), version = version + 1
WHERE name IN ('Accountant','Viewer') AND NOT is_owner AND NOT ('alerts.view' = ANY(permissions));

-- The hourly insights job runs each org once per local day (after 01:00 org time).
ALTER TABLE orgs ADD COLUMN insights_run_on date;
