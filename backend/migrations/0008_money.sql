-- 0008_money: people (workers without login), attendance, the worker money ledger, expenses,
-- payments (to/from parties, allocated to purchases) and budgets (DATA_MODEL.md §People & money).
-- The worker ledger is append-only: a mistake is fixed with a reversing entry, never by editing or
-- deleting. `effect` is the signed change of "what the worker owes the farm": advance/loan/wage_paid/
-- deduction raise it; wage_earned/bonus/repayment lower it; adjustment carries its own sign.
-- Only status='posted' rows count; advances waiting for approval are 'pending'.

INSERT INTO lookup_lists(key, names) VALUES
 ('job',              '{"en":"Job","hi":"काम"}'),
 ('skill',            '{"en":"Skill","hi":"कौशल"}'),
 ('expense_category', '{"en":"Expense category","hi":"खर्च श्रेणी"}');
INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('job','labourer','{"en":"Labourer","hi":"मज़दूर"}',1),
 ('job','supervisor','{"en":"Supervisor","hi":"सुपरवाइज़र"}',2),
 ('job','tractor_driver','{"en":"Tractor driver","hi":"ट्रैक्टर चालक"}',3),
 ('job','sprayer','{"en":"Sprayer","hi":"छिड़काव कर्मी"}',4),
 ('job','irrigator','{"en":"Irrigation worker","hi":"सिंचाई कर्मी"}',5),
 ('job','watchman','{"en":"Watchman","hi":"चौकीदार"}',6),
 ('job','other','{"en":"Other","hi":"अन्य"}',99),
 ('skill','pruning','{"en":"Pruning","hi":"छंटाई"}',1),
 ('skill','grafting','{"en":"Grafting","hi":"कलम बांधना"}',2),
 ('skill','spraying','{"en":"Spraying","hi":"छिड़काव"}',3),
 ('skill','driving','{"en":"Driving","hi":"वाहन चलाना"}',4),
 ('skill','harvesting','{"en":"Harvesting","hi":"कटाई"}',5),
 ('skill','irrigation','{"en":"Irrigation","hi":"सिंचाई"}',6),
 ('expense_category','labour','{"en":"Labour (contract)","hi":"मज़दूरी (ठेका)"}',1),
 ('expense_category','fuel','{"en":"Fuel","hi":"ईंधन"}',2),
 ('expense_category','electricity','{"en":"Electricity","hi":"बिजली"}',3),
 ('expense_category','repairs','{"en":"Repairs","hi":"मरम्मत"}',4),
 ('expense_category','transport','{"en":"Transport","hi":"ढुलाई"}',5),
 ('expense_category','machine_hire','{"en":"Machine hire","hi":"मशीन किराया"}',6),
 ('expense_category','rent','{"en":"Land / rent","hi":"किराया"}',7),
 ('expense_category','food','{"en":"Food and tea","hi":"खाना-चाय"}',8),
 ('expense_category','fees','{"en":"Fees and tests","hi":"शुल्क और जाँच"}',9),
 ('expense_category','other','{"en":"Other","hi":"अन्य"}',99);

