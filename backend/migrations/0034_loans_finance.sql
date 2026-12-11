-- M13-B2: loans and finance records (DATA_MODEL "M13", RULES §17 Loans).
-- A loan's schedule (loan_installments) is derived: internal/money/loans.go regenerates it from the loan's
-- terms and replays every posted payment allocated to the loan, oldest first, whenever the loan or one of
-- those payments changes. Disbursement = payment in from the lender allocated to the loan (Dr cash / Cr the
-- loan's own liability account loan:<id>); repayment = payment out allocated to the loan, split by the replay
-- into principal (Dr loan:<id>) and interest (Dr interest). The split is written back into the allocation, so
-- the ledger trigger posts it.

-- lenders, insurers and government agencies are parties
ALTER TABLE parties DROP CONSTRAINT parties_kind_check;
ALTER TABLE parties ADD CONSTRAINT parties_kind_check CHECK (kind IN ('supplier','buyer','service','labour_contractor','lab',
  'vet','transporter','lender','insurer','government'));

CREATE TABLE loans (
  id                uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id            uuid NOT NULL REFERENCES orgs(id),
  lender_id         uuid NOT NULL REFERENCES parties(id),
  kind              text NOT NULL DEFAULT 'term' CHECK (kind IN ('term','crop','kcc','gold','equipment','informal')),
  principal         numeric NOT NULL CHECK (principal > 0 AND principal <= 1e12),
  rate_pct          numeric NOT NULL CHECK (rate_pct >= 0 AND rate_pct <= 100),
  method            text NOT NULL CHECK (method IN ('flat','reducing','emi','bullet')),
  tenure_months     int NOT NULL CHECK (tenure_months BETWEEN 1 AND 480),
  moratorium_months int NOT NULL DEFAULT 0 CHECK (moratorium_months >= 0),
  start_on          date NOT NULL,
  purpose           text NOT NULL DEFAULT '' CHECK (length(purpose) <= 200),
  asset_id          uuid REFERENCES assets(id),
  document_id       uuid REFERENCES documents(id),
  status            text NOT NULL DEFAULT 'active' CHECK (status IN ('active','closed','written_off')),
  disbursed         numeric NOT NULL DEFAULT 0,          -- cache: posted payments in allocated to the loan
  outstanding       numeric NOT NULL DEFAULT 0,          -- cache: unpaid principal of the schedule
  notes             text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version           int NOT NULL DEFAULT 1,
  created_at        timestamptz NOT NULL DEFAULT now(),
  created_by        uuid,
  updated_at        timestamptz NOT NULL DEFAULT now(),
  updated_by        uuid,
  deleted_at        timestamptz,
  CHECK (moratorium_months < tenure_months)
);
CREATE TRIGGER loans_updated BEFORE UPDATE ON loans FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX loans_list ON loans(org_id, start_on DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX loans_lender ON loans(org_id, lender_id) WHERE deleted_at IS NULL;
COMMENT ON COLUMN loans.principal IS 'pii=financial (when the farm is one person) basis=contract retention=org lifetime + grace';
COMMENT ON COLUMN loans.notes IS 'pii=free text basis=contract retention=org lifetime + grace';

CREATE TABLE loan_installments (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  loan_id        uuid NOT NULL REFERENCES loans(id) ON DELETE CASCADE,
  no             int NOT NULL,
  due_on         date NOT NULL,
  principal      numeric NOT NULL CHECK (principal >= 0),
  interest       numeric NOT NULL CHECK (interest >= 0),
  paid_principal numeric NOT NULL DEFAULT 0 CHECK (paid_principal >= 0),
  paid_interest  numeric NOT NULL DEFAULT 0 CHECK (paid_interest >= 0),
  paid_on        date,
  prepayment     boolean NOT NULL DEFAULT false,               -- a prepayment line (paid when made)
  status         text NOT NULL DEFAULT 'due' CHECK (status IN ('due','part','paid')),  -- overdue is computed on read
  UNIQUE (loan_id, no)
);
CREATE INDEX loan_installments_due ON loan_installments(org_id, due_on) WHERE status <> 'paid';

CREATE TABLE finance_records (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  kind         text NOT NULL CHECK (kind IN ('insurance','subsidy','scheme','tax','other')),
  title        text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  provider_id  uuid REFERENCES parties(id),
  ref_no       text NOT NULL DEFAULT '' CHECK (length(ref_no) <= 80),
  amount       numeric CHECK (amount >= 0 AND amount <= 1e12),     -- sum insured / subsidy / tax due
  premium      numeric CHECK (premium >= 0 AND premium <= 1e12),   -- insurance premium / own share
  start_on     date,
  end_on       date,
  due_on       date,
  status       text NOT NULL DEFAULT 'active' CHECK (status IN ('applied','active','claimed','received','rejected','expired','closed')),
  incident_id  uuid REFERENCES incidents(id),                       -- insurance claim for this incident
  asset_id     uuid REFERENCES assets(id),
  document_id  uuid REFERENCES documents(id),
  notes        text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  search       tsvector GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || ref_no || ' ' || notes)) STORED,
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  device_time  timestamptz,
  deleted_at   timestamptz,
  CHECK (end_on IS NULL OR start_on IS NULL OR start_on <= end_on)
);
CREATE TRIGGER finance_records_updated BEFORE UPDATE ON finance_records FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX finance_records_list ON finance_records(org_id, updated_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX finance_records_due ON finance_records(org_id, due_on) WHERE deleted_at IS NULL AND due_on IS NOT NULL;
CREATE INDEX finance_records_search ON finance_records USING gin(search);
COMMENT ON COLUMN finance_records.ref_no IS 'pii=identifier (policy / application no.) basis=contract retention=org lifetime + grace';
COMMENT ON COLUMN finance_records.notes IS 'pii=free text basis=contract retention=org lifetime + grace';

COMMENT ON COLUMN payments.allocations IS '[{"purchase_id"|"sale_id": uuid, "amount": n} | {"loan_id": uuid, "amount": n, "principal": n, "interest": n, "prepay": bool, "reschedule": "tenure"|"emi"}]; loan in = disbursement, out = repayment (split written by the loan replay)';

-- ---------------------------------------------------------------- ledger: one liability account per loan
CREATE OR REPLACE FUNCTION ledger_acct(p_org uuid, p_key text) RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE r uuid; v_name text; v_code int; v_parent uuid; v_party uuid;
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
  IF p_key LIKE 'loan:%' THEN
    SELECT left('Loan: ' || pa.name || ' (' || l.kind || ', ' || to_char(l.start_on, 'YYYY-MM-DD') || ')', 120), l.lender_id
      INTO v_name, v_party FROM loans l JOIN parties pa ON pa.id = l.lender_id
      WHERE l.id::text = substr(p_key, 6) AND l.org_id = p_org;
    IF v_name IS NULL THEN RAISE EXCEPTION 'unknown loan %', p_key; END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('ledger_acct:' || p_org::text, 0));
    SELECT id INTO r FROM accounts WHERE org_id = p_org AND system_key = p_key;
    IF r IS NOT NULL THEN RETURN r; END IF;
    SELECT id INTO v_parent FROM accounts WHERE org_id = p_org AND system_key = 'loans';
    SELECT coalesce(max(code::int), 2300) + 1 INTO v_code FROM accounts
      WHERE org_id = p_org AND code ~ '^23[0-9]{2}$';
    INSERT INTO accounts(org_id, code, name, type, system_key, parent_id, party_id)
      VALUES (p_org, v_code::text, v_name, 'liability', p_key, v_parent, v_party) RETURNING id INTO r;
    RETURN r;
  END IF;
  RAISE EXCEPTION 'unknown ledger account %', p_key;
