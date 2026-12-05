-- 0004_structure: farm structure (farms → blocks → fields → plots → plants, features) — DATA_MODEL.md §Farm structure.
-- Areas are stored in m² (units.to_base); the farm's area_unit is only for display.
-- Shapes are schematic polygons in canvas units: [[x,y],…] (one point = point feature). No coordinates (RULES §7).
-- Every child row carries farm_id/block_id/field_id copies so perm.ScopeSQL and /v1/sync filter without joins.

-- ---------------------------------------------------------------- lookups used here
INSERT INTO lookup_lists(key, names) VALUES
 ('ownership',             '{"en":"Land ownership","hi":"भूमि स्वामित्व"}'),
 ('slope',                 '{"en":"Slope","hi":"ढलान"}'),
 ('drainage',              '{"en":"Drainage","hi":"जल निकासी"}'),
 ('conservation_practice', '{"en":"Conservation practice","hi":"संरक्षण पद्धति"}'),
 ('blocked_reason',        '{"en":"Blocked cell reason","hi":"खाली जगह का कारण"}');

INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('ownership','owned','{"en":"Owned","hi":"स्वयं की"}',1),
 ('ownership','leased','{"en":"Leased","hi":"पट्टे पर"}',2),
 ('ownership','shared','{"en":"Sharecropped","hi":"बटाई"}',3),
 ('slope','flat','{"en":"Flat","hi":"समतल"}',1),
 ('slope','gentle','{"en":"Gentle","hi":"हल्की"}',2),
 ('slope','steep','{"en":"Steep","hi":"तीव्र"}',3),
 ('drainage','good','{"en":"Good","hi":"अच्छी"}',1),
 ('drainage','moderate','{"en":"Moderate","hi":"मध्यम"}',2),
 ('drainage','poor','{"en":"Poor / waterlogging","hi":"खराब / जलभराव"}',3),
 ('conservation_practice','mulching','{"en":"Mulching","hi":"मल्चिंग"}',1),
 ('conservation_practice','cover_crop','{"en":"Cover crop","hi":"आवरण फसल"}',2),
 ('conservation_practice','contour_bunds','{"en":"Contour bunds","hi":"समोच्च मेड़"}',3),
 ('conservation_practice','zero_till','{"en":"Zero tillage","hi":"शून्य जुताई"}',4),
 ('blocked_reason','path','{"en":"Path","hi":"रास्ता"}',1),
 ('blocked_reason','building','{"en":"Building","hi":"भवन"}',2),
 ('blocked_reason','well','{"en":"Well","hi":"कुआँ"}',3),
 ('blocked_reason','rock','{"en":"Rock","hi":"चट्टान"}',4),
 ('blocked_reason','outside','{"en":"Outside boundary","hi":"सीमा के बाहर"}',5),
 ('feature_type','canal','{"en":"Canal","hi":"नहर"}',8),
 ('feature_type','river','{"en":"River / stream","hi":"नदी / नाला"}',9),
 ('feature_type','shed','{"en":"Shed","hi":"शेड"}',10),
 ('feature_type','cold_store','{"en":"Cold store","hi":"शीत भंडार"}',11),
 ('feature_type','road','{"en":"Road","hi":"सड़क"}',12),
 ('feature_type','fence','{"en":"Fence","hi":"बाड़"}',13),
 ('feature_type','pole_line','{"en":"Pole / power line","hi":"खंभा / बिजली लाइन"}',14),
 ('feature_type','solar_array','{"en":"Solar array","hi":"सौर पैनल"}',15);

