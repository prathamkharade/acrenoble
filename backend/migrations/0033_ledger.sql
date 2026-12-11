-- M13-B1: double-entry ledger (DATA_MODEL "M13", RULES §17).
-- The ledger is derived, never typed twice: deferred constraint triggers on every money table call
-- ledger_sync_<table>(id) at COMMIT, in the writer's transaction, on the row's final state. A sync builds
-- the entry the row should have (source = entity, id, event) and compares it with the live one: equal →
-- nothing; different → the live entry is reversed and the new one posted. So retries, edits, approvals,
-- jobs and the backfill (ledger_sync_all) are all idempotent. Users type only manual journals.
-- A posting dated in a locked fiscal period raises SQLSTATE AN001 → 409 period_locked.

-- ---------------------------------------------------------------- tables
CREATE TABLE accounts (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  code        text NOT NULL CHECK (length(code) BETWEEN 1 AND 20),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  type        text NOT NULL CHECK (type IN ('asset','liability','equity','income','expense')),
  parent_id   uuid REFERENCES accounts(id),
  system_key  text CHECK (length(system_key) <= 80),        -- cash, bank, ar, ap, stock, … exp:<lookup id>; null = user account
  party_id    uuid REFERENCES parties(id),                   -- optional sub-ledger account of one party
  active      boolean NOT NULL DEFAULT true,
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  UNIQUE (org_id, code),
  UNIQUE (org_id, system_key)
);
CREATE TRIGGER accounts_updated BEFORE UPDATE ON accounts FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE fiscal_periods (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 40),
  from_on     date NOT NULL,
  to_on       date NOT NULL,
  locked_at   timestamptz,
  locked_by   uuid,
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  CHECK (from_on <= to_on)
);
CREATE INDEX fiscal_periods_org ON fiscal_periods(org_id, from_on);

CREATE TABLE journal_entries (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  no            text NOT NULL,                               -- J<yy>-NNNNN per org
  date          date NOT NULL,
  narration     text NOT NULL DEFAULT '' CHECK (length(narration) <= 500),
  source_entity text NOT NULL,                               -- purchases, sales, sale_returns, payments, expenses,
  source_id     uuid NOT NULL,                               -- worker_ledger, stock_moves, assets, journal (manual)
  source_event  text NOT NULL,                               -- received, paid, confirmed, freight, return, posted, dep:YYYY-MM, manual
  status        text NOT NULL DEFAULT 'posted' CHECK (status IN ('posted','pending','rejected')),
  reverses      uuid REFERENCES journal_entries(id),
  reversed_by   uuid REFERENCES journal_entries(id),
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  UNIQUE (org_id, no)
);
-- one live entry per source event (a reversal and the entry it reverses are not live)
CREATE UNIQUE INDEX journal_entries_live ON journal_entries(org_id, source_entity, source_id, source_event)
  WHERE reverses IS NULL AND reversed_by IS NULL AND status <> 'rejected';
CREATE INDEX journal_entries_date ON journal_entries(org_id, date);
CREATE INDEX journal_entries_source ON journal_entries(source_entity, source_id);

CREATE TABLE journal_lines (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  entry_id    uuid NOT NULL REFERENCES journal_entries(id),
  account_id  uuid NOT NULL REFERENCES accounts(id),
  debit       numeric NOT NULL DEFAULT 0 CHECK (debit >= 0),
  credit      numeric NOT NULL DEFAULT 0 CHECK (credit >= 0),
  party_id    uuid REFERENCES parties(id),
  person_id   uuid REFERENCES people(id),                    -- worker sub-ledger
  target_type text CHECK (target_type IN ('farm','field','crop_batch','asset','animal_group')),
  target_id   uuid,
  memo        text NOT NULL DEFAULT '' CHECK (length(memo) <= 200),
  sort        int NOT NULL DEFAULT 0,
  CHECK ((debit > 0) <> (credit > 0)),
  CHECK ((target_type IS NULL) = (target_id IS NULL))
);
COMMENT ON COLUMN journal_lines.person_id IS 'pii=financial(T1: a worker''s money, copied from worker_ledger) basis=contract(business record) retention=org+grace';
COMMENT ON COLUMN journal_lines.memo IS 'pii=free_text basis=contract retention=org+grace';
COMMENT ON COLUMN journal_entries.narration IS 'pii=free_text(manual journals may name people) basis=contract retention=org+grace';
CREATE INDEX journal_lines_entry ON journal_lines(entry_id);
CREATE INDEX journal_lines_account ON journal_lines(org_id, account_id);
CREATE INDEX journal_lines_party ON journal_lines(party_id) WHERE party_id IS NOT NULL;

CREATE TABLE ledger_counters (
  org_id uuid NOT NULL REFERENCES orgs(id),
  yy     int NOT NULL,
  n      int NOT NULL DEFAULT 0,
  PRIMARY KEY (org_id, yy)
);

