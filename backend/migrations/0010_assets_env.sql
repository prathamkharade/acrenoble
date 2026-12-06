-- 0010_assets_env: assets (machines, pumps, tools), maintenance plans that generate service tasks
-- by hours or days, breakdowns, meters + readings (manual now, sensors in M10), irrigation water
-- per activity, shared weather points (OpenWeatherMap) + daily weather (api or manual), and
-- soil/water lab tests (DATA_MODEL.md §Assets, resources, environment). No personal data columns:
-- operators are users referenced by id; weather points are a rounded ≈11 km grid with no org link,
-- and the geocode cache stores only a hash of the place query, never the text.

INSERT INTO lookup_lists(key, names) VALUES
 ('asset_type', '{"en":"Asset type","hi":"संपत्ति प्रकार"}'),
 ('test_param', '{"en":"Test parameter","hi":"परीक्षण मानक"}');
INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('asset_type','tractor','{"en":"Tractor","hi":"ट्रैक्टर"}',1),
 ('asset_type','sprayer','{"en":"Sprayer","hi":"स्प्रेयर"}',2),
 ('asset_type','pump','{"en":"Pump","hi":"पंप"}',3),
 ('asset_type','generator','{"en":"Generator","hi":"जनरेटर"}',4),
 ('asset_type','vehicle','{"en":"Vehicle","hi":"वाहन"}',5),
 ('asset_type','implement','{"en":"Implement","hi":"कृषि यंत्र"}',6),
 ('asset_type','tool','{"en":"Tool","hi":"औज़ार"}',7),
 ('asset_type','other','{"en":"Other","hi":"अन्य"}',99),
 ('test_param','ph','{"en":"pH","hi":"पीएच"}',1),
 ('test_param','ec','{"en":"EC (dS/m)","hi":"ईसी (dS/m)"}',2),
 ('test_param','oc','{"en":"Organic carbon (%)","hi":"जैविक कार्बन (%)"}',3),
 ('test_param','n','{"en":"Nitrogen (kg/ha)","hi":"नाइट्रोजन (kg/ha)"}',4),
 ('test_param','p','{"en":"Phosphorus (kg/ha)","hi":"फास्फोरस (kg/ha)"}',5),
 ('test_param','k','{"en":"Potassium (kg/ha)","hi":"पोटाश (kg/ha)"}',6),
 ('test_param','s','{"en":"Sulphur (ppm)","hi":"सल्फर (ppm)"}',7),
 ('test_param','zn','{"en":"Zinc (ppm)","hi":"जिंक (ppm)"}',8),
 ('test_param','fe','{"en":"Iron (ppm)","hi":"आयरन (ppm)"}',9),
 ('test_param','b','{"en":"Boron (ppm)","hi":"बोरॉन (ppm)"}',10),
 ('test_param','tds','{"en":"TDS (mg/l)","hi":"टीडीएस (mg/l)"}',11),
 ('test_param','hardness','{"en":"Hardness (mg/l)","hi":"कठोरता (mg/l)"}',12),
 ('test_param','sar','{"en":"SAR","hi":"एसएआर"}',13),
 ('test_param','chloride','{"en":"Chloride (mg/l)","hi":"क्लोराइड (mg/l)"}',14),
 ('activity_type','maintenance','{"en":"Maintenance / service","hi":"रखरखाव / सर्विस"}',10);

INSERT INTO units(code, kind, names, to_base, country_code) VALUES
 ('m3', 'volume', '{"en":"Cubic metre","hi":"घन मीटर"}', 1000, NULL),
 ('mm', 'length', '{"en":"Millimetre","hi":"मिलीमीटर"}', 0.001, NULL);

