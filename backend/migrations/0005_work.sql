-- 0005_work: crops & observations + the activity ledger (DATA_MODEL.md §Crops & observations, §Work); drops the
-- kit's `notes` reference module (the add-entity skill now copies internal/work).
-- Every row has one target place: farm_id is required, block/field/plot/plant ids are copies the server derives
-- from the most specific id the client sends (so perm.ScopeSQL and sync filter without joins).
-- Activity lines (inputs/labour/machine/resources) arrive with stock (M4), people (M5) and assets (M7).

DROP TABLE IF EXISTS notes;

-- "Today" and schedule dates are the org's local day (country time zone).
ALTER TABLE countries ADD COLUMN timezone text NOT NULL DEFAULT 'UTC';
UPDATE countries SET timezone = 'Asia/Kolkata' WHERE code = 'IN';

-- ---------------------------------------------------------------- lookups used here
INSERT INTO lookup_lists(key, names) VALUES
 ('activity_type',   '{"en":"Activity type","hi":"कार्य प्रकार"}'),
 ('planting_method', '{"en":"Planting method","hi":"रोपण विधि"}');

INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('activity_type','land_prep','{"en":"Land preparation","hi":"भूमि तैयारी"}',1),
 ('activity_type','sowing','{"en":"Sowing / planting","hi":"बुवाई / रोपण"}',2),
 ('activity_type','irrigation','{"en":"Irrigation","hi":"सिंचाई"}',3),
 ('activity_type','fertigation','{"en":"Fertigation","hi":"फर्टिगेशन"}',4),
 ('activity_type','fertiliser','{"en":"Fertiliser","hi":"खाद"}',5),
 ('activity_type','spray','{"en":"Spray","hi":"छिड़काव"}',6),
 ('activity_type','pruning','{"en":"Pruning","hi":"छंटाई"}',7),
 ('activity_type','weeding','{"en":"Weeding","hi":"निराई"}',8),
 ('activity_type','harvest','{"en":"Harvest","hi":"कटाई"}',9),
 ('activity_type','repair','{"en":"Repair","hi":"मरम्मत"}',10),
 ('activity_type','machine_work','{"en":"Machine work","hi":"मशीन कार्य"}',11),
 ('activity_type','soil_sample','{"en":"Soil sample","hi":"मिट्टी नमूना"}',12),
 ('activity_type','scouting','{"en":"Scouting","hi":"निरीक्षण"}',13),
 ('activity_type','other','{"en":"Other","hi":"अन्य"}',99),
 ('planting_method','direct_seed','{"en":"Direct seeding","hi":"सीधी बुवाई"}',1),
 ('planting_method','transplant','{"en":"Transplanting","hi":"रोपाई"}',2),
 ('planting_method','grafted_sapling','{"en":"Grafted sapling","hi":"कलमी पौधा"}',3),
 ('planting_method','cutting','{"en":"Cutting","hi":"कलम"}',4),
 ('planting_method','tissue_culture','{"en":"Tissue culture","hi":"ऊतक संवर्धन"}',5);

