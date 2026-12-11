-- M13-B4: trips & cold chain (DATA_MODEL "M13", RULES §17 Trips / Cold chain).
-- A trip moves goods (sale lines, lots, purchases, animals, stock moves) in the farm's own vehicle (an asset) or a
-- hired transporter (a party), with a driver (a person), from/to a place, with odometer, fuel and freight. Freight
-- paid by the farm posts to the ledger when the trip is delivered (Dr freight / Cr transporter or cash).
-- Cold chain: a trip carries a temperature range (the catalogue default of its lots' crops, overridable); its
-- readings come from a logger device placed on the trip or typed by hand (meters with target_type 'trip',
-- kind cargo_temp). Out of range for ≥ N minutes (orgs.alert_thresholds.cold_excursion_minutes, default 30) is an
-- excursion: a trip_excursions row, an alert, and every lot on the trip flagged cold_excursion (trace/recall).
-- The sale's transporter/vehicle move onto trips (one delivered trip per old sale that had them); the sale columns
-- stay, read-only. Delivery proof: who received it (name), a photo document, condition.

-- ---------------------------------------------------------------- trips
CREATE TABLE trips (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  code           text NOT NULL,
  farm_id        uuid NOT NULL REFERENCES farms(id),                 -- whose trip (meters/devices need a farm)
  vehicle_id     uuid REFERENCES assets(id),                         -- own vehicle
  transporter_id uuid REFERENCES parties(id),                        -- hired transporter
  vehicle_no     text NOT NULL DEFAULT '' CHECK (length(vehicle_no) <= 20),
  driver_id      uuid REFERENCES people(id),
  from_type      text CHECK (from_type IN ('farm','feature','party')),
  from_id        uuid,
  from_text      text NOT NULL DEFAULT '' CHECK (length(from_text) <= 200),
  to_type        text CHECK (to_type IN ('farm','feature','party')),
  to_id          uuid,
  to_text        text NOT NULL DEFAULT '' CHECK (length(to_text) <= 200),
  planned_at     timestamptz NOT NULL,
  departed_at    timestamptz,
  arrived_at     timestamptz,
  odo_start      numeric CHECK (odo_start >= 0),
  odo_end        numeric CHECK (odo_end >= 0),
  fuel_l         numeric CHECK (fuel_l >= 0 AND fuel_l <= 100000),
  freight        numeric CHECK (freight >= 0 AND freight <= 1e12),
  freight_by     text CHECK (freight_by IN ('farm','buyer')),
  status         text NOT NULL DEFAULT 'planned' CHECK (status IN ('planned','en_route','delivered','cancelled')),
  temp_min       numeric CHECK (temp_min BETWEEN -60 AND 60),
  temp_max       numeric CHECK (temp_max BETWEEN -60 AND 60),
  temp_source    text CHECK (temp_source IN ('catalogue','trip')),
  received_by    text NOT NULL DEFAULT '' CHECK (length(received_by) <= 120),
  proof_document_id uuid REFERENCES documents(id),
  condition      text CHECK (condition IN ('good','damaged','partial','rejected')),
  cold_excursion boolean NOT NULL DEFAULT false,
  legacy_sale_id uuid REFERENCES sales(id),                          -- back-filled from a sale's transport (B4)
  notes          text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  device_time    timestamptz,
  deleted_at     timestamptz,
  search         tsvector GENERATED ALWAYS AS (to_tsvector('simple', code || ' ' || vehicle_no || ' ' || from_text || ' ' || to_text)) STORED,
  UNIQUE (org_id, code),
  CHECK (vehicle_id IS NULL OR transporter_id IS NULL),
  CHECK ((from_type IS NULL) = (from_id IS NULL)),
  CHECK ((to_type IS NULL) = (to_id IS NULL)),
  CHECK (temp_min IS NULL OR temp_max IS NULL OR temp_min <= temp_max),
  CHECK (odo_start IS NULL OR odo_end IS NULL OR odo_end >= odo_start),
  CHECK (arrived_at IS NULL OR departed_at IS NULL OR arrived_at >= departed_at)
);
CREATE TRIGGER trips_updated BEFORE UPDATE ON trips FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX trips_planned ON trips(org_id, planned_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX trips_code ON trips(org_id, code, id) WHERE deleted_at IS NULL;
CREATE INDEX trips_search ON trips USING gin(search);
CREATE UNIQUE INDEX trips_legacy_sale ON trips(legacy_sale_id) WHERE legacy_sale_id IS NOT NULL;
COMMENT ON COLUMN trips.vehicle_no IS 'pii=identifier(vehicle registration; may identify a sole-trader driver) basis=contract retention=org+grace';
COMMENT ON COLUMN trips.driver_id IS 'pii=person_ref(T1, the driver) basis=contract retention=org+grace';
COMMENT ON COLUMN trips.received_by IS 'pii=name(T1, who signed for the goods) basis=contract retention=org+grace';
COMMENT ON COLUMN trips.notes IS 'pii=free text basis=contract retention=org+grace';
COMMENT ON COLUMN trips.from_text IS 'pii=free text(address) basis=contract retention=org+grace';
COMMENT ON COLUMN trips.to_text IS 'pii=free text(address) basis=contract retention=org+grace';

CREATE TABLE trip_loads (
  id        uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id    uuid NOT NULL REFERENCES orgs(id),
  trip_id   uuid NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
  ref_type  text NOT NULL CHECK (ref_type IN ('sale_line','lot','purchase','animal','stock_move')),
  ref_id    uuid NOT NULL,
  lot_id    uuid REFERENCES lots(id),                                -- resolved for sale_line / lot (cold chain, trace)
  qty       numeric CHECK (qty > 0),
  unit      text NOT NULL DEFAULT '' CHECK (length(unit) <= 20),
  note      text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
  sort      int NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  created_by uuid,
  UNIQUE (trip_id, ref_type, ref_id)
);
CREATE INDEX trip_loads_trip ON trip_loads(trip_id, sort);
CREATE INDEX trip_loads_lot ON trip_loads(org_id, lot_id) WHERE lot_id IS NOT NULL;
CREATE INDEX trip_loads_ref ON trip_loads(org_id, ref_type, ref_id);

CREATE TABLE trip_excursions (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id     uuid NOT NULL REFERENCES orgs(id),
  trip_id    uuid NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
  started_at timestamptz NOT NULL,
  ended_at   timestamptz NOT NULL,
  minutes    int NOT NULL,
  peak       numeric NOT NULL,                                       -- the reading furthest outside the range
  temp_min   numeric,
  temp_max   numeric,
  ongoing    boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (trip_id, started_at)
);

-- lots that travelled out of range keep the flag (cleared only by hand, never by later readings)
ALTER TABLE lots ADD COLUMN cold_excursion boolean NOT NULL DEFAULT false;

-- ---------------------------------------------------------------- cold chain readings (meters/devices on a trip)
ALTER TABLE meters DROP CONSTRAINT meters_kind_check;
ALTER TABLE meters ADD CONSTRAINT meters_kind_check CHECK (kind IN ('electricity','water_flow','water_level','fuel','rain',
  'soil_moisture','soil_temp','air_temp','humidity','solar','cold_store','machine_hours','other',
  'soil_ec','soil_ph','soil_nutrient','water_pressure','water_ec','water_ph','wind','solar_radiation','leaf_wetness','co2','power',
  'trunk_diameter','pest_count','door','smoke','actuator',
  'activity','rumination','milk_yield','barn_temp','barn_humidity','cargo_temp'));
ALTER TABLE devices DROP CONSTRAINT devices_target_type_check;
ALTER TABLE devices ADD CONSTRAINT devices_target_type_check
  CHECK (target_type IN ('feature','field','plot','asset','animal','animal_group','trip'));
ALTER TABLE meters DROP CONSTRAINT meters_target_type_check;
ALTER TABLE meters ADD CONSTRAINT meters_target_type_check
  CHECK (target_type IN ('feature','field','plot','asset','animal','animal_group','trip'));

INSERT INTO sensor_models(code, vendor, model, transport, decoder, battery_life_months, metrics) VALUES
('cold_chain_logger','Generic','Reefer / cold-box temperature logger','lorawan','fixed',24,'[
  {"key":"temp","kind":"cargo_temp","unit":"°C","label":"Cargo temperature","bytes":2,"signed":true,"scale":0.1,"min":-40,"max":60},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]');

-- catalogue defaults: storage/transport range per crop (attrs store_temp_min/max, °C)
UPDATE catalog_items SET attrs = attrs || jsonb_build_object('store_temp_min', x.lo, 'store_temp_max', x.hi)
FROM (VALUES ('Tomato', 10, 13), ('Grapes', 0, 2), ('Mango', 10, 13), ('Pomegranate', 5, 7), ('Banana', 13, 15),
             ('Onion', 0, 30)) AS x(name, lo, hi)
WHERE catalog_items.kind = 'crop' AND catalog_items.name = x.name AND catalog_items.origin_org_id IS NULL;

-- ---------------------------------------------------------------- ledger: freight on a delivered trip
CREATE FUNCTION ledger_sync_trips(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE t trips; v_lines jsonb := '[]'; v_date date;
BEGIN
  SELECT * INTO t FROM trips WHERE id = p_id;
  IF t.id IS NULL THEN RETURN 0; END IF;
  SELECT (coalesce(t.arrived_at, t.planned_at) AT TIME ZONE co.timezone)::date INTO v_date
    FROM orgs o JOIN countries co ON co.code = o.country_code WHERE o.id = t.org_id;
  IF t.deleted_at IS NULL AND t.status = 'delivered' AND coalesce(t.freight_by, 'farm') = 'farm' AND coalesce(t.freight, 0) > 0 THEN
    v_lines := jsonb_build_array(ledger_line('freight', t.freight, 0, NULL, NULL, 'farm', t.farm_id),
      CASE WHEN t.transporter_id IS NULL THEN ledger_line('cash', 0, t.freight) ELSE ledger_line('ap', 0, t.freight, t.transporter_id) END);
  END IF;
  RETURN ledger_post(t.org_id, 'trips', t.id, 'freight', v_date, 'Freight: trip ' || t.code, v_lines);
END $$;

CREATE OR REPLACE FUNCTION ledger_trg() RETURNS trigger LANGUAGE plpgsql AS $$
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
    WHEN 'trips' THEN PERFORM ledger_sync_trips(NEW.id);
  END CASE;
  RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER trips_ledger AFTER INSERT OR UPDATE ON trips DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ledger_trg();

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
  n := n + ledger_depreciate(p_org, org_today(p_org));
  RETURN n;
END $$;

-- ---------------------------------------------------------------- back-fill: a sale's transport becomes a trip
-- One delivered trip per live sale that named a transporter or a vehicle; its lines are the loads. The sale keeps
-- its freight (already posted on the sale), so the back-filled trip carries none.
DO $$
DECLARE s record; v_trip uuid; v_farm uuid;
BEGIN
  FOR s IN SELECT * FROM sales WHERE deleted_at IS NULL AND (transporter_id IS NOT NULL OR vehicle_no <> '') ORDER BY date, id LOOP
    SELECT l.farm_id INTO v_farm FROM sale_lines sl JOIN lots l ON l.id = sl.lot_id WHERE sl.sale_id = s.id ORDER BY sl.id LIMIT 1;
    CONTINUE WHEN v_farm IS NULL;
    INSERT INTO trips(org_id, code, farm_id, transporter_id, vehicle_no, to_type, to_id, planned_at, departed_at, arrived_at,
                      status, legacy_sale_id, created_at, created_by, updated_by)
    VALUES (s.org_id, doc_next_no(s.org_id, 'TRP', s.date), v_farm, s.transporter_id, s.vehicle_no,
            CASE WHEN s.party_id IS NOT NULL THEN 'party' END, s.party_id, s.date::timestamptz, s.date::timestamptz, s.date::timestamptz,
            CASE WHEN s.status IN ('cancelled','rejected') THEN 'cancelled' ELSE 'delivered' END, s.id, s.created_at, s.created_by, s.created_by)
    RETURNING id INTO v_trip;
    INSERT INTO trip_loads(org_id, trip_id, ref_type, ref_id, lot_id, qty, unit, sort)
    SELECT s.org_id, v_trip, 'sale_line', sl.id, sl.lot_id, sl.qty, l.unit, row_number() OVER (ORDER BY sl.id)
      FROM sale_lines sl JOIN lots l ON l.id = sl.lot_id WHERE sl.sale_id = s.id;
  END LOOP;
END $$;

-- ---------------------------------------------------------------- permissions
-- New module `trips`: Partner/Manager all, Supervisor + Storekeeper view/create/edit, Accountant view/export, Viewer view.
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['trips.view','trips.create','trips.edit','trips.delete','trips.export']) x), version = version + 1
  WHERE NOT is_owner AND name IN ('Partner','Manager') AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'trips.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['trips.view','trips.create','trips.edit']) x), version = version + 1
  WHERE NOT is_owner AND name IN ('Supervisor','Storekeeper') AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'trips.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions || ARRAY['trips.view','trips.export']) x), version = version + 1
  WHERE NOT is_owner AND name = 'Accountant' AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'trips.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions || ARRAY['trips.view']) x), version = version + 1
  WHERE NOT is_owner AND name = 'Viewer' AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'trips.%');
