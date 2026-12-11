-- M13-B6: electricity bills, solar ROI inputs, market prices (DATA_MODEL "M13", RULES §17 Energy / Market prices).
-- utility_bills: one bill of the power company for an electricity meter and a period. Units metered come from the
-- meter's readings (meter_use, computed on read), so a late reading still updates the mismatch flag. A bill posts
-- Dr Electricity (expense category, the meter's farm) / Cr payables of the provider (no provider = paid in cash at
-- once); payments to the provider allocate to bills (payments.allocations bill_id) and raise utility_bills.paid.
-- Solar ROI has no table: insights reads the solar asset (cost), its subsidies (finance_records kind subsidy),
-- O&M (expenses on the asset), the solar / grid_export meters on the asset and the bills' tariffs.
-- market_prices: modal/min/max mandi prices per crop, market and day. Org rows (manual, CSV import) are private;
-- api rows (data.gov.in Agmarknet job) have no org and are shared by every farm.

-- ---------------------------------------------------------------- meter kind: energy exported to the grid
ALTER TABLE meters DROP CONSTRAINT meters_kind_check;
ALTER TABLE meters ADD CONSTRAINT meters_kind_check CHECK (kind IN ('electricity','water_flow','water_level','fuel','rain',
  'soil_moisture','soil_temp','air_temp','humidity','solar','cold_store','machine_hours','other',
  'soil_ec','soil_ph','soil_nutrient','water_pressure','water_ec','water_ph','wind','solar_radiation','leaf_wetness','co2','power',
  'trunk_diameter','pest_count','door','smoke','actuator',
  'activity','rumination','milk_yield','barn_temp','barn_humidity','cargo_temp','grid_export'));

-- meter_use: what a meter measured over [p_from, p_to] (org-local dates). Cumulative meters: the last value on or
-- before p_to minus the last value before p_from (or the first value in the range); level meters: the sum of the
-- values. Raw readings win over the daily rollups of the same day. NULL when the range has no reading.
CREATE FUNCTION meter_use(p_meter uuid, p_from date, p_to date) RETURNS numeric LANGUAGE sql STABLE AS $$
  WITH m AS (SELECT mt.org_id, mt.cumulative, co.timezone AS z FROM meters mt JOIN orgs o ON o.id = mt.org_id
               JOIN countries co ON co.code = o.country_code WHERE mt.id = p_meter),
  raw AS (SELECT (r.ts AT TIME ZONE m.z)::date AS day, (array_agg(r.value ORDER BY r.ts DESC))[1] AS last,
                 (array_agg(r.value ORDER BY r.ts))[1] AS first, sum(r.value) AS sum
            FROM readings r, m WHERE r.org_id = m.org_id AND r.meter_id = p_meter AND r.deleted_at IS NULL
             AND r.ts < ((p_to + 1)::timestamp AT TIME ZONE m.z) GROUP BY 1),
  pts AS (SELECT * FROM raw
          UNION ALL
          SELECT d.day, d.last, d.first, d.sum FROM reading_daily d, m
           WHERE d.org_id = m.org_id AND d.meter_id = p_meter AND d.day <= p_to AND NOT EXISTS (SELECT 1 FROM raw WHERE raw.day = d.day))
  SELECT CASE WHEN NOT EXISTS (SELECT 1 FROM pts WHERE day BETWEEN p_from AND p_to) THEN NULL
              WHEN (SELECT cumulative FROM m) THEN
                (SELECT last FROM pts WHERE day <= p_to ORDER BY day DESC LIMIT 1)
                - coalesce((SELECT last FROM pts WHERE day < p_from ORDER BY day DESC LIMIT 1),
                           (SELECT first FROM pts WHERE day >= p_from ORDER BY day LIMIT 1))
              ELSE (SELECT sum(sum) FROM pts WHERE day BETWEEN p_from AND p_to) END
$$;

