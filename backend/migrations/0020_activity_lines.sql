-- 0020 (M10c-B4, TODOs 17/21/25/27/28/30): activity lines and costs.
-- activity_targets = the extra places of a multi-place record (the activity row keeps its first place; every
-- place must be on the same farm). activity_labour / activity_machine = who and what did the work; their cost is
-- frozen when the activity is done (like FIFO input cost) and cleared when it is reopened. Piece-rate labour
-- posts a wage_earned entry to the worker ledger when the activity is done (reversed when reopened/removed);
-- daily and monthly workers are paid from attendance, so their labour lines only carry cost.

CREATE TABLE activity_targets (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  activity_id uuid NOT NULL REFERENCES activities(id),
  farm_id     uuid NOT NULL REFERENCES farms(id),
  block_id    uuid, field_id uuid, plot_id uuid, plant_id uuid,
  created_at  timestamptz NOT NULL DEFAULT now(),
  deleted_at  timestamptz
);
CREATE INDEX activity_targets_activity ON activity_targets(activity_id) WHERE deleted_at IS NULL;
CREATE INDEX activity_targets_field ON activity_targets(org_id, field_id) WHERE deleted_at IS NULL;

-- Every place of an activity: its own row plus the extra targets (PHI/REI overlap, input use per acre).
CREATE VIEW activity_places AS
  SELECT a.id AS activity_id, a.org_id, a.farm_id, a.block_id, a.field_id, a.plot_id, a.plant_id FROM activities a
  UNION ALL
  SELECT t.activity_id, t.org_id, t.farm_id, t.block_id, t.field_id, t.plot_id, t.plant_id FROM activity_targets t WHERE t.deleted_at IS NULL;

-- Which wage_earned entry an activity's labour line posted (and its reversal).
ALTER TABLE worker_ledger ADD COLUMN activity_id uuid REFERENCES activities(id);

CREATE TABLE activity_labour (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  activity_id uuid NOT NULL REFERENCES activities(id),
  person_id   uuid NOT NULL REFERENCES people(id),
  hours       numeric CHECK (hours > 0 AND hours <= 24),
  units       numeric CHECK (units > 0),                 -- piece work (crates, trees, kg…)
  amount      numeric CHECK (amount >= 0),               -- agreed pay for this work (overrides the wage rate)
  cost        numeric,                                   -- frozen when the activity is done
  ledger_id   uuid REFERENCES worker_ledger(id),         -- wage_earned posted for piece-rate workers
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  deleted_at  timestamptz,
  CHECK (hours IS NOT NULL OR units IS NOT NULL OR amount IS NOT NULL)
);
CREATE INDEX activity_labour_activity ON activity_labour(activity_id) WHERE deleted_at IS NULL;
CREATE INDEX activity_labour_person ON activity_labour(org_id, person_id) WHERE deleted_at IS NULL;
COMMENT ON COLUMN activity_labour.person_id IS 'pii=reference(person) basis=contract retention=org+grace';
COMMENT ON COLUMN activity_labour.hours IS 'pii=employment(work time) basis=contract retention=org+grace';
COMMENT ON COLUMN activity_labour.units IS 'pii=employment(piece output) basis=contract retention=org+grace';
COMMENT ON COLUMN activity_labour.amount IS 'pii=financial(pay) basis=contract retention=org+grace';
COMMENT ON COLUMN activity_labour.cost IS 'pii=financial(pay) basis=contract retention=org+grace';

CREATE TABLE activity_machine (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id          uuid NOT NULL REFERENCES orgs(id),
  activity_id     uuid NOT NULL REFERENCES activities(id),
  asset_id        uuid NOT NULL REFERENCES assets(id),
  hours           numeric CHECK (hours > 0 AND hours <= 24),
  meter_start     numeric CHECK (meter_start >= 0),
  meter_end       numeric CHECK (meter_end >= 0),
  fuel_l          numeric CHECK (fuel_l > 0),
  area_covered_m2 numeric CHECK (area_covered_m2 > 0),
  cost            numeric,                                -- frozen when the activity is done
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  deleted_at      timestamptz,
  CHECK (meter_start IS NULL OR meter_end IS NULL OR meter_end >= meter_start)
);
CREATE INDEX activity_machine_activity ON activity_machine(activity_id) WHERE deleted_at IS NULL;
CREATE INDEX activity_machine_asset ON activity_machine(org_id, asset_id) WHERE deleted_at IS NULL;

-- Energy/fuel/water lines may carry what they cost; else the org's rate (cost_settings) prices them.
ALTER TABLE activity_resources ADD COLUMN cost numeric CHECK (cost >= 0);

-- Machine cost per hour (hire rate or own estimate); without it, depreciation per hour is used.
ALTER TABLE assets ADD COLUMN hourly_rate numeric CHECK (hourly_rate >= 0);

-- cost_settings: {overheads_share bool, energy_rate per kWh, fuel_rate per l, water_rate per kl,
-- machine_hours_per_year}. alerts_evening_on: last org-local day the 6 pm alert pass ran.
ALTER TABLE orgs ADD COLUMN cost_settings jsonb NOT NULL DEFAULT '{}'::jsonb,
                 ADD COLUMN alerts_evening_on date;
