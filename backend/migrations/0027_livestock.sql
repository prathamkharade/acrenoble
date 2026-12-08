-- M12-B1: livestock — animal groups (herds/flocks), animals, animal events (DATA_MODEL "Livestock", RULES §16).
-- No personal data: tags identify animals, not people. Free-text notes follow the usual free_text rule.

-- Optional modules an owner switched on (RULES §3 "Things we do on this farm"). Modules in perm.Optional are off
-- until listed here; switching off hides them and keeps every row.
ALTER TABLE orgs ADD COLUMN modules_on text[] NOT NULL DEFAULT '{}';

-- ---------------------------------------------------------------- catalogue: species and breeds
ALTER TABLE catalog_items DROP CONSTRAINT catalog_items_kind_check;
ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_kind_check CHECK (kind IN ('crop','variety','rootstock','fertilizer',
  'pesticide','fungicide','herbicide','bio_input','seed','machine_model','equipment','pest','disease','weed','pollinator',
  'species','breed'));

INSERT INTO catalog_items(kind, name, attrs, status) VALUES
 ('species', 'Cattle',  '{"code":"cattle","gestation_days":283,"per_animal":true,"milk":true}', 'approved'),
 ('species', 'Buffalo', '{"code":"buffalo","gestation_days":310,"per_animal":true,"milk":true}', 'approved'),
 ('species', 'Goat',    '{"code":"goat","gestation_days":150,"per_animal":true,"milk":true}', 'approved'),
 ('species', 'Sheep',   '{"code":"sheep","gestation_days":150,"per_animal":true,"milk":false}', 'approved'),
 ('species', 'Poultry', '{"code":"poultry","incubation_days":21,"per_animal":false,"milk":false}', 'approved'),
 ('species', 'Pig',     '{"code":"pig","gestation_days":114,"per_animal":true,"milk":false}', 'approved');

INSERT INTO catalog_items(kind, name, parent_id, attrs, status)
SELECT 'breed', b.name, s.id, '{}', 'approved'
FROM (VALUES ('cattle','Gir'), ('cattle','Sahiwal'), ('cattle','Red Sindhi'), ('cattle','Tharparkar'),
             ('cattle','HF crossbred'), ('cattle','Jersey crossbred'), ('cattle','Non-descript (desi)'),
             ('buffalo','Murrah'), ('buffalo','Mehsana'), ('buffalo','Jaffarabadi'), ('buffalo','Pandharpuri'),
             ('goat','Osmanabadi'), ('goat','Sirohi'), ('goat','Black Bengal'), ('goat','Jamunapari'), ('goat','Beetal'),
             ('sheep','Deccani'), ('sheep','Nellore'), ('sheep','Madras Red'),
             ('poultry','Kadaknath'), ('poultry','Giriraja'), ('poultry','Layer hybrid'), ('poultry','Broiler'),
             ('pig','Large White Yorkshire'), ('pig','Ghungroo')) b(species, name)
JOIN catalog_items s ON s.kind='species' AND s.attrs->>'code' = b.species AND s.origin_org_id IS NULL;

-- ---------------------------------------------------------------- lookups
INSERT INTO lookup_lists(key, names) VALUES
 ('animal_purpose',     '{"en":"Animal purpose","hi":"पशु का उपयोग"}'),
 ('animal_exit_reason', '{"en":"Reason animal left","hi":"पशु जाने का कारण"}');

INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('feature_type','coop','{"en":"Poultry coop","hi":"मुर्गी घर"}',16),
 ('feature_type','pasture','{"en":"Pasture","hi":"चरागाह"}',17),
 ('animal_purpose','dairy','{"en":"Dairy","hi":"दूध"}',1),
 ('animal_purpose','meat','{"en":"Meat","hi":"मांस"}',2),
 ('animal_purpose','layer','{"en":"Eggs (layer)","hi":"अंडे (लेयर)"}',3),
 ('animal_purpose','broiler','{"en":"Broiler","hi":"ब्रॉयलर"}',4),
 ('animal_purpose','breeding','{"en":"Breeding","hi":"प्रजनन"}',5),
 ('animal_purpose','draught','{"en":"Draught","hi":"खेती / बैल"}',6),
 ('animal_purpose','wool','{"en":"Wool","hi":"ऊन"}',7),
 ('animal_exit_reason','sold','{"en":"Sold","hi":"बेचा"}',1),
 ('animal_exit_reason','disease','{"en":"Disease","hi":"बीमारी"}',2),
 ('animal_exit_reason','old_age','{"en":"Old age","hi":"बुढ़ापा"}',3),
 ('animal_exit_reason','low_yield','{"en":"Low yield","hi":"कम उत्पादन"}',4),
 ('animal_exit_reason','infertility','{"en":"Infertility","hi":"बांझपन"}',5),
 ('animal_exit_reason','accident','{"en":"Accident / injury","hi":"दुर्घटना / चोट"}',6),
 ('animal_exit_reason','predator','{"en":"Predator","hi":"जंगली जानवर"}',7),
 ('animal_exit_reason','gift','{"en":"Given away","hi":"दान / भेंट"}',8),
 ('animal_exit_reason','other','{"en":"Other","hi":"अन्य"}',9);