END $$;

-- payments: as in 0033, plus loan allocations: in → Cr loan:<id> (disbursement); out → Dr loan:<id> by the
-- principal part and Dr interest by the interest part. Loan allocations are kept out of the unallocated rest.
CREATE OR REPLACE FUNCTION ledger_sync_payments(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE y payments; v_kind text; v_pa numeric; v_sa numeric; v_la numeric; v_rest numeric; v_rk text; v_lines jsonb := '[]';
  v_loan jsonb := '[]';
BEGIN
  SELECT * INTO y FROM payments WHERE id = p_id;
  IF y.id IS NULL THEN RETURN 0; END IF;
  IF y.deleted_at IS NULL AND y.status = 'posted' THEN
    SELECT kind INTO v_kind FROM parties WHERE id = y.party_id;
    SELECT coalesce(sum((a->>'amount')::numeric) FILTER (WHERE a ? 'purchase_id' AND a->>'purchase_id' IS NOT NULL), 0),
           coalesce(sum((a->>'amount')::numeric) FILTER (WHERE a ? 'sale_id' AND a->>'sale_id' IS NOT NULL), 0),
           coalesce(sum((a->>'amount')::numeric) FILTER (WHERE a ? 'loan_id' AND a->>'loan_id' IS NOT NULL), 0)
      INTO v_pa, v_sa, v_la FROM jsonb_array_elements(y.allocations) a;
    IF y.direction = 'in' THEN
      SELECT coalesce(jsonb_agg(ledger_line('loan:' || (a->>'loan_id'), 0, (a->>'amount')::numeric, y.party_id)), '[]')
        INTO v_loan FROM jsonb_array_elements(y.allocations) a WHERE a->>'loan_id' IS NOT NULL;
    ELSE
      SELECT coalesce(jsonb_agg(x), '[]') INTO v_loan FROM jsonb_array_elements(y.allocations) a,
        LATERAL (VALUES (ledger_line('loan:' || (a->>'loan_id'), coalesce((a->>'principal')::numeric, (a->>'amount')::numeric), 0, y.party_id)),
                        (ledger_line('interest', coalesce((a->>'interest')::numeric, 0), 0, y.party_id))) v(x)
        WHERE a->>'loan_id' IS NOT NULL;
    END IF;
    v_rk := CASE WHEN v_kind = 'buyer' OR y.sale_return_id IS NOT NULL THEN 'ar' ELSE 'ap' END;
    IF y.direction = 'in' THEN
      v_rest := y.amount + v_pa - v_sa - v_la;
      v_lines := jsonb_build_array(ledger_line(ledger_cash_key(y.method), y.amount, 0),
        ledger_line('ap', v_pa, 0, y.party_id), ledger_line('ar', 0, v_sa, y.party_id), ledger_line(v_rk, 0, v_rest, y.party_id)) || v_loan;
    ELSE
      v_rest := y.amount - v_pa + v_sa - v_la;
      v_lines := jsonb_build_array(ledger_line(ledger_cash_key(y.method), 0, y.amount),
        ledger_line('ap', v_pa, 0, y.party_id), ledger_line('ar', 0, v_sa, y.party_id), ledger_line(v_rk, v_rest, 0, y.party_id)) || v_loan;
    END IF;
  END IF;
  RETURN ledger_post(y.org_id, 'payments', y.id, 'posted', y.date,
    CASE WHEN v_la > 0 AND y.direction = 'in' THEN 'Loan received' WHEN v_la > 0 THEN 'Loan repayment'
         WHEN y.direction = 'in' THEN 'Payment received' ELSE 'Payment made' END, v_lines);
END $$;

-- ---------------------------------------------------------------- permissions
-- New module `loans`; template roles get it like `ledger`: Partner/Manager/Accountant all, Viewer view.
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['loans.view','loans.create','loans.edit','loans.delete','loans.export']) x), version = version + 1
  WHERE NOT is_owner AND name IN ('Partner','Manager','Accountant')
    AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'loans.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions || ARRAY['loans.view']) x), version = version + 1
  WHERE NOT is_owner AND name = 'Viewer' AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'loans.%');