-- ---------------------------------------------------------------- utility bills
CREATE TABLE utility_bills (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  farm_id       uuid NOT NULL REFERENCES farms(id),                     -- the meter's farm
  meter_id      uuid NOT NULL REFERENCES meters(id),
  provider_id   uuid REFERENCES parties(id),
  consumer_no   text NOT NULL DEFAULT '' CHECK (length(consumer_no) <= 40),
  period_from   date NOT NULL,
  period_to     date NOT NULL,
  units_billed  numeric CHECK (units_billed >= 0 AND units_billed <= 1e9),
  fixed         numeric NOT NULL DEFAULT 0 CHECK (fixed >= 0 AND fixed <= 1e12),
  energy        numeric NOT NULL DEFAULT 0 CHECK (energy >= 0 AND energy <= 1e12),
  tax           numeric NOT NULL DEFAULT 0 CHECK (tax >= 0 AND tax <= 1e12),
  export_kwh    numeric CHECK (export_kwh >= 0 AND export_kwh <= 1e9),
  export_credit numeric NOT NULL DEFAULT 0 CHECK (export_credit >= 0 AND export_credit <= 1e12),
  total         numeric NOT NULL CHECK (total >= 0 AND total <= 1e12),   -- payable (after the export credit)
  paid          numeric NOT NULL DEFAULT 0 CHECK (paid >= 0),
  status        text NOT NULL DEFAULT 'unpaid' CHECK (status IN ('unpaid','paid')),
  due_on        date,
  document_id   uuid REFERENCES documents(id),
  notes         text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz,
  CHECK (period_from <= period_to)
);
CREATE TRIGGER utility_bills_updated BEFORE UPDATE ON utility_bills FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX utility_bills_list ON utility_bills(org_id, period_to DESC, id DESC) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX utility_bills_period ON utility_bills(meter_id, period_from) WHERE deleted_at IS NULL;
CREATE INDEX utility_bills_due ON utility_bills(org_id, due_on) WHERE deleted_at IS NULL AND status = 'unpaid';
COMMENT ON COLUMN utility_bills.consumer_no IS 'pii=identifier (electricity consumer / account no.) basis=contract retention=org lifetime + grace';
COMMENT ON COLUMN utility_bills.notes IS 'pii=free text basis=contract retention=org lifetime + grace';