-- purchases paid straight from the purchase (not through a payment) and the receive date
ALTER TABLE purchases
  ADD COLUMN received_on    date,
  ADD COLUMN paid_direct    numeric NOT NULL DEFAULT 0 CHECK (paid_direct >= 0),
  ADD COLUMN paid_direct_on date;
UPDATE purchases p SET received_on = coalesce(
    (SELECT min(m.date) FROM stock_moves m WHERE m.ref_entity='purchases' AND m.ref_id=p.id),
    (SELECT min(a.purchase_on) FROM assets a WHERE a.purchase_id=p.id),
    (p.received_at AT TIME ZONE org_tz(p.org_id))::date)
  WHERE p.received_at IS NOT NULL;
UPDATE purchases p SET paid_direct = greatest(p.paid - coalesce((SELECT sum((al->>'amount')::numeric)
    FROM payments y, jsonb_array_elements(y.allocations) al
    WHERE y.org_id=p.org_id AND y.status='posted' AND y.deleted_at IS NULL AND al->>'purchase_id' = p.id::text), 0), 0)
  WHERE p.paid > 0;
UPDATE purchases SET paid_direct_on = coalesce(received_on, date) WHERE paid_direct > 0;

-- ---------------------------------------------------------------- immutability
CREATE FUNCTION ledger_purging() RETURNS boolean LANGUAGE sql STABLE AS
  $$ SELECT coalesce(current_setting('app.purging', true), '') = 'on' $$;

CREATE FUNCTION journal_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF ledger_purging() THEN
    RETURN coalesce(NEW, OLD);
  END IF;
  IF TG_OP = 'DELETE' THEN
    RAISE EXCEPTION 'journal rows are never deleted; post a reversal' USING ERRCODE = 'AN002';
  END IF;
  IF TG_TABLE_NAME = 'journal_lines' THEN
    RAISE EXCEPTION 'journal lines are immutable' USING ERRCODE = 'AN002';
  END IF;
  -- entries: only the reversal link and the approval status of a pending manual journal may change
  IF (NEW.org_id, NEW.no, NEW.date, NEW.narration, NEW.source_entity, NEW.source_id, NEW.source_event, NEW.reverses)
     IS DISTINCT FROM (OLD.org_id, OLD.no, OLD.date, OLD.narration, OLD.source_entity, OLD.source_id, OLD.source_event, OLD.reverses)
     OR (NEW.status IS DISTINCT FROM OLD.status AND OLD.status <> 'pending')
     OR (OLD.reversed_by IS NOT NULL AND NEW.reversed_by IS DISTINCT FROM OLD.reversed_by) THEN
    RAISE EXCEPTION 'journal entries are immutable once posted' USING ERRCODE = 'AN002';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER journal_entries_immutable BEFORE UPDATE OR DELETE ON journal_entries
  FOR EACH ROW EXECUTE FUNCTION journal_immutable();
CREATE TRIGGER journal_lines_immutable BEFORE UPDATE OR DELETE ON journal_lines
  FOR EACH ROW EXECUTE FUNCTION journal_immutable();

-- Σdebit = Σcredit per entry, checked at commit
CREATE FUNCTION journal_balanced() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE d numeric; c numeric; n int;
BEGIN
  SELECT coalesce(sum(debit),0), coalesce(sum(credit),0), count(*) INTO d, c, n FROM journal_lines WHERE entry_id = NEW.entry_id;
  IF abs(d - c) >= 0.005 OR n < 2 THEN
    RAISE EXCEPTION 'journal entry % is not balanced (debit %, credit %)', NEW.entry_id, d, c USING ERRCODE = 'AN003';
  END IF;
  RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER journal_lines_balanced AFTER INSERT ON journal_lines
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION journal_balanced();

