-- 0007_stock: items, stock ledger, parties, purchases, the approval engine, activity inputs
-- (DATA_MODEL.md §Stock & buying, §Tenancy approval_rules/approvals, §Work activity_inputs; RULES §2).
-- Quantities are in the item's own unit. The stock ledger is append-only: a mistake is fixed with a new
-- `adjust` move, never by editing a move. Issue cost is FIFO over purchase_in/return/adjust(+) layers.

INSERT INTO lookup_lists(key, names) VALUES
 ('item_category', '{"en":"Item category","hi":"वस्तु श्रेणी"}');
INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('item_category','seed','{"en":"Seed / planting material","hi":"बीज / रोपण सामग्री"}',1),
 ('item_category','fertilizer','{"en":"Fertiliser","hi":"उर्वरक"}',2),
 ('item_category','pesticide','{"en":"Pesticide","hi":"कीटनाशक"}',3),
 ('item_category','fungicide','{"en":"Fungicide","hi":"फफूंदनाशक"}',4),
 ('item_category','herbicide','{"en":"Herbicide","hi":"खरपतवारनाशक"}',5),
 ('item_category','bio_input','{"en":"Bio input","hi":"जैव आदान"}',6),
 ('item_category','fuel','{"en":"Fuel","hi":"ईंधन"}',7),
 ('item_category','spare','{"en":"Spare part","hi":"कल-पुर्जा"}',8),
 ('item_category','packaging','{"en":"Packaging","hi":"पैकेजिंग"}',9),
 ('item_category','tool','{"en":"Tool","hi":"औज़ार"}',10),
 ('item_category','ppe','{"en":"Protective gear (PPE)","hi":"सुरक्षा उपकरण"}',11),
 ('item_category','other','{"en":"Other","hi":"अन्य"}',99);