-- bills: Dr Electricity (farm) / Cr payables of the provider, or cash when there is no provider.
CREATE FUNCTION ledger_sync_utility_bills(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE b utility_bills; v_lines jsonb := '[]'; v_cat uuid;
BEGIN
  SELECT * INTO b FROM utility_bills WHERE id = p_id;
  IF b.id IS NULL THEN RETURN 0; END IF;
  IF b.deleted_at IS NULL AND b.total > 0 THEN
    SELECT id INTO v_cat FROM lookup_values WHERE list_key = 'expense_category' AND code = 'electricity';
    v_lines := jsonb_build_array(ledger_line(CASE WHEN v_cat IS NULL THEN 'other_expense' ELSE 'exp:' || v_cat END, b.total, 0,
        b.provider_id, NULL, 'farm', b.farm_id),
      CASE WHEN b.provider_id IS NULL THEN ledger_line('cash', 0, b.total) ELSE ledger_line('ap', 0, b.total, b.provider_id) END);
  END IF;
  RETURN ledger_post(b.org_id, 'utility_bills', b.id, 'posted', b.period_to, 'Electricity bill', v_lines);
END $$;

CREATE OR REPLACE FUNCTION ledger_trg() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  CASE TG_TABLE_NAME
    WHEN 'purchases' THEN PERFORM ledger_sync_purchases(NEW.id);
    WHEN 'sales' THEN PERFORM ledger_sync_sales(NEW.id);
    WHEN 'sale_returns' THEN PERFORM ledger_sync_sale_returns(NEW.id);
    WHEN 'payments' THEN PERFORM ledger_sync_payments(NEW.id);
    WHEN 'expenses' THEN PERFORM ledger_sync_expenses(NEW.id);
    WHEN 'worker_ledger' THEN PERFORM ledger_sync_worker_ledger(NEW.id);
    WHEN 'stock_moves' THEN PERFORM ledger_sync_stock_moves(NEW.id);
    WHEN 'assets' THEN PERFORM ledger_sync_assets(NEW.id);
    WHEN 'trips' THEN PERFORM ledger_sync_trips(NEW.id);
    WHEN 'utility_bills' THEN PERFORM ledger_sync_utility_bills(NEW.id);
  END CASE;
  RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER utility_bills_ledger AFTER INSERT OR UPDATE ON utility_bills DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();

CREATE OR REPLACE FUNCTION ledger_sync_all(p_org uuid) RETURNS int LANGUAGE plpgsql AS $$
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
  FOR r IN SELECT id FROM trips WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_trips(r); END LOOP;
  FOR r IN SELECT id FROM utility_bills WHERE org_id = p_org ORDER BY id LOOP n := n + ledger_sync_utility_bills(r); END LOOP;
  n := n + ledger_depreciate(p_org, org_today(p_org));
  RETURN n;
END $$;

COMMENT ON COLUMN payments.allocations IS '[{"purchase_id"|"sale_id"|"bill_id": uuid, "amount": n} | {"loan_id": uuid, "amount": n, "principal": n, "interest": n, "prepay": bool, "reschedule": "tenure"|"emi"}]; loan in = disbursement, out = repayment (split written by the loan replay); bill_id = utility_bills (out only)';

-- ---------------------------------------------------------------- market prices
CREATE TABLE market_prices (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid REFERENCES orgs(id),                               -- NULL = shared (api)
  crop_id     uuid NOT NULL REFERENCES catalog_items(id),
  variety     text NOT NULL DEFAULT '' CHECK (length(variety) <= 80),
  grade       text NOT NULL DEFAULT '' CHECK (length(grade) <= 40),
  market      text NOT NULL CHECK (length(market) BETWEEN 1 AND 120),
  state       text NOT NULL DEFAULT '' CHECK (length(state) <= 80),
  date        date NOT NULL,
  min         numeric CHECK (min >= 0 AND min <= 1e9),
  max         numeric CHECK (max >= 0 AND max <= 1e9),
  modal       numeric NOT NULL CHECK (modal >= 0 AND modal <= 1e9),
  unit        text NOT NULL REFERENCES units(code),
  source      text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','import','api')),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz,
  CHECK (min IS NULL OR min <= modal), CHECK (max IS NULL OR max >= modal),
  CHECK ((org_id IS NULL) = (source = 'api'))
);
CREATE TRIGGER market_prices_updated BEFORE UPDATE ON market_prices FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX market_prices_key ON market_prices(coalesce(org_id, '00000000-0000-0000-0000-000000000000'::uuid),
  crop_id, lower(market), variety, grade, date) WHERE deleted_at IS NULL;
CREATE INDEX market_prices_crop ON market_prices(crop_id, date DESC) WHERE deleted_at IS NULL;
CREATE INDEX market_prices_org ON market_prices(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;

-- weather-damage estimates may now come from the market modal price
ALTER TABLE incident_impacts DROP CONSTRAINT incident_impacts_est_source_check;
ALTER TABLE incident_impacts ADD CONSTRAINT incident_impacts_est_source_check CHECK (est_source IN ('typed','sales','market'));

-- ---------------------------------------------------------------- permissions
-- New module `market`: Partner/Manager/Accountant all, Supervisor view+create+edit, Storekeeper and Viewer view.
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['market.view','market.create','market.edit','market.delete','market.export']) x), version = version + 1
  WHERE NOT is_owner AND name IN ('Partner','Manager','Accountant') AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'market.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['market.view','market.create','market.edit']) x), version = version + 1
  WHERE NOT is_owner AND name = 'Supervisor' AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'market.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions || ARRAY['market.view']) x), version = version + 1
  WHERE NOT is_owner AND name IN ('Storekeeper','Viewer') AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'market.%');