-- ---------------------------------------------------------------- chart of accounts
-- Indian small-business template (accrual). system_key accounts can be renamed, never deleted.
CREATE FUNCTION ledger_ensure_accounts(p_org uuid) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM accounts WHERE org_id = p_org AND system_key = 'cash') THEN
    RETURN;
  END IF;
  INSERT INTO accounts(org_id, code, name, type, system_key)
  SELECT p_org, t.code, t.name, t.type, t.k FROM (VALUES
    ('1100','Cash in hand','asset','cash'),
    ('1110','Bank and UPI','asset','bank'),
    ('1200','Receivables (buyers)','asset','ar'),
    ('1300','Stock of inputs','asset','stock'),
    ('1310','Input tax (GST paid)','asset','input_tax'),
    ('1400','Workers: advances less wages due','asset','workers'),
    ('1500','Machines, tools and buildings','asset','fixed_assets'),
    ('1510','Accumulated depreciation','asset','acc_depreciation'),
    ('2100','Payables (suppliers)','liability','ap'),
    ('2200','Output tax (GST collected)','liability','output_tax'),
    ('2300','Loans taken','liability','loans'),
    ('3100','Owner''s capital','equity','capital'),
    ('3200','Retained earnings','equity','retained'),
    ('3300','Opening balances','equity','opening'),
    ('4100','Sales of produce','income','sales'),
    ('4110','Sales returns','income','sales_returns'),
    ('4200','Other income','income','other_income'),
    ('4300','Stock gains','income','stock_gain'),
    ('5100','Inputs used (seed, fertiliser, sprays)','expense','inputs_used'),
    ('5200','Wages','expense','wages'),
    ('5210','Worker deductions and adjustments','expense','worker_adjust'),
    ('5300','Freight','expense','freight'),
    ('5400','Depreciation','expense','depreciation'),
    ('5500','Stock loss and damage','expense','stock_loss'),
    ('5600','Interest','expense','interest'),
    ('5900','Other expenses','expense','other_expense')
  ) AS t(code, name, type, k)
  ON CONFLICT DO NOTHING;
END $$;

-- ledger_acct finds a system account, creating an expense-category account (exp:<lookup id>) on first use.
CREATE FUNCTION ledger_acct(p_org uuid, p_key text) RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE r uuid; v_name text; v_code int;
BEGIN
  SELECT id INTO r FROM accounts WHERE org_id = p_org AND system_key = p_key;
  IF r IS NOT NULL THEN RETURN r; END IF;
  PERFORM ledger_ensure_accounts(p_org);
  SELECT id INTO r FROM accounts WHERE org_id = p_org AND system_key = p_key;
  IF r IS NOT NULL THEN RETURN r; END IF;
  IF p_key LIKE 'exp:%' THEN
    SELECT left(coalesce(labels->>'en', code), 120) INTO v_name FROM lookup_values WHERE id::text = substr(p_key, 5);
    PERFORM pg_advisory_xact_lock(hashtextextended('ledger_acct:' || p_org::text, 0));
    SELECT id INTO r FROM accounts WHERE org_id = p_org AND system_key = p_key;
    IF r IS NOT NULL THEN RETURN r; END IF;
    SELECT coalesce(max(code::int), 6000) + 1 INTO v_code FROM accounts
      WHERE org_id = p_org AND code ~ '^6[0-9]{3}$';
    INSERT INTO accounts(org_id, code, name, type, system_key)
      VALUES (p_org, v_code::text, coalesce(v_name, 'Expense'), 'expense', p_key) RETURNING id INTO r;
    RETURN r;
  END IF;
  RAISE EXCEPTION 'unknown ledger account %', p_key;
END $$;

-- ---------------------------------------------------------------- posting core
CREATE FUNCTION ledger_check_open(p_org uuid, p_date date) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM fiscal_periods WHERE org_id = p_org AND locked_at IS NOT NULL AND p_date BETWEEN from_on AND to_on) THEN
    RAISE EXCEPTION 'period_locked: % is in a locked period', p_date USING ERRCODE = 'AN001';
  END IF;
END $$;

CREATE FUNCTION ledger_next_no(p_org uuid, p_date date) RETURNS text LANGUAGE plpgsql AS $$
DECLARE v_yy int := extract(year FROM p_date)::int % 100; v_n int;
BEGIN
  INSERT INTO ledger_counters(org_id, yy, n) VALUES (p_org, v_yy, 1)
    ON CONFLICT (org_id, yy) DO UPDATE SET n = ledger_counters.n + 1 RETURNING n INTO v_n;
  RETURN 'J' || lpad(v_yy::text, 2, '0') || '-' || lpad(v_n::text, 5, '0');
END $$;

-- ledger_reverse posts the mirror of an entry (same date: a locked period refuses it) and links both.
CREATE FUNCTION ledger_reverse(p_entry uuid, p_by uuid DEFAULT NULL) RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE e journal_entries; r uuid;
BEGIN
  SELECT * INTO e FROM journal_entries WHERE id = p_entry FOR UPDATE;
  IF e.reversed_by IS NOT NULL OR e.reverses IS NOT NULL THEN
    RAISE EXCEPTION 'entry % is already reversed or is a reversal', e.no USING ERRCODE = 'AN004';
  END IF;
  PERFORM ledger_check_open(e.org_id, e.date);
  INSERT INTO journal_entries(org_id, no, date, narration, source_entity, source_id, source_event, status, reverses, created_by)
    VALUES (e.org_id, ledger_next_no(e.org_id, e.date), e.date, left('Reversal of ' || e.no || ': ' || e.narration, 500),
            e.source_entity, e.source_id, e.source_event, 'posted', e.id, p_by)
    RETURNING id INTO r;
  INSERT INTO journal_lines(org_id, entry_id, account_id, debit, credit, party_id, person_id, target_type, target_id, memo, sort)
    SELECT org_id, r, account_id, credit, debit, party_id, person_id, target_type, target_id, memo, sort
    FROM journal_lines WHERE entry_id = e.id;
  UPDATE journal_entries SET reversed_by = r WHERE id = e.id;
  RETURN r;
