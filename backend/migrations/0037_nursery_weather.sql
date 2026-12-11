-- M13-B5: nursery batches & weather damage (DATA_MODEL "M13", RULES §17 Nursery / Weather damage).
-- Nursery: a batch of seedlings raised on a farm (optionally in a nursery feature) from seed issued out of stock.
-- Its history is nursery_logs (germinated / ready counts observed, culled / transplanted / sold added up, inputs
-- issued from stock, other costs, stage notes); the batch's counts and cost are caches rebuilt from the logs on
-- every write. Transplanting moves plants into a crop batch carrying their cost as planting material; selling
-- makes a lot of seedlings (lots.nursery_batch_id) that is sold through the normal sale flow.
-- Weather damage: incidents gain event + start/end dates (the weather_daily days they cover) and incident_impacts
-- (what was hit: field/plot/crop batch/animal group/asset/feature, area %, qty lost, estimated loss), read by the
-- crop batch metrics (weather_loss) and by insurance claims (finance_records.incident_id).

-- ---------------------------------------------------------------- nursery
CREATE TABLE nursery_batches (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  code           text NOT NULL,
  farm_id        uuid NOT NULL REFERENCES farms(id),
  feature_id     uuid REFERENCES features(id),                       -- the nursery / polyhouse
  crop_id        uuid NOT NULL REFERENCES catalog_items(id),
  variety_id     uuid REFERENCES catalog_items(id),
  sown_on        date NOT NULL,
  trays          int CHECK (trays BETWEEN 0 AND 1000000),
  cells_per_tray int CHECK (cells_per_tray BETWEEN 1 AND 2000),
  sown           int NOT NULL CHECK (sown BETWEEN 1 AND 100000000),
  -- caches rebuilt from nursery_logs
  germinated     int CHECK (germinated >= 0),
  culled         int NOT NULL DEFAULT 0 CHECK (culled >= 0),
  ready          int CHECK (ready >= 0),
  transplanted   int NOT NULL DEFAULT 0 CHECK (transplanted >= 0),
  sold           int NOT NULL DEFAULT 0 CHECK (sold >= 0),
  cost           numeric NOT NULL DEFAULT 0 CHECK (cost >= 0),
  status         text NOT NULL DEFAULT 'active' CHECK (status IN ('active','closed')),
  notes          text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  device_time    timestamptz,
  deleted_at     timestamptz,
  search         tsvector GENERATED ALWAYS AS (to_tsvector('simple', code)) STORED,
  UNIQUE (org_id, code)
);
CREATE TRIGGER nursery_batches_updated BEFORE UPDATE ON nursery_batches FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX nursery_batches_list ON nursery_batches(org_id, sown_on DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX nursery_batches_search ON nursery_batches USING gin(search);
COMMENT ON COLUMN nursery_batches.notes IS 'pii=free_text(T1, may name people) basis=contract retention=org+grace';

CREATE TABLE nursery_logs (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  batch_id      uuid NOT NULL REFERENCES nursery_batches(id),
  date          date NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('germinated','culled','ready','transplanted','sold','input','cost','stage')),
  qty           int CHECK (qty BETWEEN 0 AND 100000000),               -- plants (counts / moved)
  item_id       uuid REFERENCES items(id),                             -- input: issued from stock
  item_qty      numeric CHECK (item_qty > 0),
  stock_move_id uuid REFERENCES stock_moves(id),
  amount        numeric CHECK (amount >= 0 AND amount <= 1e12),        -- input: issue cost; cost: typed
  unit_cost     numeric CHECK (unit_cost >= 0),                        -- transplanted/sold: cost per plant carried
  crop_batch_id uuid REFERENCES crop_batches(id),                      -- transplanted into
  lot_id        uuid REFERENCES lots(id),                              -- sold as this seedling lot
  stage         text NOT NULL DEFAULT '' CHECK (length(stage) <= 60),
  notes         text NOT NULL DEFAULT '' CHECK (length(notes) <= 1000),
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  CHECK (kind NOT IN ('germinated','culled','ready','transplanted','sold') OR qty IS NOT NULL),
  CHECK (kind <> 'input' OR (item_id IS NOT NULL AND item_qty IS NOT NULL)),
  CHECK (kind <> 'cost' OR amount IS NOT NULL),
  CHECK (kind <> 'transplanted' OR crop_batch_id IS NOT NULL)
);
CREATE INDEX nursery_logs_batch ON nursery_logs(org_id, batch_id, date, created_at) WHERE deleted_at IS NULL;
CREATE INDEX nursery_logs_crop_batch ON nursery_logs(crop_batch_id) WHERE crop_batch_id IS NOT NULL AND deleted_at IS NULL;
COMMENT ON COLUMN nursery_logs.notes IS 'pii=free_text(T1, may name people) basis=contract retention=org+grace';

ALTER TABLE lots ADD COLUMN nursery_batch_id uuid REFERENCES nursery_batches(id);   -- a lot of seedlings

-- ---------------------------------------------------------------- weather damage
ALTER TABLE incidents ADD COLUMN event text CHECK (event IN ('frost','hail','heat','cold','flood','drought','wind',
  'cyclone','lightning','heavy_rain'));
ALTER TABLE incidents ADD COLUMN start_on date;
ALTER TABLE incidents ADD COLUMN end_on date;

CREATE TABLE incident_impacts (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  incident_id uuid NOT NULL REFERENCES incidents(id),
  target_type text NOT NULL CHECK (target_type IN ('field','plot','crop_batch','animal_group','asset','feature')),
  target_id   uuid NOT NULL,
  area_pct    numeric CHECK (area_pct > 0 AND area_pct <= 100),
  qty_lost    numeric CHECK (qty_lost > 0 AND qty_lost <= 1e12),
  unit        text REFERENCES units(code),
  est_loss    numeric CHECK (est_loss >= 0 AND est_loss <= 1e12),
  est_source  text CHECK (est_source IN ('typed','sales')),             -- sales: qty × the crop's latest sale price
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 1000),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz
  -- area_pct or qty_lost, and a unit with qty_lost: checked in the write transaction (field errors, not a 500)
);
CREATE TRIGGER incident_impacts_updated BEFORE UPDATE ON incident_impacts FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX incident_impacts_incident ON incident_impacts(org_id, incident_id) WHERE deleted_at IS NULL;
CREATE INDEX incident_impacts_target ON incident_impacts(org_id, target_type, target_id) WHERE deleted_at IS NULL;
COMMENT ON COLUMN incident_impacts.notes IS 'pii=free_text(T1, may name people) basis=contract retention=org+grace';