-- ---------------------------------------------------------------- tables
CREATE TABLE animal_groups (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  farm_id       uuid NOT NULL REFERENCES farms(id),
  kind          text NOT NULL CHECK (kind IN ('herd','flock','pen','batch')),
  species_id    uuid NOT NULL REFERENCES catalog_items(id),
  name          text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  purpose       uuid REFERENCES lookup_values(id),
  feature_id    uuid REFERENCES features(id),         -- home shed / coop / pasture
  started_on    date NOT NULL,
  closed_on     date,
  head_count    int CHECK (head_count >= 0),          -- flocks kept as a count, not per animal
  notes         text NOT NULL DEFAULT '',
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || notes)) STORED
);
CREATE TRIGGER animal_groups_updated BEFORE UPDATE ON animal_groups FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX animal_groups_name ON animal_groups(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX animal_groups_started ON animal_groups(org_id, started_on DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX animal_groups_sync ON animal_groups(org_id, updated_at);
CREATE INDEX animal_groups_search ON animal_groups USING gin(search);
CREATE INDEX animal_groups_name_trgm ON animal_groups USING gin(name gin_trgm_ops);
COMMENT ON COLUMN animal_groups.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';

CREATE TABLE animals (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  farm_id       uuid NOT NULL REFERENCES farms(id),
  group_id      uuid REFERENCES animal_groups(id),
  species_id    uuid NOT NULL REFERENCES catalog_items(id),
  breed_id      uuid REFERENCES catalog_items(id),
  tag           text NOT NULL CHECK (length(tag) BETWEEN 1 AND 40),  -- ear tag / Pashu Aadhaar (INAPH) number
  name          text NOT NULL DEFAULT '',
  sex           text NOT NULL CHECK (sex IN ('f','m')),
  born_on       date,
  born_on_est   boolean NOT NULL DEFAULT false,
  dam_id        uuid REFERENCES animals(id),
  sire_id       uuid REFERENCES animals(id),
  sire_text     text NOT NULL DEFAULT '',             -- AI bull / semen code when the sire is not on the farm
  origin        text NOT NULL DEFAULT 'born' CHECK (origin IN ('born','bought','gift')),
  entry_party_id uuid REFERENCES parties(id),
  entry_price   numeric(14,2) CHECK (entry_price >= 0),
  status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active','dry','pregnant','sold','dead','culled','missing')),
  exit_on       date,
  exit_reason   uuid REFERENCES lookup_values(id),
  exit_sale_id  uuid,                                 -- B3: sale that took the animal (sales FK added there)
  last_weight_kg numeric(8,2) CHECK (last_weight_kg >= 0),
  flags         text[] NOT NULL DEFAULT '{}',
  notes         text NOT NULL DEFAULT '',
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', tag || ' ' || name || ' ' || notes)) STORED,
  CHECK (status NOT IN ('sold','dead','culled') OR exit_on IS NOT NULL)
);
CREATE TRIGGER animals_updated BEFORE UPDATE ON animals FOR EACH ROW EXECUTE FUNCTION set_updated_at();
-- A tag is unique among the org's animals that are still on the farm; a sold animal's tag may be reused.
CREATE UNIQUE INDEX animals_tag_live ON animals(org_id, lower(tag))
  WHERE deleted_at IS NULL AND status NOT IN ('sold','dead','culled');
CREATE INDEX animals_tag ON animals(org_id, tag, id) WHERE deleted_at IS NULL;
CREATE INDEX animals_group ON animals(org_id, group_id) WHERE deleted_at IS NULL;
CREATE INDEX animals_dam ON animals(dam_id) WHERE dam_id IS NOT NULL;
CREATE INDEX animals_sync ON animals(org_id, updated_at);
CREATE INDEX animals_search ON animals USING gin(search);
CREATE INDEX animals_tag_trgm ON animals USING gin(tag gin_trgm_ops);
COMMENT ON COLUMN animals.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';

CREATE TABLE animal_events (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  farm_id       uuid NOT NULL REFERENCES farms(id),
  animal_id     uuid REFERENCES animals(id),
  group_id      uuid REFERENCES animal_groups(id),
  date          date NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('weight','heat','service','pregnancy_check','birth','dry_off','vaccination',
                  'deworming','treatment','illness','injury','vet_visit','move','death','note')),
  measures      jsonb NOT NULL DEFAULT '{}',          -- weight_kg, bcs, temp_c, count, to_group_id, …
  item_id       uuid,                                 -- vaccine / drug / semen (items; B2)
  qty           numeric(12,3) CHECK (qty >= 0),
  party_id      uuid REFERENCES parties(id),          -- vet
  result        text NOT NULL DEFAULT '',
  offspring_ids uuid[] NOT NULL DEFAULT '{}',
  withdrawal_milk_until date,
  withdrawal_meat_until date,
  activity_id   uuid REFERENCES activities(id),
  notes         text NOT NULL DEFAULT '',
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', result || ' ' || notes)) STORED,
  CHECK (animal_id IS NOT NULL OR group_id IS NOT NULL)
);
CREATE TRIGGER animal_events_updated BEFORE UPDATE ON animal_events FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX animal_events_animal ON animal_events(animal_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX animal_events_group ON animal_events(group_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX animal_events_date ON animal_events(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX animal_events_sync ON animal_events(org_id, updated_at);
CREATE INDEX animal_events_search ON animal_events USING gin(search);
COMMENT ON COLUMN animal_events.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';
COMMENT ON COLUMN animal_events.party_id IS 'pii=reference(party: vet, may be a person) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- permissions for existing roles (perm.Templates)
UPDATE roles SET permissions = permissions || ARRAY['livestock.view','livestock.create','livestock.edit','livestock.delete','livestock.export'],
  version = version + 1 WHERE NOT is_owner AND name IN ('Partner','Manager');
UPDATE roles SET permissions = permissions || ARRAY['livestock.view','livestock.create','livestock.edit'],
  version = version + 1 WHERE NOT is_owner AND name = 'Supervisor';
UPDATE roles SET permissions = permissions || ARRAY['livestock.view','livestock.create'],
  version = version + 1 WHERE NOT is_owner AND name = 'Field worker';
UPDATE roles SET permissions = permissions || ARRAY['livestock.view','livestock.export'],
  version = version + 1 WHERE NOT is_owner AND name = 'Accountant';
UPDATE roles SET permissions = permissions || ARRAY['livestock.view'],
  version = version + 1 WHERE NOT is_owner AND name = 'Viewer';