END $$;

-- ledger_post makes the live entry for (entity, id, event) equal to p_lines: a json array of
-- {k: system key | a: account id, dr, cr, party, person, tt, ti}. Lines are netted per account/party/
-- person/target and rounded to 2 decimals; an empty result means "no entry". Returns 1 when it changed
-- anything. With app.ledger_dry = on it only counts the drift (app.ledger_drift) and posts nothing.
CREATE FUNCTION ledger_post(p_org uuid, p_entity text, p_id uuid, p_event text, p_date date, p_narration text, p_lines jsonb)
RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  v_live journal_entries;
  v_want jsonb;
  v_have jsonb;
  v_new uuid;
BEGIN
  IF ledger_purging() THEN RETURN 0; END IF;
  WITH l AS (
    SELECT coalesce((x->>'a')::uuid, ledger_acct(p_org, x->>'k')) AS acct,
           nullif(x->>'party','')::uuid AS party, nullif(x->>'person','')::uuid AS person,
           nullif(x->>'tt','') AS tt, nullif(x->>'ti','')::uuid AS ti,
           coalesce((x->>'dr')::numeric, 0) - coalesce((x->>'cr')::numeric, 0) AS amt
    FROM jsonb_array_elements(coalesce(p_lines, '[]')) x
  ), n AS (
    SELECT acct, party, person, tt, ti, round(sum(amt), 2) AS net FROM l GROUP BY 1,2,3,4,5
  )
  SELECT coalesce(jsonb_agg(jsonb_build_object('a', acct, 'party', party, 'person', person, 'tt', tt, 'ti', ti,
           'dr', greatest(net, 0), 'cr', greatest(-net, 0)) ORDER BY net < 0, acct, party, person, tt, ti), '[]')
    INTO v_want FROM n WHERE net <> 0;

  SELECT * INTO v_live FROM journal_entries
    WHERE org_id = p_org AND source_entity = p_entity AND source_id = p_id AND source_event = p_event
      AND reverses IS NULL AND reversed_by IS NULL AND status <> 'rejected';
  IF v_live.id IS NOT NULL THEN
    SELECT coalesce(jsonb_agg(jsonb_build_object('a', account_id, 'party', party_id, 'person', person_id, 'tt', target_type,
             'ti', target_id, 'dr', debit, 'cr', credit) ORDER BY debit = 0, account_id, party_id, person_id, target_type, target_id), '[]')
      INTO v_have FROM journal_lines WHERE entry_id = v_live.id;
    IF v_live.date = p_date AND v_have = v_want THEN
      RETURN 0;
    END IF;
  ELSIF v_want = '[]'::jsonb THEN
    RETURN 0;
  END IF;

  IF coalesce(current_setting('app.ledger_dry', true), '') = 'on' THEN
    PERFORM set_config('app.ledger_drift', (coalesce(nullif(current_setting('app.ledger_drift', true), ''), '0')::int + 1)::text, true);
    RETURN 1;
  END IF;
  IF v_live.id IS NOT NULL THEN
    PERFORM ledger_reverse(v_live.id);
  END IF;
  IF v_want <> '[]'::jsonb THEN
    PERFORM ledger_check_open(p_org, p_date);
    INSERT INTO journal_entries(org_id, no, date, narration, source_entity, source_id, source_event)
      VALUES (p_org, ledger_next_no(p_org, p_date), p_date, left(coalesce(p_narration, ''), 500), p_entity, p_id, p_event)
      RETURNING id INTO v_new;
    INSERT INTO journal_lines(org_id, entry_id, account_id, debit, credit, party_id, person_id, target_type, target_id, sort)
      SELECT p_org, v_new, (x->>'a')::uuid, (x->>'dr')::numeric, (x->>'cr')::numeric, (x->>'party')::uuid, (x->>'person')::uuid,
             x->>'tt', (x->>'ti')::uuid, (o - 1)::int
      FROM jsonb_array_elements(v_want) WITH ORDINALITY AS t(x, o);
  END IF;
  RETURN 1;
END $$;

-- cash or bank by payment method
CREATE FUNCTION ledger_cash_key(p_method text) RETURNS text LANGUAGE sql IMMUTABLE AS
  $$ SELECT CASE WHEN p_method IS NULL OR p_method = 'cash' THEN 'cash' ELSE 'bank' END $$;

