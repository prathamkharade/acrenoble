-- M12-B4: feed, fodder & grazing (DATA_MODEL "Livestock", RULES §16).
-- Feed given = an activity (type feeding) on an animal group with input lines: issued from stock at FIFO cost when
-- done, like crop inputs. A ration = a schedule on a group whose ration lines (per head or per group) become the
-- generated activities' inputs. A fodder crop batch names the fodder item its harvest lots go into (harvest_in).
-- Grazing moves record which group is on which pasture (feature) or field; rest days are derived.

INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('activity_type','feeding','{"en":"Feeding","hi":"पशु आहार देना"}',14),
 ('activity_type','grazing','{"en":"Grazing","hi":"चराई"}',15)
ON CONFLICT DO NOTHING;

-- ---------------------------------------------------------------- feed and rations on a group
ALTER TABLE activities ADD COLUMN animal_group_id uuid REFERENCES animal_groups(id);
CREATE INDEX activities_animal_group ON activities(org_id, animal_group_id, done_at) WHERE animal_group_id IS NOT NULL AND deleted_at IS NULL;
ALTER TABLE schedules
  ADD COLUMN animal_group_id uuid REFERENCES animal_groups(id),
  ADD COLUMN ration jsonb NOT NULL DEFAULT '[]';   -- [{item_id, qty, unit, per_head}] → inputs of each generated activity
CREATE INDEX schedules_animal_group ON schedules(animal_group_id) WHERE animal_group_id IS NOT NULL AND deleted_at IS NULL;

-- ---------------------------------------------------------------- fodder crops feed the fodder stock
INSERT INTO catalog_items(kind, name, attrs, status) VALUES
 ('crop', 'Napier grass (hybrid)', '{"family":"Poaceae","perennial":true,"fodder":true}', 'approved'),
 ('crop', 'Berseem',               '{"family":"Fabaceae","perennial":false,"fodder":true}', 'approved'),
 ('crop', 'Fodder maize',          '{"family":"Poaceae","perennial":false,"fodder":true}', 'approved'),
 ('crop', 'Fodder sorghum (jowar)', '{"family":"Poaceae","perennial":false,"fodder":true}', 'approved'),
 ('crop', 'Lucerne (alfalfa)',     '{"family":"Fabaceae","perennial":true,"fodder":true}', 'approved')
ON CONFLICT DO NOTHING;
ALTER TABLE crop_batches ADD COLUMN fodder_item_id uuid REFERENCES items(id);

-- ---------------------------------------------------------------- grazing
CREATE TABLE grazing_moves (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  farm_id     uuid NOT NULL REFERENCES farms(id),
  group_id    uuid NOT NULL REFERENCES animal_groups(id),
  block_id    uuid REFERENCES blocks(id),               -- the field's block (place columns, like other work rows)
  field_id    uuid REFERENCES fields(id),
  feature_id  uuid REFERENCES features(id),        -- a pasture
  in_on       date NOT NULL,
  out_on      date,
  head_count  int CHECK (head_count >= 0),
  notes       text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz,
  search      tsvector GENERATED ALWAYS AS (to_tsvector('simple', notes)) STORED,
  CHECK ((field_id IS NULL) <> (feature_id IS NULL)),
  CHECK (out_on IS NULL OR out_on >= in_on)
);
CREATE TRIGGER grazing_moves_updated BEFORE UPDATE ON grazing_moves FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX grazing_moves_one_open ON grazing_moves(group_id) WHERE out_on IS NULL AND deleted_at IS NULL;
CREATE INDEX grazing_moves_group ON grazing_moves(group_id, in_on DESC) WHERE deleted_at IS NULL;
CREATE INDEX grazing_moves_field ON grazing_moves(field_id, in_on DESC) WHERE field_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX grazing_moves_feature ON grazing_moves(feature_id, in_on DESC) WHERE feature_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX grazing_moves_date ON grazing_moves(org_id, in_on DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX grazing_moves_sync ON grazing_moves(org_id, updated_at);
CREATE INDEX grazing_moves_search ON grazing_moves USING gin(search);
COMMENT ON COLUMN grazing_moves.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';
