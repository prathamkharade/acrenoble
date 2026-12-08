-- M12-B3: livestock production (DATA_MODEL "Livestock", RULES §16).
-- One production record per animal (or group) per day, session and product. The day's saleable milk/eggs/… of a group
-- goes to one lot L<yymmdd>-NNN automatically (product + animal_group_id), so sales, receivables and trace work
-- unchanged; milk/eggs inside a withdrawal period are recorded as withheld and stay out of the lot. Animals are sold
-- through sales on a lot of product 'animals'; a flock kept as a count leaves by a group event of kind 'sale'.

-- ---------------------------------------------------------------- lots made by livestock
ALTER TABLE lots
  ADD COLUMN product text CHECK (product IN ('milk','eggs','meat','wool','manure','animals')),
  ADD COLUMN animal_group_id uuid REFERENCES animal_groups(id);
-- one daily lot per farm, group, date and product (animals lots are one per sale, not daily)
CREATE UNIQUE INDEX lots_daily_product ON lots(org_id, farm_id, coalesce(animal_group_id, '00000000-0000-0000-0000-000000000000'::uuid), date, product)
  WHERE product IS NOT NULL AND product <> 'animals' AND deleted_at IS NULL;
CREATE INDEX lots_animal_group ON lots(animal_group_id) WHERE animal_group_id IS NOT NULL;

-- ---------------------------------------------------------------- production records
CREATE TABLE production_records (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  farm_id       uuid NOT NULL REFERENCES farms(id),
  animal_id     uuid REFERENCES animals(id),
  group_id      uuid REFERENCES animal_groups(id),   -- the group (for an animal: its group when recorded)
  date          date NOT NULL,
  session       text NOT NULL DEFAULT 'day' CHECK (session IN ('am','pm','day')),
  product       text NOT NULL CHECK (product IN ('milk','eggs','meat','wool','manure')),
  qty           numeric(14,3) NOT NULL CHECK (qty >= 0),
  unit          text NOT NULL REFERENCES units(code),
  rejected      numeric(14,3) CHECK (rejected >= 0),   -- spilt / broken eggs: not saleable
  quality       jsonb NOT NULL DEFAULT '{}',            -- fat, snf, temp_c, …
  withheld      boolean NOT NULL DEFAULT false,         -- inside a milk/egg withdrawal period: not saleable
  lot_id        uuid REFERENCES lots(id),               -- the daily lot it went into
  notes         text NOT NULL DEFAULT '',
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', product || ' ' || notes)) STORED,
  CHECK (animal_id IS NOT NULL OR group_id IS NOT NULL)
);
CREATE TRIGGER production_records_updated BEFORE UPDATE ON production_records FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX production_records_animal_once ON production_records(org_id, animal_id, date, session, product)
  WHERE animal_id IS NOT NULL AND deleted_at IS NULL;
CREATE UNIQUE INDEX production_records_group_once ON production_records(org_id, group_id, date, session, product)
  WHERE animal_id IS NULL AND deleted_at IS NULL;
CREATE INDEX production_records_group ON production_records(group_id, date DESC) WHERE deleted_at IS NULL;
CREATE INDEX production_records_animal_date ON production_records(animal_id, date DESC) WHERE deleted_at IS NULL;
CREATE INDEX production_records_date ON production_records(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX production_records_lot ON production_records(lot_id) WHERE lot_id IS NOT NULL;
CREATE INDEX production_records_sync ON production_records(org_id, updated_at);
CREATE INDEX production_records_search ON production_records USING gin(search);
COMMENT ON COLUMN production_records.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- a flock kept as a count is sold by a group event
ALTER TABLE animal_events DROP CONSTRAINT animal_events_kind_check;
ALTER TABLE animal_events ADD CONSTRAINT animal_events_kind_check CHECK (kind IN ('weight','heat','service','pregnancy_check',
  'birth','dry_off','vaccination','deworming','treatment','illness','injury','vet_visit','move','death','note','sale'));
ALTER TABLE animal_events ADD COLUMN sale_id uuid REFERENCES sales(id);
ALTER TABLE animals ADD CONSTRAINT animals_exit_sale_fk FOREIGN KEY (exit_sale_id) REFERENCES sales(id);