CREATE FUNCTION ledger_line(p_key text, p_dr numeric, p_cr numeric, p_party uuid DEFAULT NULL, p_person uuid DEFAULT NULL,
  p_tt text DEFAULT NULL, p_ti uuid DEFAULT NULL) RETURNS jsonb LANGUAGE sql IMMUTABLE AS
  $$ SELECT jsonb_build_object('k', p_key, 'dr', coalesce(p_dr, 0), 'cr', coalesce(p_cr, 0), 'party', p_party, 'person', p_person, 'tt', p_tt, 'ti', p_ti) $$;

-- ---------------------------------------------------------------- posting rules per source
-- purchases: received → Dr stock (or fixed assets) / Cr payables at the purchase total (incl. tax: the
-- stock module values stock at cost incl. tax, so issues credit stock at the same cost); paid straight
-- from the purchase → Dr payables / Cr cash.
CREATE FUNCTION ledger_sync_purchases(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE p purchases; v_lines jsonb := '[]'; v_pay jsonb := '[]'; n int := 0;
BEGIN
  SELECT * INTO p FROM purchases WHERE id = p_id;
  IF p.id IS NULL THEN RETURN 0; END IF;
  IF p.deleted_at IS NULL AND p.status IN ('received','paid') AND p.total > 0 THEN
    v_lines := jsonb_build_array(
      ledger_line(CASE WHEN p.is_asset THEN 'fixed_assets' ELSE 'stock' END, p.total, 0),
      ledger_line('ap', 0, p.total, p.party_id));
  END IF;
  n := n + ledger_post(p.org_id, 'purchases', p.id, 'received', coalesce(p.received_on, p.date),
    'Purchase received' || CASE WHEN p.invoice_no <> '' THEN ' ' || p.invoice_no ELSE '' END, v_lines);
  IF p.deleted_at IS NULL AND p.paid_direct > 0 THEN
    v_pay := jsonb_build_array(ledger_line('ap', p.paid_direct, 0, p.party_id), ledger_line('cash', 0, p.paid_direct));
  END IF;
  n := n + ledger_post(p.org_id, 'purchases', p.id, 'paid', coalesce(p.paid_direct_on, p.date), 'Purchase paid', v_pay);
  RETURN n;
END $$;

-- sale returns: Dr sales returns / Cr receivables at the credit, while the sale stands.
CREATE FUNCTION ledger_sync_sale_returns(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE r sale_returns; s sales; v_lines jsonb := '[]';
BEGIN
  SELECT * INTO r FROM sale_returns WHERE id = p_id;
  IF r.id IS NULL THEN RETURN 0; END IF;
  SELECT * INTO s FROM sales WHERE id = r.sale_id;
  IF s.deleted_at IS NULL AND s.status IN ('confirmed','paid') AND r.credit > 0 THEN
    v_lines := jsonb_build_array(ledger_line('sales_returns', r.credit, 0), ledger_line('ar', 0, r.credit, s.party_id));
  END IF;
  RETURN ledger_post(r.org_id, 'sale_returns', r.id, 'return', r.date, 'Sale return', v_lines);
END $$;

-- sales: confirmed → Dr receivables / Cr sales at subtotal − discount; freight paid by the farm → Dr freight /
-- Cr payables of the transporter (cash when none). A cancelled sale reverses both and its returns.
CREATE FUNCTION ledger_sync_sales(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE s sales; v_live boolean; v_gross numeric; v_lines jsonb := '[]'; v_fr jsonb := '[]'; n int := 0; r uuid;
BEGIN
  SELECT * INTO s FROM sales WHERE id = p_id;
  IF s.id IS NULL THEN RETURN 0; END IF;
  v_live := s.deleted_at IS NULL AND s.status IN ('confirmed','paid');
  v_gross := s.subtotal - s.discount;
  IF v_live AND v_gross > 0 THEN
    v_lines := jsonb_build_array(ledger_line('ar', v_gross, 0, s.party_id), ledger_line('sales', 0, v_gross));
  END IF;
  n := n + ledger_post(s.org_id, 'sales', s.id, 'confirmed', s.date,
    'Sale' || CASE WHEN s.invoice_no <> '' THEN ' ' || s.invoice_no ELSE '' END, v_lines);
  IF v_live AND s.freight_by = 'farm' AND coalesce(s.freight, 0) > 0 THEN
    v_fr := jsonb_build_array(ledger_line('freight', s.freight, 0),
      CASE WHEN s.transporter_id IS NULL THEN ledger_line('cash', 0, s.freight) ELSE ledger_line('ap', 0, s.freight, s.transporter_id) END);
  END IF;
  n := n + ledger_post(s.org_id, 'sales', s.id, 'freight', s.date, 'Freight on a sale', v_fr);
  FOR r IN SELECT id FROM sale_returns WHERE sale_id = s.id LOOP
    n := n + ledger_sync_sale_returns(r);
  END LOOP;
  RETURN n;
END $$;

-- payments: cash/bank against receivables and payables. Allocations to purchases go to payables, to sales to
-- receivables; the unallocated rest goes to receivables for a buyer (advance / refund) and to payables for
-- everyone else.
CREATE FUNCTION ledger_sync_payments(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE y payments; v_kind text; v_pa numeric; v_sa numeric; v_rest numeric; v_rk text; v_lines jsonb := '[]';
BEGIN
  SELECT * INTO y FROM payments WHERE id = p_id;
  IF y.id IS NULL THEN RETURN 0; END IF;
  IF y.deleted_at IS NULL AND y.status = 'posted' THEN
    SELECT kind INTO v_kind FROM parties WHERE id = y.party_id;
    SELECT coalesce(sum((a->>'amount')::numeric) FILTER (WHERE a ? 'purchase_id' AND a->>'purchase_id' IS NOT NULL), 0),
           coalesce(sum((a->>'amount')::numeric) FILTER (WHERE a ? 'sale_id' AND a->>'sale_id' IS NOT NULL), 0)
      INTO v_pa, v_sa FROM jsonb_array_elements(y.allocations) a;
    v_rk := CASE WHEN v_kind = 'buyer' OR y.sale_return_id IS NOT NULL THEN 'ar' ELSE 'ap' END;
    IF y.direction = 'in' THEN
      v_rest := y.amount + v_pa - v_sa;
      v_lines := jsonb_build_array(ledger_line(ledger_cash_key(y.method), y.amount, 0),
        ledger_line('ap', v_pa, 0, y.party_id), ledger_line('ar', 0, v_sa, y.party_id), ledger_line(v_rk, 0, v_rest, y.party_id));
    ELSE
      v_rest := y.amount - v_pa + v_sa;
      v_lines := jsonb_build_array(ledger_line(ledger_cash_key(y.method), 0, y.amount),
        ledger_line('ap', v_pa, 0, y.party_id), ledger_line('ar', 0, v_sa, y.party_id), ledger_line(v_rk, v_rest, 0, y.party_id));
    END IF;
  END IF;
  RETURN ledger_post(y.org_id, 'payments', y.id, 'posted', y.date,
    CASE WHEN y.direction = 'in' THEN 'Payment received' ELSE 'Payment made' END, v_lines);
END $$;

-- expenses: Dr the category's expense account (cost target kept) / Cr cash, bank or (on credit) payables.
CREATE FUNCTION ledger_sync_expenses(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE x expenses; v_lines jsonb := '[]';
BEGIN
  SELECT * INTO x FROM expenses WHERE id = p_id;
  IF x.id IS NULL THEN RETURN 0; END IF;
  IF x.deleted_at IS NULL AND x.status = 'posted' THEN
    v_lines := jsonb_build_array(ledger_line('exp:' || x.category::text, x.amount, 0, x.party_id, NULL, x.target_type, x.target_id),
      CASE WHEN x.method = 'credit' THEN ledger_line('ap', 0, x.amount, x.party_id) ELSE ledger_line(ledger_cash_key(x.method), 0, x.amount) END);
  END IF;
  RETURN ledger_post(x.org_id, 'expenses', x.id, 'posted', x.date, 'Expense', v_lines);
END $$;

-- worker ledger: the worker account (sub-ledger per person) moves by `effect` (what the worker owes the farm);
-- the other side is wages (earned, bonus), cash/bank (paid, advance, loan, repayment) or adjustments.
CREATE FUNCTION ledger_sync_worker_ledger(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE w worker_ledger; v_other text; v_amt numeric; v_lines jsonb := '[]';
BEGIN
  SELECT * INTO w FROM worker_ledger WHERE id = p_id;
  IF w.id IS NULL THEN RETURN 0; END IF;
  IF w.status = 'posted' AND w.effect <> 0 THEN
    v_other := CASE WHEN w.kind IN ('wage_earned','bonus') THEN 'wages'
                    WHEN w.kind IN ('wage_paid','advance','loan','repayment') THEN ledger_cash_key(w.method)
                    ELSE 'worker_adjust' END;
    v_amt := abs(w.effect);
    IF w.effect > 0 THEN
      v_lines := jsonb_build_array(ledger_line('workers', v_amt, 0, NULL, w.person_id), ledger_line(v_other, 0, v_amt));
    ELSE
      v_lines := jsonb_build_array(ledger_line(v_other, v_amt, 0), ledger_line('workers', 0, v_amt, NULL, w.person_id));
    END IF;
  END IF;
  RETURN ledger_post(w.org_id, 'worker_ledger', w.id, 'posted', w.date, 'Worker: ' || replace(w.kind, '_', ' '), v_lines);
END $$;

-- stock moves at cost: issue → Dr inputs used / Cr stock (return the reverse), damage → stock loss, adjust →
-- gain or loss. Purchases post their own receipt; produce (lots, sales) and transfers are not valued here.
CREATE FUNCTION ledger_sync_stock_moves(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE m stock_moves; v_amt numeric; v_lines jsonb := '[]';
BEGIN
  SELECT * INTO m FROM stock_moves WHERE id = p_id;
  IF m.id IS NULL THEN RETURN 0; END IF;
  v_amt := round(abs(m.qty) * coalesce(m.unit_cost, 0), 2);
  IF v_amt > 0 AND coalesce(m.ref_entity, '') NOT IN ('lots','sales','purchases') THEN
    v_lines := CASE
      WHEN m.kind = 'issue' THEN jsonb_build_array(ledger_line('inputs_used', v_amt, 0), ledger_line('stock', 0, v_amt))
      WHEN m.kind = 'return' THEN jsonb_build_array(ledger_line('stock', v_amt, 0), ledger_line('inputs_used', 0, v_amt))
      WHEN m.kind = 'purchase_in' THEN jsonb_build_array(ledger_line('stock', v_amt, 0), ledger_line('opening', 0, v_amt))
      WHEN m.kind IN ('damage','adjust') AND m.qty < 0 THEN jsonb_build_array(ledger_line('stock_loss', v_amt, 0), ledger_line('stock', 0, v_amt))
      WHEN m.kind = 'adjust' AND m.qty > 0 THEN jsonb_build_array(ledger_line('stock', v_amt, 0), ledger_line('stock_gain', 0, v_amt))
      ELSE '[]'::jsonb END;
  END IF;
  RETURN ledger_post(m.org_id, 'stock_moves', m.id, 'posted', m.date, 'Stock ' || replace(m.kind, '_', ' '), v_lines);
END $$;

-- assets bought outside a purchase (an existing machine entered with its cost) → Dr fixed assets / Cr opening
-- balances. Assets from a received purchase are already in the purchase entry.
CREATE FUNCTION ledger_sync_assets(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE a assets; v_lines jsonb := '[]'; n int := 0; e journal_entries;
BEGIN
  SELECT * INTO a FROM assets WHERE id = p_id;
  IF a.id IS NULL THEN RETURN 0; END IF;
  IF a.deleted_at IS NOT NULL THEN -- a deleted asset takes its depreciation with it
    FOR e IN SELECT * FROM journal_entries WHERE source_entity = 'assets' AND source_id = a.id AND source_event LIKE 'dep:%'
               AND reverses IS NULL AND reversed_by IS NULL LOOP
      n := n + ledger_post(a.org_id, 'assets', a.id, e.source_event, e.date, '', '[]');
    END LOOP;
  END IF;
  IF a.deleted_at IS NULL AND a.purchase_id IS NULL AND coalesce(a.cost, 0) > 0 THEN
    v_lines := jsonb_build_array(ledger_line('fixed_assets', a.cost, 0, NULL, NULL, 'asset', a.id), ledger_line('opening', 0, a.cost));
  END IF;
  RETURN n + ledger_post(a.org_id, 'assets', a.id, 'opening', coalesce(a.purchase_on, (a.created_at AT TIME ZONE org_tz(a.org_id))::date),
    'Asset: ' || a.name, v_lines);
END $$;

-- depreciation: straight line, one entry per completed month (source event dep:YYYY-MM, dated the month's last
-- day) from the purchase month while the asset is in use, capped at its cost. Months in a locked period are
-- left as they are.
CREATE FUNCTION ledger_depreciate(p_org uuid, p_upto date) RETURNS int LANGUAGE plpgsql AS $$
DECLARE a record; v_m date; v_end date; v_month numeric; v_done numeric; v_amt numeric; n int := 0; v_stop date;
BEGIN
  FOR a IN SELECT * FROM assets WHERE org_id = p_org AND deleted_at IS NULL AND coalesce(cost, 0) > 0
             AND useful_life_y IS NOT NULL AND purchase_on IS NOT NULL LOOP
    v_month := round(a.cost / (a.useful_life_y * 12), 2);
    v_stop := CASE WHEN a.status IN ('sold','scrapped') THEN (a.updated_at AT TIME ZONE org_tz(p_org))::date ELSE p_upto END;
    v_done := 0;
    v_m := date_trunc('month', a.purchase_on)::date;
    LOOP
      v_end := (v_m + interval '1 month' - interval '1 day')::date;
      EXIT WHEN v_end >= least(p_upto, v_stop + 1) OR v_done >= a.cost;
      v_amt := least(v_month, a.cost - v_done);
      v_done := v_done + v_amt;
      IF NOT EXISTS (SELECT 1 FROM fiscal_periods WHERE org_id = p_org AND locked_at IS NOT NULL AND v_end BETWEEN from_on AND to_on) THEN
        n := n + ledger_post(p_org, 'assets', a.id, 'dep:' || to_char(v_m, 'YYYY-MM'), v_end, 'Depreciation: ' || a.name,
          jsonb_build_array(ledger_line('depreciation', v_amt, 0, NULL, NULL, 'asset', a.id), ledger_line('acc_depreciation', 0, v_amt)));
      END IF;
      v_m := (v_m + interval '1 month')::date;
    END LOOP;
  END LOOP;
  RETURN n;
END $$;

-- backfill / repair: every source of an org; returns how many source events changed.
CREATE FUNCTION ledger_sync_all(p_org uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE n int := 0; r uuid;
BEGIN
  PERFORM ledger_ensure_accounts(p_org);
  FOR r IN SELECT id FROM purchases WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_purchases(r); END LOOP;
  FOR r IN SELECT id FROM sales WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_sales(r); END LOOP;
  FOR r IN SELECT id FROM payments WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_payments(r); END LOOP;
  FOR r IN SELECT id FROM expenses WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_expenses(r); END LOOP;
  FOR r IN SELECT id FROM worker_ledger WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_worker_ledger(r); END LOOP;
  FOR r IN SELECT id FROM stock_moves WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_stock_moves(r); END LOOP;
  FOR r IN SELECT id FROM assets WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_assets(r); END LOOP;
  n := n + ledger_depreciate(p_org, org_today(p_org));
  RETURN n;
END $$;

-- ledger_drift counts the source events whose live entry differs from what it should be, posting nothing.
CREATE FUNCTION ledger_drift(p_org uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE n int;
BEGIN
  PERFORM set_config('app.ledger_dry', 'on', true);
  PERFORM set_config('app.ledger_drift', '0', true);
  PERFORM ledger_sync_all(p_org);
  n := current_setting('app.ledger_drift', true)::int;
  PERFORM set_config('app.ledger_dry', 'off', true);
  RETURN n;
END $$;

-- ---------------------------------------------------------------- triggers on the money tables
CREATE FUNCTION ledger_trg() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF ledger_purging() THEN RETURN NULL; END IF;
  CASE TG_TABLE_NAME
    WHEN 'purchases' THEN PERFORM ledger_sync_purchases(NEW.id);
    WHEN 'sales' THEN PERFORM ledger_sync_sales(NEW.id);
    WHEN 'sale_returns' THEN PERFORM ledger_sync_sale_returns(NEW.id);
    WHEN 'payments' THEN PERFORM ledger_sync_payments(NEW.id);
    WHEN 'expenses' THEN PERFORM ledger_sync_expenses(NEW.id);
    WHEN 'worker_ledger' THEN PERFORM ledger_sync_worker_ledger(NEW.id);
    WHEN 'stock_moves' THEN PERFORM ledger_sync_stock_moves(NEW.id);
    WHEN 'assets' THEN PERFORM ledger_sync_assets(NEW.id);
  END CASE;
  RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER purchases_ledger AFTER INSERT OR UPDATE ON purchases DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();
CREATE CONSTRAINT TRIGGER sales_ledger AFTER INSERT OR UPDATE ON sales DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();
CREATE CONSTRAINT TRIGGER sale_returns_ledger AFTER INSERT OR UPDATE ON sale_returns DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();
CREATE CONSTRAINT TRIGGER payments_ledger AFTER INSERT OR UPDATE ON payments DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();
CREATE CONSTRAINT TRIGGER expenses_ledger AFTER INSERT OR UPDATE ON expenses DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();
CREATE CONSTRAINT TRIGGER worker_ledger_ledger AFTER INSERT OR UPDATE ON worker_ledger DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();
CREATE CONSTRAINT TRIGGER stock_moves_ledger AFTER INSERT OR UPDATE ON stock_moves DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();
CREATE CONSTRAINT TRIGGER assets_ledger AFTER INSERT OR UPDATE ON assets DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();

-- manual journals can need approval
ALTER TABLE approval_rules DROP CONSTRAINT approval_rules_kind_check;
ALTER TABLE approval_rules ADD CONSTRAINT approval_rules_kind_check CHECK (kind IN ('purchase','asset_purchase','payment','expense',
  'worker_advance','chemical_application','sale_discount','journal'));

-- ---------------------------------------------------------------- permissions
-- New module `ledger` (view/create/edit/approve/export). Template roles get it: Partner/Manager all,
-- Accountant all, Viewer view (amounts still need see_money). Owners hold every code already.
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['ledger.view','ledger.create','ledger.edit','ledger.approve','ledger.export']) x), version = version + 1
  WHERE NOT is_owner AND name IN ('Partner','Manager','Accountant')
    AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'ledger.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions || ARRAY['ledger.view']) x), version = version + 1
  WHERE NOT is_owner AND name = 'Viewer' AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'ledger.%');