-- ---------------------------------------------------------------- people
CREATE TABLE people (
  id                     uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id                 uuid NOT NULL REFERENCES orgs(id),
  name                   text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  type                   text NOT NULL CHECK (type IN ('permanent','seasonal','daily','contract','family')),
  phone_enc              bytea,
  emergency_contact_name text NOT NULL DEFAULT '' CHECK (length(emergency_contact_name) <= 120),
  emergency_phone_enc    bytea,
  job                    uuid REFERENCES lookup_values(id),
  skills                 uuid[] NOT NULL DEFAULT '{}',
  wage_type              text CHECK (wage_type IN ('daily','monthly','piece')),
  wage_rate              numeric CHECK (wage_rate >= 0),
  joined_on              date,
  left_on                date,
  accommodation          boolean NOT NULL DEFAULT false,
  user_id                uuid REFERENCES users(id) ON DELETE SET NULL,
  party_id               uuid REFERENCES parties(id),
  active                 boolean NOT NULL DEFAULT true,
  notes                  text NOT NULL DEFAULT '',
  version                int NOT NULL DEFAULT 1,
  created_at             timestamptz NOT NULL DEFAULT now(),
  created_by             uuid,
  updated_at             timestamptz NOT NULL DEFAULT now(),
  updated_by             uuid,
  device_time            timestamptz,
  deleted_at             timestamptz,
  search                 tsvector GENERATED ALWAYS AS (to_tsvector('simple', name)) STORED
);
CREATE TRIGGER people_updated BEFORE UPDATE ON people FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX people_name ON people(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX people_updated_idx ON people(org_id, updated_at DESC, id DESC);
CREATE INDEX people_search ON people USING gin(search);
CREATE INDEX people_name_trgm ON people USING gin(name gin_trgm_ops);
CREATE UNIQUE INDEX people_user ON people(org_id, user_id) WHERE user_id IS NOT NULL AND deleted_at IS NULL;
COMMENT ON COLUMN people.name IS 'pii=identity(T1) basis=contract(org is fiduciary) retention=org+grace';
COMMENT ON COLUMN people.phone_enc IS 'pii=contact(T2 AES-GCM) basis=contract retention=org+grace';
COMMENT ON COLUMN people.emergency_contact_name IS 'pii=identity(third party) basis=contract retention=org+grace';
COMMENT ON COLUMN people.emergency_phone_enc IS 'pii=contact(third party, T2 AES-GCM) basis=contract retention=org+grace';
COMMENT ON COLUMN people.wage_rate IS 'pii=financial(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN people.notes IS 'pii=free_text(UI says: no health, ID or bank details) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- attendance (one row per person per day)
CREATE TABLE attendance (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  person_id   uuid NOT NULL REFERENCES people(id),
  date        date NOT NULL,
  status      text NOT NULL CHECK (status IN ('present','half','absent','leave','off')),
  hours       numeric CHECK (hours BETWEEN 0 AND 24),
  overtime_h  numeric CHECK (overtime_h BETWEEN 0 AND 24),
  field_id    uuid REFERENCES fields(id),
  shift       text NOT NULL DEFAULT '' CHECK (length(shift) <= 40),
  notes       text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER attendance_updated BEFORE UPDATE ON attendance FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX attendance_person_day ON attendance(person_id, date) WHERE deleted_at IS NULL;
CREATE INDEX attendance_date ON attendance(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN attendance.status IS 'pii=employment(leave reason is not stored) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- worker money ledger (append-only)
CREATE TABLE worker_ledger (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  person_id   uuid NOT NULL REFERENCES people(id),
  date        date NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('advance','loan','wage_earned','bonus','deduction','repayment','wage_paid','adjustment')),
  amount      numeric NOT NULL CHECK (amount <> 0),       -- as entered (> 0 except adjustment)
  effect      numeric NOT NULL,                           -- signed change of what the worker owes the farm
  method      text CHECK (method IN ('cash','bank','upi')),
  ref         text NOT NULL DEFAULT '' CHECK (length(ref) <= 120),
  period_from date,                                       -- wage_earned from attendance
  period_to   date,
  settles     uuid[] NOT NULL DEFAULT '{}',               -- entries this one crosses off
  settled_by  uuid REFERENCES worker_ledger(id),          -- set when a later entry crosses this one off
  reverses    uuid REFERENCES worker_ledger(id),          -- correction of an earlier entry
  reversed_by uuid REFERENCES worker_ledger(id),
  status      text NOT NULL DEFAULT 'posted' CHECK (status IN ('posted','pending','rejected')),
  source      text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes       text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  CHECK (kind = 'adjustment' OR amount > 0),
  CHECK ((period_from IS NULL) = (period_to IS NULL) AND (period_from IS NULL OR period_from <= period_to))
);
CREATE TRIGGER worker_ledger_updated BEFORE UPDATE ON worker_ledger FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX worker_ledger_person ON worker_ledger(org_id, person_id, date DESC, id DESC);
CREATE INDEX worker_ledger_date ON worker_ledger(org_id, date DESC, id DESC);
COMMENT ON COLUMN worker_ledger.amount IS 'pii=financial(T1) basis=contract(business record) retention=org+grace';
COMMENT ON COLUMN worker_ledger.effect IS 'pii=financial(T1) basis=contract(business record) retention=org+grace';
COMMENT ON COLUMN worker_ledger.notes IS 'pii=free_text basis=contract retention=org+grace';

CREATE VIEW worker_balance AS
  SELECT person_id, org_id, sum(effect) AS balance
  FROM worker_ledger WHERE status = 'posted' GROUP BY person_id, org_id;

-- ---------------------------------------------------------------- expenses
CREATE TABLE expenses (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  date         date NOT NULL,
  category     uuid NOT NULL REFERENCES lookup_values(id),
  amount       numeric NOT NULL CHECK (amount > 0),
  party_id     uuid REFERENCES parties(id),
  paid_by      uuid REFERENCES users(id) ON DELETE SET NULL,
  method       text CHECK (method IN ('cash','bank','upi','credit')),
  target_type  text CHECK (target_type IN ('farm','field','crop_batch')),
  target_id    uuid,
  farm_id      uuid REFERENCES farms(id),                 -- derived from the target (scope + reports)
  status       text NOT NULL DEFAULT 'posted' CHECK (status IN ('posted','pending','rejected')),
  notes        text NOT NULL DEFAULT '',
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  device_time  timestamptz,
  deleted_at   timestamptz,
  CHECK ((target_type IS NULL) = (target_id IS NULL))
);
CREATE TRIGGER expenses_updated BEFORE UPDATE ON expenses FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX expenses_date ON expenses(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX expenses_category ON expenses(org_id, category, date) WHERE deleted_at IS NULL;
CREATE INDEX expenses_target ON expenses(org_id, target_type, target_id) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- payments (to / from parties)
CREATE TABLE payments (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  party_id     uuid NOT NULL REFERENCES parties(id),
  direction    text NOT NULL CHECK (direction IN ('in','out')),
  amount       numeric NOT NULL CHECK (amount > 0),
  date         date NOT NULL,
  method       text CHECK (method IN ('cash','bank','upi','cheque')),
  ref          text NOT NULL DEFAULT '' CHECK (length(ref) <= 120),
  allocations  jsonb NOT NULL DEFAULT '[]',               -- [{"purchase_id": uuid, "amount": n}]; sales in M6
  status       text NOT NULL DEFAULT 'posted' CHECK (status IN ('posted','pending','rejected')),
  notes        text NOT NULL DEFAULT '',
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  device_time  timestamptz,
  deleted_at   timestamptz
);
CREATE TRIGGER payments_updated BEFORE UPDATE ON payments FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX payments_date ON payments(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX payments_party ON payments(org_id, party_id) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- budgets
CREATE TABLE budgets (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  name         text NOT NULL DEFAULT '' CHECK (length(name) <= 120),
  period_from  date NOT NULL,
  period_to    date NOT NULL CHECK (period_to >= period_from),
  category     uuid REFERENCES lookup_values(id),         -- null = every category
  target_type  text CHECK (target_type IN ('farm','field','crop_batch')),
  target_id    uuid,
  amount       numeric NOT NULL CHECK (amount >= 0),
  notes        text NOT NULL DEFAULT '',
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  deleted_at   timestamptz,
  CHECK ((target_type IS NULL) = (target_id IS NULL))
);
CREATE TRIGGER budgets_updated BEFORE UPDATE ON budgets FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX budgets_period ON budgets(org_id, period_from DESC, id DESC) WHERE deleted_at IS NULL;