-- ---------------------------------------------------------------- farms
CREATE TABLE farms (
  id                 uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id             uuid NOT NULL REFERENCES orgs(id),
  name               text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  code               text NOT NULL DEFAULT '',
  total_area_m2      numeric CHECK (total_area_m2 > 0),
  cultivated_area_m2 numeric CHECK (cultivated_area_m2 >= 0),
  area_unit          text REFERENCES units(code),
  ownership          uuid REFERENCES lookup_values(id),
  established_on     date,
  canvas             jsonb NOT NULL DEFAULT '{"w":1000,"h":1000,"grid":10}',
  layout_version     int NOT NULL DEFAULT 1,          -- the map editor's layout document version
  district_id        uuid REFERENCES regions(id),
  place_text         text NOT NULL DEFAULT '',
  weather_point_id   uuid,                            -- FK added with weather_points (M7)
  notes              text NOT NULL DEFAULT '',
  version            int NOT NULL DEFAULT 1,
  created_at         timestamptz NOT NULL DEFAULT now(),
  created_by         uuid,
  updated_at         timestamptz NOT NULL DEFAULT now(),
  updated_by         uuid,
  deleted_at         timestamptz,
  search             tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || code)) STORED
);
CREATE TRIGGER farms_updated BEFORE UPDATE ON farms FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX farms_org ON farms(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX farms_sync ON farms(org_id, updated_at);
CREATE INDEX farms_search ON farms USING gin(search);
COMMENT ON COLUMN farms.place_text IS 'pii=location(coarse, village/city typed by owner) basis=consent-by-entry retention=org+grace';

-- ---------------------------------------------------------------- blocks / fields / plots
CREATE TABLE blocks (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id     uuid NOT NULL REFERENCES orgs(id),
  farm_id    uuid NOT NULL REFERENCES farms(id),
  name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  code       text NOT NULL DEFAULT '',
  area_m2    numeric CHECK (area_m2 > 0),
  shape      jsonb,
  colour     text NOT NULL DEFAULT '',
  sort       int NOT NULL DEFAULT 0,
  notes      text NOT NULL DEFAULT '',
  version    int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  created_by uuid,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid,
  deleted_at timestamptz,
  search     tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || code)) STORED
);
CREATE TRIGGER blocks_updated BEFORE UPDATE ON blocks FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX blocks_farm ON blocks(org_id, farm_id, sort, id) WHERE deleted_at IS NULL;
CREATE INDEX blocks_sync ON blocks(org_id, updated_at);
CREATE INDEX blocks_search ON blocks USING gin(search);

CREATE TABLE fields (
  id                     uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id                 uuid NOT NULL REFERENCES orgs(id),
  farm_id                uuid NOT NULL REFERENCES farms(id),
  block_id               uuid NOT NULL REFERENCES blocks(id),
  name                   text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  code                   text NOT NULL DEFAULT '',
  area_m2                numeric CHECK (area_m2 > 0),
  soil_type              uuid REFERENCES lookup_values(id),
  slope                  uuid REFERENCES lookup_values(id),
  drainage               uuid REFERENCES lookup_values(id),
  irrigation_method      uuid REFERENCES lookup_values(id),
  water_source_id        uuid,                        -- → features (FK below)
  status                 uuid NOT NULL REFERENCES lookup_values(id),
  conservation_practices uuid[] NOT NULL DEFAULT '{}',
  shape                  jsonb,
  sort                   int NOT NULL DEFAULT 0,
  notes                  text NOT NULL DEFAULT '',
  version                int NOT NULL DEFAULT 1,
  created_at             timestamptz NOT NULL DEFAULT now(),
  created_by             uuid,
  updated_at             timestamptz NOT NULL DEFAULT now(),
  updated_by             uuid,
  deleted_at             timestamptz,
  search                 tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || code)) STORED
);
CREATE TRIGGER fields_updated BEFORE UPDATE ON fields FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX fields_block ON fields(org_id, block_id, sort, id) WHERE deleted_at IS NULL;
CREATE INDEX fields_farm ON fields(org_id, farm_id) WHERE deleted_at IS NULL;
CREATE INDEX fields_sync ON fields(org_id, updated_at);
CREATE INDEX fields_search ON fields USING gin(search);

