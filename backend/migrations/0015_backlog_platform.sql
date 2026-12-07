-- 0015: backlog batch B1 (platform). Per-org ingest rate counters shared by every API instance (one row per org
-- and minute, swept after an hour). No personal data.
CREATE UNLOGGED TABLE ingest_counters (
  org_id uuid NOT NULL,
  minute timestamptz NOT NULL,
  n      int NOT NULL,
  PRIMARY KEY (org_id, minute)
);