-- ---------------------------------------------------------------- items
CREATE TABLE items (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  name          text NOT NULL CHECK (length(name) BETWEEN 1 AND 160),
  category      uuid NOT NULL REFERENCES lookup_values(id),
  catalog_id    uuid REFERENCES catalog_items(id),
  unit          text NOT NULL REFERENCES units(code),
  min_stock     numeric CHECK (min_stock >= 0),
  reorder_qty   numeric CHECK (reorder_qty >= 0),
  store_id      uuid REFERENCES features(id),
  default_price numeric CHECK (default_price >= 0),
  notes         text NOT NULL DEFAULT '',
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  search        tsvector GENERATED ALWAYS AS (to_tsvector('simple', name)) STORED
);
CREATE TRIGGER items_updated BEFORE UPDATE ON items FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX items_name ON items(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX items_updated_idx ON items(org_id, updated_at DESC, id DESC);
CREATE INDEX items_search ON items USING gin(search);
CREATE INDEX items_name_trgm ON items USING gin(name gin_trgm_ops);

-- ---------------------------------------------------------------- stock ledger
CREATE TABLE stock_moves (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  item_id     uuid NOT NULL REFERENCES items(id),
  kind        text NOT NULL CHECK (kind IN ('purchase_in','issue','return','adjust','damage','transfer','harvest_in','sale_out')),
  qty         numeric NOT NULL CHECK (qty <> 0),          -- signed: + into stock, − out of stock
  unit_cost   numeric CHECK (unit_cost >= 0),             -- in: price paid; out: FIFO cost
  batch_no    text NOT NULL DEFAULT '' CHECK (length(batch_no) <= 60),
  expiry_on   date,
  store_id    uuid REFERENCES features(id),
  ref_entity  text,                                       -- purchases | activities | …
  ref_id      uuid,
  date        date NOT NULL,
  source      text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes       text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  device_time timestamptz
);
CREATE INDEX stock_moves_item ON stock_moves(org_id, item_id, date, id);
CREATE INDEX stock_moves_date ON stock_moves(org_id, date DESC, id DESC);
CREATE INDEX stock_moves_ref ON stock_moves(ref_entity, ref_id);

CREATE VIEW item_stock AS
  SELECT item_id, org_id, sum(qty) AS balance,
         min(expiry_on) FILTER (WHERE qty > 0 AND expiry_on IS NOT NULL) AS next_expiry
  FROM stock_moves GROUP BY item_id, org_id;

-- ---------------------------------------------------------------- parties (suppliers, buyers, …)
CREATE TABLE parties (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  kind         text NOT NULL CHECK (kind IN ('supplier','buyer','service','labour_contractor','lab','vet','transporter')),
  name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 160),
  contact_name text NOT NULL DEFAULT '' CHECK (length(contact_name) <= 120),
  phone_enc    bytea,
  gstin        text NOT NULL DEFAULT '' CHECK (gstin = '' OR gstin ~ '^[0-9A-Z]{15}$'),
  terms        text NOT NULL DEFAULT '' CHECK (length(terms) <= 500),
  credit_days  int CHECK (credit_days BETWEEN 0 AND 365),
  rating       smallint CHECK (rating BETWEEN 1 AND 5),
  products     text[] NOT NULL DEFAULT '{}',
  notes        text NOT NULL DEFAULT '',
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  device_time  timestamptz,
  deleted_at   timestamptz,
  search       tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || contact_name)) STORED
);
CREATE TRIGGER parties_updated BEFORE UPDATE ON parties FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX parties_name ON parties(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX parties_search ON parties USING gin(search);
CREATE INDEX parties_name_trgm ON parties USING gin(name gin_trgm_ops);
COMMENT ON COLUMN parties.name IS 'pii=identity(may be a sole trader) basis=contract retention=org+grace';
COMMENT ON COLUMN parties.contact_name IS 'pii=identity basis=contract retention=org+grace';
COMMENT ON COLUMN parties.phone_enc IS 'pii=contact(T2 AES-GCM) basis=contract retention=org+grace';
COMMENT ON COLUMN parties.notes IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- purchases
CREATE TABLE purchases (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  party_id     uuid REFERENCES parties(id),
  date         date NOT NULL,
  status       text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','pending','approved','ordered','received','paid','cancelled','rejected')),
  total        numeric NOT NULL DEFAULT 0 CHECK (total >= 0),
  paid         numeric NOT NULL DEFAULT 0 CHECK (paid >= 0),
  invoice_no   text NOT NULL DEFAULT '' CHECK (length(invoice_no) <= 60),
  is_asset     boolean NOT NULL DEFAULT false,
  received_at  timestamptz,
  notes        text NOT NULL DEFAULT '',
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  device_time  timestamptz,
  deleted_at   timestamptz
);
CREATE TRIGGER purchases_updated BEFORE UPDATE ON purchases FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX purchases_date ON purchases(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX purchases_party ON purchases(org_id, party_id) WHERE deleted_at IS NULL;

CREATE TABLE purchase_lines (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  purchase_id uuid NOT NULL REFERENCES purchases(id) ON DELETE CASCADE,
  item_id     uuid NOT NULL REFERENCES items(id),
  qty         numeric NOT NULL CHECK (qty > 0),
  price       numeric CHECK (price >= 0),                 -- per unit, before tax
  tax_pct     numeric NOT NULL DEFAULT 0 CHECK (tax_pct BETWEEN 0 AND 100),
  batch_no    text NOT NULL DEFAULT '' CHECK (length(batch_no) <= 60),
  expiry_on   date,
  sort        int NOT NULL DEFAULT 0
);
CREATE INDEX purchase_lines_purchase ON purchase_lines(purchase_id, sort);

-- ---------------------------------------------------------------- approval engine (RULES §2)
CREATE TABLE approval_rules (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id           uuid NOT NULL REFERENCES orgs(id),
  kind             text NOT NULL CHECK (kind IN ('purchase','asset_purchase','payment','expense','worker_advance','chemical_application','sale_discount')),
  min_amount       numeric NOT NULL DEFAULT 0 CHECK (min_amount >= 0),
  approver_role_id uuid REFERENCES roles(id),             -- both NULL = requester's reports_to (else anyone with approvals.approve)
  approver_user_id uuid REFERENCES users(id),
  enabled          boolean NOT NULL DEFAULT true,
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL DEFAULT now(),
  created_by       uuid,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  updated_by       uuid,
  deleted_at       timestamptz
);
CREATE TRIGGER approval_rules_updated BEFORE UPDATE ON approval_rules FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX approval_rules_kind ON approval_rules(org_id, kind) WHERE deleted_at IS NULL;

CREATE TABLE approvals (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id           uuid NOT NULL REFERENCES orgs(id),
  kind             text NOT NULL,
  entity_type      text NOT NULL,
  entity_id        uuid NOT NULL,
  rule_id          uuid REFERENCES approval_rules(id),
  amount           numeric,
  summary          text NOT NULL DEFAULT '',
  requested_by     uuid NOT NULL REFERENCES users(id),
  approver_role_id uuid REFERENCES roles(id),
  approver_user_id uuid REFERENCES users(id),
  status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','rejected','cancelled')),
  decided_by       uuid REFERENCES users(id),
  decided_at       timestamptz,
  comment          text NOT NULL DEFAULT '' CHECK (length(comment) <= 1000),
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX approvals_inbox ON approvals(org_id, status, created_at DESC, id DESC);
CREATE UNIQUE INDEX approvals_one_pending ON approvals(entity_type, entity_id) WHERE status = 'pending';
COMMENT ON COLUMN approvals.requested_by IS 'pii=reference(user) basis=contract retention=org+grace';
COMMENT ON COLUMN approvals.decided_by IS 'pii=reference(user) basis=contract retention=org+grace';
COMMENT ON COLUMN approvals.comment IS 'pii=free_text(may name a person) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- activity inputs (→ stock issue when the activity is done)
CREATE TABLE activity_inputs (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  activity_id uuid NOT NULL REFERENCES activities(id),
  item_id     uuid NOT NULL REFERENCES items(id),
  qty         numeric NOT NULL CHECK (qty > 0),
  cost        numeric,                                    -- FIFO cost once issued
  issued      boolean NOT NULL DEFAULT false,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  deleted_at  timestamptz
);
CREATE INDEX activity_inputs_activity ON activity_inputs(activity_id) WHERE deleted_at IS NULL;

-- PHI/REI checks look up done sprays by place.
CREATE INDEX activities_chem ON activities(org_id, farm_id, done_at) WHERE deleted_at IS NULL AND chem ? 'product_id';