-- ---------------------------------------------------------------- assets
CREATE TABLE assets (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id          uuid NOT NULL REFERENCES orgs(id),
  farm_id         uuid NOT NULL REFERENCES farms(id),
  type            uuid NOT NULL REFERENCES lookup_values(id),
  name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  model_id        uuid REFERENCES catalog_items(id),
  code            text NOT NULL DEFAULT '' CHECK (length(code) <= 40),
  serial          text NOT NULL DEFAULT '' CHECK (length(serial) <= 80),
  registration_no text NOT NULL DEFAULT '' CHECK (length(registration_no) <= 40),
  purchase_on     date,
  purchase_id     uuid REFERENCES purchases(id),
  cost            numeric CHECK (cost >= 0),
  warranty_until  date,
  insurance_until date,
  useful_life_y   numeric CHECK (useful_life_y > 0),
  status          text NOT NULL DEFAULT 'active' CHECK (status IN ('active','in_repair','idle','sold','scrapped')),
  feature_id      uuid REFERENCES features(id),            -- home (shed, pump house…)
  hour_meter      numeric NOT NULL DEFAULT 0 CHECK (hour_meter >= 0),
  operator_id     uuid REFERENCES users(id) ON DELETE SET NULL,
  pooled_qty      int CHECK (pooled_qty > 0),              -- tools kept as a count
  notes           text NOT NULL DEFAULT '',
  version         int NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  updated_at      timestamptz NOT NULL DEFAULT now(),
  updated_by      uuid,
  device_time     timestamptz,
  deleted_at      timestamptz,
  search          tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || code || ' ' || registration_no)) STORED
);
CREATE TRIGGER assets_updated BEFORE UPDATE ON assets FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX assets_name ON assets(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX assets_updated_idx ON assets(org_id, updated_at DESC, id DESC);
CREATE INDEX assets_search ON assets USING gin(search);
CREATE INDEX assets_name_trgm ON assets USING gin(name gin_trgm_ops);
ALTER TABLE features ADD CONSTRAINT features_asset_fk FOREIGN KEY (asset_id) REFERENCES assets(id);

-- A plan is due when hour_meter − last_done_hours ≥ every_hours − lead_hours, or when
-- today ≥ last_done_on + every_days − lead_days. Due → one open maintenance activity.
CREATE TABLE maintenance_plans (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id           uuid NOT NULL REFERENCES orgs(id),
  asset_id         uuid NOT NULL REFERENCES assets(id),
  name             text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  every_hours      numeric CHECK (every_hours > 0),
  every_days       int CHECK (every_days > 0),
  lead_hours       numeric NOT NULL DEFAULT 0 CHECK (lead_hours >= 0),
  lead_days        int NOT NULL DEFAULT 0 CHECK (lead_days >= 0),
  checklist        text[] NOT NULL DEFAULT '{}',
  assignee_id      uuid REFERENCES users(id) ON DELETE SET NULL,
  last_done_on     date,
  last_done_hours  numeric,
  open_activity_id uuid REFERENCES activities(id),
  active           boolean NOT NULL DEFAULT true,
  notes            text NOT NULL DEFAULT '',
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL DEFAULT now(),
  created_by       uuid,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  updated_by       uuid,
  deleted_at       timestamptz,
  CHECK (every_hours IS NOT NULL OR every_days IS NOT NULL)
);
CREATE TRIGGER maintenance_plans_updated BEFORE UPDATE ON maintenance_plans FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX maintenance_plans_asset ON maintenance_plans(org_id, asset_id) WHERE deleted_at IS NULL;

ALTER TABLE activities ADD COLUMN asset_id uuid REFERENCES assets(id),
                       ADD COLUMN maintenance_plan_id uuid REFERENCES maintenance_plans(id);
CREATE INDEX activities_asset ON activities(org_id, asset_id) WHERE asset_id IS NOT NULL;

CREATE TABLE breakdowns (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  asset_id       uuid NOT NULL REFERENCES assets(id),
  date           date NOT NULL,
  description    text NOT NULL DEFAULT '' CHECK (length(description) <= 2000),
  severity       text NOT NULL DEFAULT 'normal' CHECK (severity IN ('minor','normal','stopped')),
  status         text NOT NULL DEFAULT 'open' CHECK (status IN ('open','fixed')),
  fixed_on       date,
  repair_cost    numeric CHECK (repair_cost >= 0),
  downtime_hours numeric CHECK (downtime_hours >= 0),
  activity_id    uuid REFERENCES activities(id),          -- the repair task
  notes          text NOT NULL DEFAULT '',
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  device_time    timestamptz,
  deleted_at     timestamptz
);
CREATE TRIGGER breakdowns_updated BEFORE UPDATE ON breakdowns FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX breakdowns_date ON breakdowns(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- meters + readings
-- cumulative meters (energy/flow/fuel counters, machine hours) roll up as deltas; others as min/avg/max.
CREATE TABLE meters (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  farm_id     uuid NOT NULL REFERENCES farms(id),
  kind        text NOT NULL CHECK (kind IN ('electricity','water_flow','water_level','fuel','rain','soil_moisture','soil_temp',
                'air_temp','humidity','solar','cold_store','machine_hours','other')),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  unit        text NOT NULL CHECK (length(unit) BETWEEN 1 AND 20),
  cumulative  boolean NOT NULL DEFAULT false,
  target_type text CHECK (target_type IN ('feature','field','plot','asset')),
  target_id   uuid,
  device_id   uuid,                                        -- → devices (M10)
  last_value  numeric,
  last_ts     timestamptz,
  notes       text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz,
  CHECK ((target_type IS NULL) = (target_id IS NULL))
);
CREATE TRIGGER meters_updated BEFORE UPDATE ON meters FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX meters_name ON meters(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX meters_target ON meters(org_id, target_type, target_id) WHERE deleted_at IS NULL;

-- Partitioned by month on ts (DEFAULT partition until the partition job lands, TODO 7/M10).
CREATE TABLE readings (
  id          uuid NOT NULL DEFAULT uuidv7(),
  org_id      uuid NOT NULL,
  meter_id    uuid NOT NULL,
  ts          timestamptz NOT NULL,
  value       numeric NOT NULL,
  source      text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','sensor','api')),
  device_id   uuid,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz,
  PRIMARY KEY (id, ts)
) PARTITION BY RANGE (ts);
CREATE TABLE readings_default PARTITION OF readings DEFAULT;
CREATE INDEX readings_meter ON readings(org_id, meter_id, ts DESC);

-- What an activity used (irrigation water, pump energy, fuel). Water per batch/kg in M8.
CREATE TABLE activity_resources (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  activity_id uuid NOT NULL REFERENCES activities(id),
  kind        text NOT NULL CHECK (kind IN ('water','energy','fuel')),
  qty         numeric NOT NULL CHECK (qty > 0),
  unit        text NOT NULL REFERENCES units(code),
  feature_id  uuid REFERENCES features(id),               -- water source
  meter_id    uuid REFERENCES meters(id),
  hours       numeric CHECK (hours >= 0),                 -- pump run time
  source      text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  deleted_at  timestamptz
);
CREATE INDEX activity_resources_activity ON activity_resources(org_id, activity_id) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- weather (platform: no org_id)
CREATE TABLE weather_points (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  lat         numeric(5,1) NOT NULL,                      -- 0.1° grid ≈ 11 km
  lon         numeric(5,1) NOT NULL,
  fetched_at  timestamptz,
  forecast    jsonb,                                      -- last One Call daily forecast (kept 2 d)
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (lat, lon)
);
-- query_hash = sha256(normalised "place, district, state, country"); the text itself is never stored.
CREATE TABLE weather_geocodes (
  query_hash  bytea PRIMARY KEY,
  point_id    uuid REFERENCES weather_points(id),         -- NULL = not found (do not ask again for 30 d)
  resolved_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE farms ADD COLUMN weather_query_hash bytea;    -- the query weather_point_id was resolved from
ALTER TABLE farms ADD CONSTRAINT farms_weather_point_fk FOREIGN KEY (weather_point_id) REFERENCES weather_points(id);

CREATE TABLE weather_daily (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  weather_point_id uuid REFERENCES weather_points(id),   -- api rows
  org_id           uuid REFERENCES orgs(id),              -- manual/station rows
  farm_id          uuid REFERENCES farms(id),
  date             date NOT NULL,
  tmin numeric, tmax numeric, rain_mm numeric CHECK (rain_mm >= 0), rh numeric CHECK (rh BETWEEN 0 AND 100),
  wind numeric CHECK (wind >= 0), clouds numeric, pressure numeric, dew_point numeric, uvi numeric,
  source           text NOT NULL CHECK (source IN ('api','manual','sensor')),
  notes            text NOT NULL DEFAULT '',
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL DEFAULT now(),
  created_by       uuid,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  updated_by       uuid,
  device_time      timestamptz,
  deleted_at       timestamptz,
  CHECK ((weather_point_id IS NOT NULL AND org_id IS NULL AND source='api')
      OR (weather_point_id IS NULL AND org_id IS NOT NULL AND farm_id IS NOT NULL AND source<>'api'))
);
CREATE TRIGGER weather_daily_updated BEFORE UPDATE ON weather_daily FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX weather_daily_point ON weather_daily(weather_point_id, date) WHERE weather_point_id IS NOT NULL;
CREATE UNIQUE INDEX weather_daily_farm ON weather_daily(farm_id, date, source) WHERE farm_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX weather_daily_org ON weather_daily(org_id, date DESC, id DESC) WHERE org_id IS NOT NULL;

-- ---------------------------------------------------------------- soil / water tests
CREATE TABLE lab_tests (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id          uuid NOT NULL REFERENCES orgs(id),
  kind            text NOT NULL CHECK (kind IN ('soil','water')),
  farm_id         uuid NOT NULL REFERENCES farms(id),
  target_type     text NOT NULL CHECK (target_type IN ('field','plot','feature')),
  target_id       uuid NOT NULL,
  date            date NOT NULL,
  lab_party_id    uuid REFERENCES parties(id),
  depth_cm        numeric CHECK (depth_cm >= 0),
  results         jsonb NOT NULL DEFAULT '{}',            -- {test_param code: number}
  recommendations text NOT NULL DEFAULT '' CHECK (length(recommendations) <= 4000),
  next_due        date,
  notes           text NOT NULL DEFAULT '',
  version         int NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  updated_at      timestamptz NOT NULL DEFAULT now(),
  updated_by      uuid,
  device_time     timestamptz,
  deleted_at      timestamptz
);
CREATE TRIGGER lab_tests_updated BEFORE UPDATE ON lab_tests FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX lab_tests_date ON lab_tests(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX lab_tests_target ON lab_tests(org_id, target_type, target_id, date DESC) WHERE deleted_at IS NULL;