CREATE TABLE plots (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  farm_id        uuid NOT NULL REFERENCES farms(id),
  block_id       uuid NOT NULL REFERENCES blocks(id),
  field_id       uuid NOT NULL REFERENCES fields(id),
  name           text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  code           text NOT NULL DEFAULT '',
  area_m2        numeric CHECK (area_m2 > 0),
  shape          jsonb,
  tracking       text NOT NULL DEFAULT 'none' CHECK (tracking IN ('none','row','plant')),
  layout         jsonb NOT NULL DEFAULT '{}',          -- {rows, per_row, row_spacing, plant_spacing, stagger, numbering, row_lengths[]}
  plants_version int NOT NULL DEFAULT 0,               -- bumped on every plant change → packed-grid ETag
  sort           int NOT NULL DEFAULT 0,
  notes          text NOT NULL DEFAULT '',
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  deleted_at     timestamptz,
  search         tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || code)) STORED
);
CREATE TRIGGER plots_updated BEFORE UPDATE ON plots FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX plots_field ON plots(org_id, field_id, sort, id) WHERE deleted_at IS NULL;
CREATE INDEX plots_farm ON plots(org_id, farm_id) WHERE deleted_at IS NULL;
CREATE INDEX plots_sync ON plots(org_id, updated_at);
CREATE INDEX plots_search ON plots USING gin(search);

-- ---------------------------------------------------------------- features (wells, buildings, tanks…)
CREATE TABLE features (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id     uuid NOT NULL REFERENCES orgs(id),
  farm_id    uuid NOT NULL REFERENCES farms(id),
  block_id   uuid REFERENCES blocks(id),
  field_id   uuid REFERENCES fields(id),
  plot_id    uuid REFERENCES plots(id),
  type       uuid NOT NULL REFERENCES lookup_values(id),
  name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  shape      jsonb,
  attrs      jsonb NOT NULL DEFAULT '{}',
  asset_id   uuid,                                     -- FK with assets (M7)
  notes      text NOT NULL DEFAULT '',
  version    int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  created_by uuid,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid,
  deleted_at timestamptz,
  search     tsvector GENERATED ALWAYS AS (to_tsvector('simple', name)) STORED
);
CREATE TRIGGER features_updated BEFORE UPDATE ON features FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX features_farm ON features(org_id, farm_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX features_sync ON features(org_id, updated_at);
CREATE INDEX features_search ON features USING gin(search);
ALTER TABLE fields ADD CONSTRAINT fields_water_source_fk FOREIGN KEY (water_source_id) REFERENCES features(id);

-- ---------------------------------------------------------------- plants (seat-map grid)
-- org/farm/block/field ids are copies of the plot's (set only by the server from the plot row), so they carry
-- no FK: per-row FK checks re-lock the same parent row and made a 50k-plant grid take ~11 s instead of ~2 s.
CREATE TABLE plants (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL,
  farm_id        uuid NOT NULL,
  block_id       uuid NOT NULL,
  field_id       uuid NOT NULL,
  plot_id        uuid NOT NULL REFERENCES plots(id),
  row_no         int NOT NULL CHECK (row_no > 0),
  pos_no         int NOT NULL CHECK (pos_no > 0),
  code           text NOT NULL,
  kind           text NOT NULL DEFAULT 'tree' CHECK (kind IN ('tree','vacant','blocked')),
  blocked_reason uuid REFERENCES lookup_values(id),
  status         text NOT NULL DEFAULT 'alive' CHECK (status IN ('alive','sick','dead','removed')),
  variety_id     uuid REFERENCES catalog_items(id),
  rootstock_id   uuid REFERENCES catalog_items(id),
  planted_on     date,
  crop_batch_id  uuid,                                 -- FK with crop_batches (M3)
  health         smallint CHECK (health BETWEEN 0 AND 4),
  last_measures  jsonb NOT NULL DEFAULT '{}',
  prev_plant_id  uuid REFERENCES plants(id),           -- replacement chain
  flags          text[] NOT NULL DEFAULT '{}',
  notes          text NOT NULL DEFAULT '',
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  device_time    timestamptz,
  deleted_at     timestamptz
);
CREATE TRIGGER plants_updated BEFORE UPDATE ON plants FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX plants_position ON plants(plot_id, row_no, pos_no) WHERE status <> 'removed' AND deleted_at IS NULL;
CREATE INDEX plants_org_code ON plants(org_id, code);
CREATE INDEX plants_code_trgm ON plants USING gin(code gin_trgm_ops);
CREATE INDEX plants_plot ON plants(plot_id, row_no, pos_no) WHERE deleted_at IS NULL;
CREATE INDEX plants_live ON plants(org_id) WHERE status <> 'removed' AND deleted_at IS NULL; -- plan limit count
