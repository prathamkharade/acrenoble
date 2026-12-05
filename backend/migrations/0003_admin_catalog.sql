-- 0003_admin_catalog: plans + limits, shared catalogue (private → pending → approved, merge),
-- lookup merge bookkeeping. Seeds are public reference data only (RULES.md §15).

-- ---------------------------------------------------------------- plans
CREATE TABLE plans (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  code         text NOT NULL UNIQUE CHECK (code ~ '^[a-z][a-z0-9_]{1,30}$'),
  name         text NOT NULL,
  max_members  int CHECK (max_members > 0),       -- NULL = unlimited
  max_area_m2  numeric CHECK (max_area_m2 > 0),   -- base unit m² (enforced from M2)
  max_plants   int CHECK (max_plants > 0),        -- enforced from M2
  storage_mb   int CHECK (storage_mb > 0),
  max_sensors  int CHECK (max_sensors >= 0),      -- enforced from M10
  features     text[] NOT NULL DEFAULT '{}',
  active       boolean NOT NULL DEFAULT true,
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER plans_updated BEFORE UPDATE ON plans FOR EACH ROW EXECUTE FUNCTION set_updated_at();

INSERT INTO plans(code, name, max_members, max_area_m2, max_plants, storage_mb, max_sensors) VALUES
 ('free',     'Free',     3,    20234.282112, 5000,   200,  0),   -- 5 acres
 ('standard', 'Standard', 25,   404685.64224, 100000, 2000, 10),  -- 100 acres
 ('large',    'Large',    NULL, NULL,         NULL,   20000, 200);

ALTER TABLE orgs ADD CONSTRAINT orgs_plan_fk FOREIGN KEY (plan_id) REFERENCES plans(id);
UPDATE orgs SET plan_id = (SELECT id FROM plans WHERE code = 'free') WHERE plan_id IS NULL;
CREATE INDEX orgs_plan ON orgs(plan_id);

-- ---------------------------------------------------------------- lookups: merge bookkeeping
ALTER TABLE lookup_values ADD COLUMN merged_at timestamptz;

-- ---------------------------------------------------------------- shared catalogue
CREATE TABLE catalog_items (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  kind          text NOT NULL CHECK (kind IN ('crop','variety','rootstock','fertilizer','pesticide','fungicide',
                  'herbicide','bio_input','seed','machine_model','equipment','pest','disease','weed','pollinator')),
  name          text NOT NULL CHECK (length(name) BETWEEN 1 AND 160),
  brand         text NOT NULL DEFAULT '',
  manufacturer  text NOT NULL DEFAULT '',
  parent_id     uuid REFERENCES catalog_items(id),   -- variety/rootstock → crop
  attrs         jsonb NOT NULL DEFAULT '{}',          -- per-kind schema, validated in Go (catalog.Schemas)
  reg_status    text NOT NULL DEFAULT 'unknown' CHECK (reg_status IN ('registered','restricted','banned','unknown')),
  status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('private','pending','approved','rejected','merged')),
  origin_org_id uuid REFERENCES orgs(id),             -- NULL = added by platform staff
  merged_into   uuid REFERENCES catalog_items(id),
  review_note   text NOT NULL DEFAULT '',
  reviewed_by   uuid,
  reviewed_at   timestamptz,
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || brand || ' ' || manufacturer)) STORED,
  CHECK (status <> 'merged' OR merged_into IS NOT NULL),
  CHECK (status = 'approved' OR status = 'merged' OR status = 'rejected' OR origin_org_id IS NOT NULL)
);
CREATE TRIGGER catalog_items_updated BEFORE UPDATE ON catalog_items FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX catalog_items_status ON catalog_items(status, kind, created_at DESC, id DESC);
CREATE INDEX catalog_items_origin ON catalog_items(origin_org_id, kind) WHERE origin_org_id IS NOT NULL;
CREATE INDEX catalog_items_search ON catalog_items USING gin(search);
CREATE INDEX catalog_items_name_trgm ON catalog_items USING gin(name gin_trgm_ops);

-- Seed: a starter set of common Indian crops and inputs. Registration status follows the public
-- CIB&RC lists at the time of writing; catalogue editors keep it current.
INSERT INTO catalog_items(kind, name, attrs, reg_status, status) VALUES
 ('crop', 'Paddy (rice)',  '{"family":"Poaceae","perennial":false}', 'unknown', 'approved'),
 ('crop', 'Wheat',         '{"family":"Poaceae","perennial":false}', 'unknown', 'approved'),
 ('crop', 'Cotton',        '{"family":"Malvaceae","perennial":false}', 'unknown', 'approved'),
 ('crop', 'Sugarcane',     '{"family":"Poaceae","perennial":true}', 'unknown', 'approved'),
 ('crop', 'Soybean',       '{"family":"Fabaceae","perennial":false}', 'unknown', 'approved'),
 ('crop', 'Onion',         '{"family":"Amaryllidaceae","perennial":false}', 'unknown', 'approved'),
 ('crop', 'Tomato',        '{"family":"Solanaceae","perennial":false}', 'unknown', 'approved'),
 ('crop', 'Mango',         '{"family":"Anacardiaceae","perennial":true}', 'unknown', 'approved'),
 ('crop', 'Pomegranate',   '{"family":"Lythraceae","perennial":true}', 'unknown', 'approved'),
 ('crop', 'Grapes',        '{"family":"Vitaceae","perennial":true}', 'unknown', 'approved'),
 ('crop', 'Banana',        '{"family":"Musaceae","perennial":true}', 'unknown', 'approved'),
 ('fertilizer', 'Urea',                  '{"n":46,"p":0,"k":0,"form":"granular"}', 'registered', 'approved'),
 ('fertilizer', 'DAP',                   '{"n":18,"p":46,"k":0,"form":"granular"}', 'registered', 'approved'),
 ('fertilizer', 'MOP (muriate of potash)','{"n":0,"p":0,"k":60,"form":"granular"}', 'registered', 'approved'),
 ('fertilizer', 'SSP',                   '{"n":0,"p":16,"k":0,"form":"granular"}', 'registered', 'approved'),
 ('fertilizer', 'NPK 10-26-26',          '{"n":10,"p":26,"k":26,"form":"granular"}', 'registered', 'approved'),
 ('fertilizer', 'NPK 19-19-19',          '{"n":19,"p":19,"k":19,"form":"water_soluble"}', 'registered', 'approved'),
 ('pesticide', 'Imidacloprid 17.8% SL',  '{"active_ingredient":"Imidacloprid","ai_percent":17.8,"formulation":"SL"}', 'registered', 'approved'),
 ('pesticide', 'Endosulfan',             '{"active_ingredient":"Endosulfan"}', 'banned', 'approved'),
 ('fungicide', 'Mancozeb 75% WP',        '{"active_ingredient":"Mancozeb","ai_percent":75,"formulation":"WP"}', 'registered', 'approved'),
 ('herbicide', 'Glyphosate 41% SL',      '{"active_ingredient":"Glyphosate","ai_percent":41,"formulation":"SL"}', 'restricted', 'approved');
