-- 0009_harvest: harvest lots (where each lot came from, grades, store), lot moves (the
-- traceability graph: split/store/process/spoil), sales with lines per lot, and incoming payments
-- allocated to sales (DATA_MODEL.md §Harvest & sales). No personal data columns: buyers are parties
-- (0007), people involved are users referenced by id.

INSERT INTO lookup_lists(key, names) VALUES ('grade', '{"en":"Grade","hi":"ग्रेड"}');
INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('grade','export','{"en":"Export","hi":"निर्यात"}',1),
 ('grade','a','{"en":"Grade A","hi":"ग्रेड A"}',2),
 ('grade','b','{"en":"Grade B","hi":"ग्रेड B"}',3),
 ('grade','c','{"en":"Grade C","hi":"ग्रेड C"}',4),
 ('grade','processing','{"en":"Processing","hi":"प्रसंस्करण"}',5);

-- ---------------------------------------------------------------- lots
CREATE TABLE lots (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  code           text NOT NULL CHECK (length(code) BETWEEN 1 AND 40),   -- printable / QR
  farm_id        uuid NOT NULL REFERENCES farms(id),
  crop_batch_id  uuid REFERENCES crop_batches(id),
  crop_id        uuid REFERENCES catalog_items(id),
  activity_id    uuid REFERENCES activities(id),                         -- the harvest
  date           date NOT NULL,
  qty            numeric NOT NULL CHECK (qty > 0),
  unit           text NOT NULL REFERENCES units(code),
  count          int CHECK (count >= 0),
  grade          uuid REFERENCES lookup_values(id),                      -- a lot holds one grade
  rejected       numeric CHECK (rejected >= 0),
  damaged        numeric CHECK (damaged >= 0),
  store_id       uuid REFERENCES features(id),
  qty_left       numeric NOT NULL CHECK (qty_left >= 0),                 -- qty − sold − split − processed − spoiled
  status         text NOT NULL DEFAULT 'in_store' CHECK (status IN ('in_store','part_sold','sold','processed','wasted','split')),
  phi_ok         boolean NOT NULL DEFAULT true,
  parent_ids     uuid[] NOT NULL DEFAULT '{}',
  source         text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes          text NOT NULL DEFAULT '',
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  device_time    timestamptz,
  deleted_at     timestamptz,
  search         tsvector GENERATED ALWAYS AS (to_tsvector('simple', code)) STORED
);
CREATE TRIGGER lots_updated BEFORE UPDATE ON lots FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX lots_code ON lots(org_id, code);
CREATE INDEX lots_date ON lots(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX lots_batch ON lots(org_id, crop_batch_id) WHERE deleted_at IS NULL;
CREATE INDEX lots_search ON lots USING gin(search);
CREATE INDEX lots_code_trgm ON lots USING gin(code gin_trgm_ops);
CREATE INDEX lots_parents ON lots USING gin(parent_ids);

-- Where a lot came from: one row per place (plot, row via plant ids, or single plant).
CREATE TABLE lot_sources (
  id        uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id    uuid NOT NULL REFERENCES orgs(id),
  lot_id    uuid NOT NULL REFERENCES lots(id),
  farm_id   uuid NOT NULL REFERENCES farms(id),
  block_id  uuid, field_id uuid, plot_id uuid, plant_id uuid,
  qty       numeric CHECK (qty >= 0),
  count     int CHECK (count >= 0)
);
CREATE INDEX lot_sources_lot ON lot_sources(lot_id);
CREATE INDEX lot_sources_plant ON lot_sources(org_id, plant_id) WHERE plant_id IS NOT NULL;
CREATE INDEX lot_sources_plot ON lot_sources(org_id, plot_id) WHERE plot_id IS NOT NULL;

-- Append-only history of what happened to a lot.
CREATE TABLE lot_moves (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  lot_id      uuid NOT NULL REFERENCES lots(id),
  kind        text NOT NULL CHECK (kind IN ('split','store','process','spoil','sale','sale_return')),
  qty         numeric,
  date        date NOT NULL,
  to_lot      uuid REFERENCES lots(id),
  store_id    uuid REFERENCES features(id),
  ref_id      uuid,                                                      -- sale line
  notes       text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid
);
CREATE INDEX lot_moves_lot ON lot_moves(lot_id, created_at);

-- ---------------------------------------------------------------- sales
CREATE TABLE sales (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  party_id     uuid REFERENCES parties(id),                              -- null = walk-in
  date         date NOT NULL,
  status       text NOT NULL DEFAULT 'confirmed' CHECK (status IN ('pending','confirmed','paid','cancelled','rejected')),
  subtotal     numeric NOT NULL DEFAULT 0,
  discount     numeric NOT NULL DEFAULT 0 CHECK (discount >= 0),
  total        numeric NOT NULL DEFAULT 0,
  paid         numeric NOT NULL DEFAULT 0 CHECK (paid >= 0),
  invoice_no   text NOT NULL DEFAULT '' CHECK (length(invoice_no) <= 60),
  notes        text NOT NULL DEFAULT '',
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  device_time  timestamptz,
  deleted_at   timestamptz,
  CHECK (discount <= subtotal)
);
CREATE TRIGGER sales_updated BEFORE UPDATE ON sales FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX sales_date ON sales(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX sales_party ON sales(org_id, party_id) WHERE deleted_at IS NULL;

CREATE TABLE sale_lines (
  id        uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id    uuid NOT NULL REFERENCES orgs(id),
  sale_id   uuid NOT NULL REFERENCES sales(id),
  lot_id    uuid NOT NULL REFERENCES lots(id),
  qty       numeric NOT NULL CHECK (qty > 0),
  price     numeric NOT NULL CHECK (price >= 0),                         -- per lot unit
  amount    numeric GENERATED ALWAYS AS (round(qty * price, 2)) STORED
);
CREATE INDEX sale_lines_sale ON sale_lines(sale_id);
CREATE INDEX sale_lines_lot ON sale_lines(lot_id);

COMMENT ON COLUMN payments.allocations IS '[{"purchase_id": uuid, "amount": n}] for out, [{"sale_id": uuid, "amount": n}] for in';