-- ---------------------------------------------------------------- crop batches
CREATE TABLE crop_batches (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id           uuid NOT NULL REFERENCES orgs(id),
  farm_id          uuid NOT NULL REFERENCES farms(id),
  name             text NOT NULL DEFAULT '' CHECK (length(name) <= 120),
  crop_id          uuid NOT NULL REFERENCES catalog_items(id),
  variety_id       uuid REFERENCES catalog_items(id),
  season           uuid REFERENCES lookup_values(id),
  year             int NOT NULL CHECK (year BETWEEN 1950 AND 2200),
  start_date       date NOT NULL,
  planting_method  uuid REFERENCES lookup_values(id),
  expected_harvest date,
  end_date         date,
  status           text NOT NULL DEFAULT 'active' CHECK (status IN ('planned','active','harvesting','closed')),
  perennial        boolean NOT NULL DEFAULT false,
  planting_material jsonb NOT NULL DEFAULT '{}',        -- {source, qty, unit, cost, seed_lot}
  expected_yield_kg numeric CHECK (expected_yield_kg >= 0),
  target_yield_kg   numeric CHECK (target_yield_kg >= 0),
  notes            text NOT NULL DEFAULT '',
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL DEFAULT now(),
  created_by       uuid,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  updated_by       uuid,
  device_time      timestamptz,
  deleted_at       timestamptz,
  search           tsvector GENERATED ALWAYS AS (to_tsvector('simple', name)) STORED
);
CREATE TRIGGER crop_batches_updated BEFORE UPDATE ON crop_batches FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX crop_batches_org ON crop_batches(org_id, start_date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX crop_batches_sync ON crop_batches(org_id, updated_at);
CREATE INDEX crop_batches_search ON crop_batches USING gin(search);

-- Same crop in many fields = one batch with many areas (or many batches when variety/date differ).
CREATE TABLE batch_areas (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  batch_id    uuid NOT NULL REFERENCES crop_batches(id),
  farm_id     uuid NOT NULL REFERENCES farms(id),
  block_id    uuid NOT NULL REFERENCES blocks(id),
  field_id    uuid NOT NULL REFERENCES fields(id),
  plot_id     uuid REFERENCES plots(id),
  area_m2     numeric CHECK (area_m2 > 0),
  plant_count int CHECK (plant_count >= 0),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz
);
CREATE TRIGGER batch_areas_updated BEFORE UPDATE ON batch_areas FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX batch_areas_batch ON batch_areas(org_id, batch_id) WHERE deleted_at IS NULL;
CREATE INDEX batch_areas_field ON batch_areas(org_id, field_id) WHERE deleted_at IS NULL;
CREATE INDEX batch_areas_sync ON batch_areas(org_id, updated_at);

ALTER TABLE plants ADD CONSTRAINT plants_crop_batch_fk FOREIGN KEY (crop_batch_id) REFERENCES crop_batches(id) NOT VALID;

-- ---------------------------------------------------------------- stage logs
CREATE TABLE stage_logs (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  batch_id    uuid NOT NULL REFERENCES crop_batches(id),
  farm_id     uuid NOT NULL REFERENCES farms(id),
  block_id    uuid, field_id uuid, plot_id uuid, plant_id uuid,
  stage       uuid NOT NULL REFERENCES lookup_values(id),
  date        date NOT NULL,
  condition   smallint CHECK (condition BETWEEN 0 AND 4),
  measures    jsonb NOT NULL DEFAULT '{}',
  source      text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes       text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER stage_logs_updated BEFORE UPDATE ON stage_logs FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX stage_logs_batch ON stage_logs(org_id, batch_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX stage_logs_sync ON stage_logs(org_id, updated_at);

-- ---------------------------------------------------------------- schedules (recurring task templates)
CREATE TABLE schedules (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  farm_id       uuid NOT NULL REFERENCES farms(id),
  block_id      uuid, field_id uuid, plot_id uuid, plant_id uuid,
  title         text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  type          uuid NOT NULL REFERENCES lookup_values(id),
  priority      text NOT NULL DEFAULT 'normal' CHECK (priority IN ('low','normal','high','urgent')),
  assignee_id   uuid REFERENCES users(id) ON DELETE SET NULL,
  crop_batch_id uuid REFERENCES crop_batches(id),
  rrule         jsonb NOT NULL,                          -- {freq: daily|weekly|every_n_days, interval, weekdays[1..7]}
  next_run      date NOT NULL,
  until_date    date,
  active        boolean NOT NULL DEFAULT true,
  notes         text NOT NULL DEFAULT '',
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', title)) STORED
);
CREATE TRIGGER schedules_updated BEFORE UPDATE ON schedules FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX schedules_due ON schedules(next_run) WHERE active AND deleted_at IS NULL;
CREATE INDEX schedules_org ON schedules(org_id, title, id) WHERE deleted_at IS NULL;
CREATE INDEX schedules_sync ON schedules(org_id, updated_at);
CREATE INDEX schedules_search ON schedules USING gin(search);

-- ---------------------------------------------------------------- activities (planned tasks and done work)
CREATE TABLE activities (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id          uuid NOT NULL REFERENCES orgs(id),
  farm_id         uuid NOT NULL REFERENCES farms(id),
  block_id        uuid, field_id uuid, plot_id uuid, plant_id uuid,
  type            uuid NOT NULL REFERENCES lookup_values(id),
  title           text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
  crop_batch_id   uuid REFERENCES crop_batches(id),
  assignee_id     uuid REFERENCES users(id) ON DELETE SET NULL,
  priority        text NOT NULL DEFAULT 'normal' CHECK (priority IN ('low','normal','high','urgent')),
  due_at          timestamptz,
  status          text NOT NULL DEFAULT 'todo' CHECK (status IN ('todo','in_progress','done','cancelled','blocked')),
  done_at         timestamptz,
  approval_status text NOT NULL DEFAULT 'none' CHECK (approval_status IN ('none','pending','approved','rejected')),
  schedule_id     uuid REFERENCES schedules(id),
  run_date        date,                                  -- the schedule occurrence (unique per schedule)
  sop_id          uuid,                                  -- → knowledge (M9)
  chem            jsonb NOT NULL DEFAULT '{}',           -- {product_id, dose, dose_unit, dilution, method, target_subject_id, rei_days, phi_days, ppe_confirmed, weather}
  source          text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes           text NOT NULL DEFAULT '',
  version         int NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  updated_at      timestamptz NOT NULL DEFAULT now(),
  updated_by      uuid,
  device_time     timestamptz,
  deleted_at      timestamptz,
  search          tsvector GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || notes)) STORED,
  UNIQUE (schedule_id, run_date)
);
CREATE TRIGGER activities_updated BEFORE UPDATE ON activities FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX activities_due ON activities(org_id, due_at, id) WHERE deleted_at IS NULL;
CREATE INDEX activities_open_assignee ON activities(org_id, assignee_id, due_at) WHERE deleted_at IS NULL AND status IN ('todo','in_progress','blocked');
CREATE INDEX activities_updated_idx ON activities(org_id, updated_at DESC, id DESC);
CREATE INDEX activities_batch ON activities(org_id, crop_batch_id) WHERE deleted_at IS NULL;
CREATE INDEX activities_field ON activities(org_id, field_id) WHERE deleted_at IS NULL;
CREATE INDEX activities_search ON activities USING gin(search);
CREATE INDEX activities_title_trgm ON activities USING gin(title gin_trgm_ops);

-- ---------------------------------------------------------------- observations (scouting)
CREATE TABLE observations (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  farm_id       uuid NOT NULL REFERENCES farms(id),
  block_id      uuid, field_id uuid, plot_id uuid, plant_id uuid,
  date          date NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('pest','disease','weed','nutrient','health','growth','flowering','fruit','damage','weather')),
  subject_id    uuid REFERENCES catalog_items(id),
  severity      smallint CHECK (severity BETWEEN 0 AND 4),
  count         int CHECK (count >= 0),
  measures      jsonb NOT NULL DEFAULT '{}',
  crop_batch_id uuid REFERENCES crop_batches(id),
  follow_up_id  uuid REFERENCES activities(id),
  open          boolean NOT NULL DEFAULT true,
  source        text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes         text NOT NULL DEFAULT '',
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', notes)) STORED
);
CREATE TRIGGER observations_updated BEFORE UPDATE ON observations FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX observations_date ON observations(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX observations_field ON observations(org_id, field_id) WHERE deleted_at IS NULL;
CREATE INDEX observations_sync ON observations(org_id, updated_at);
CREATE INDEX observations_search ON observations USING gin(search);
COMMENT ON COLUMN observations.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';
COMMENT ON COLUMN activities.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';
COMMENT ON COLUMN activities.assignee_id IS 'pii=reference(user) basis=contract retention=org+grace';
