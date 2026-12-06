-- 0013: sensors (M10, RULES §10). Sensor readings use the same meters/readings tables as manual ones.
-- sensor_models = platform catalogue (admin-managed) with a decoder name and a metric spec per model; devices =
-- an org's sensors, each with a per-device token (keyed hash only) and one meter per metric; ingest_keys = org
-- tokens for LoRaWAN network-server webhooks (ChirpStack/TTN); reading_daily = daily rollups kept forever
-- (raw sensor readings are kept 90 days). Meters gain alert bounds (manual meters too). readings move to
-- monthly partitions (the sensors.partitions job creates them and moves rows out of the DEFAULT partition).
-- No personal data: devices carry radio ids (devEUI) and placement, never a location or a person.

-- wider meter kinds (internal/platform/meterkind is the Go side of this list)
ALTER TABLE meters DROP CONSTRAINT meters_kind_check;
ALTER TABLE meters ADD CONSTRAINT meters_kind_check CHECK (kind IN ('electricity','water_flow','water_level','fuel','rain',
  'soil_moisture','soil_temp','air_temp','humidity','solar','cold_store','machine_hours','other',
  'soil_ec','soil_ph','soil_nutrient','water_pressure','water_ec','water_ph','wind','solar_radiation','leaf_wetness','co2','power',
  'trunk_diameter','pest_count','door','smoke'));
ALTER TABLE meters ADD COLUMN metric_key text CHECK (metric_key ~ '^[a-z][a-z0-9_]{0,30}$');  -- the device metric it records
ALTER TABLE meters ADD COLUMN alert_min numeric;                -- reading_out_of_range alert below / above
ALTER TABLE meters ADD COLUMN alert_max numeric;
ALTER TABLE meters ADD CONSTRAINT meters_alert_range CHECK (alert_min IS NULL OR alert_max IS NULL OR alert_min < alert_max);
CREATE UNIQUE INDEX meters_device_metric ON meters(device_id, metric_key) WHERE deleted_at IS NULL AND device_id IS NOT NULL;

-- ---------------------------------------------------------------- catalogue
-- metrics: [{key, kind (meter kind or "battery"), unit, label, cumulative, bytes, signed, scale, min, max,
--            alert_min, alert_max}] validated by internal/sensors/decode.Validate. decoder: a Go func by name
-- ("fixed" = big-endian fields in metric order; "json" = values only, e.g. vendor cloud pollers).
CREATE TABLE sensor_models (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  code        text NOT NULL UNIQUE CHECK (code ~ '^[a-z][a-z0-9_]{1,40}$'),
  vendor      text NOT NULL CHECK (length(vendor) BETWEEN 1 AND 80),
  model       text NOT NULL CHECK (length(model) BETWEEN 1 AND 120),
  transport   text NOT NULL CHECK (transport IN ('lorawan','http','modbus-gw','vendor-api')),
  decoder     text NOT NULL CHECK (decoder ~ '^[a-z][a-z0-9_]{1,30}$'),
  metrics     jsonb NOT NULL,
  battery_life_months int CHECK (battery_life_months > 0),
  notes       text NOT NULL DEFAULT '',
  active      boolean NOT NULL DEFAULT true,
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER sensor_models_updated BEFORE UPDATE ON sensor_models FOR EACH ROW EXECUTE FUNCTION set_updated_at();

INSERT INTO sensor_models(code, vendor, model, transport, decoder, battery_life_months, metrics) VALUES
('soil_moisture_2d','Generic','Soil moisture + temperature + EC, 2 depths','lorawan','fixed',36,'[
  {"key":"moisture_15","kind":"soil_moisture","unit":"%","label":"Moisture 15 cm","bytes":2,"scale":0.1,"min":0,"max":100,"alert_min":15},
  {"key":"moisture_45","kind":"soil_moisture","unit":"%","label":"Moisture 45 cm","bytes":2,"scale":0.1,"min":0,"max":100},
  {"key":"temp_15","kind":"soil_temp","unit":"°C","label":"Soil temperature","bytes":2,"signed":true,"scale":0.1,"min":-20,"max":80},
  {"key":"ec_15","kind":"soil_ec","unit":"dS/m","label":"Soil EC","bytes":2,"scale":0.01,"min":0,"max":20},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('weather_station','Generic','Weather station (rain, temp, RH, wind, solar, leaf wetness)','lorawan','fixed',24,'[
  {"key":"rain","kind":"rain","unit":"mm","label":"Rain","bytes":2,"scale":0.1,"min":0,"max":500},
  {"key":"air_temp","kind":"air_temp","unit":"°C","label":"Air temperature","bytes":2,"signed":true,"scale":0.1,"min":-40,"max":60},
  {"key":"humidity","kind":"humidity","unit":"%","label":"Humidity","bytes":1,"min":0,"max":100},
  {"key":"wind","kind":"wind","unit":"m/s","label":"Wind","bytes":2,"scale":0.1,"min":0,"max":80},
  {"key":"solar","kind":"solar_radiation","unit":"W/m²","label":"Solar radiation","bytes":2,"min":0,"max":2000},
  {"key":"leaf_wetness","kind":"leaf_wetness","unit":"%","label":"Leaf wetness","bytes":1,"min":0,"max":100},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('water_flow_pulse','Generic','Pulse water-flow meter','lorawan','fixed',60,'[
  {"key":"volume","kind":"water_flow","unit":"l","label":"Water volume","cumulative":true,"bytes":4,"min":0,"max":4000000000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('tank_level_ultrasonic','Generic','Tank level (ultrasonic)','lorawan','fixed',36,'[
  {"key":"level","kind":"water_level","unit":"cm","label":"Tank level","bytes":2,"min":0,"max":2000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('borewell_level','Generic','Borewell water level (pressure)','lorawan','fixed',36,'[
  {"key":"depth","kind":"water_level","unit":"m","label":"Water depth","bytes":2,"scale":0.01,"min":0,"max":300},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('energy_meter_modbus','Generic','Energy meter (Modbus via LoRaWAN bridge)','modbus-gw','fixed',NULL,'[
  {"key":"energy","kind":"electricity","unit":"kWh","label":"Energy","cumulative":true,"bytes":4,"scale":0.01,"min":0,"max":40000000},
  {"key":"power","kind":"power","unit":"kW","label":"Power","bytes":2,"scale":0.01,"min":0,"max":500}]'),
('pump_starter','Generic','Smart pump starter (vendor cloud)','vendor-api','json',NULL,'[
  {"key":"energy","kind":"electricity","unit":"kWh","label":"Pump energy","cumulative":true,"min":0,"max":40000000},
  {"key":"power","kind":"power","unit":"kW","label":"Pump power","min":0,"max":100}]'),
('cold_store_th','Generic','Cold store temperature + RH','lorawan','fixed',36,'[
  {"key":"temp","kind":"cold_store","unit":"°C","label":"Store temperature","bytes":2,"signed":true,"scale":0.1,"min":-30,"max":50,"alert_max":8},
  {"key":"humidity","kind":"humidity","unit":"%","label":"Store humidity","bytes":1,"min":0,"max":100},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('solar_inverter','Generic','Solar inverter (vendor cloud)','vendor-api','json',NULL,'[
  {"key":"generation","kind":"solar","unit":"kWh","label":"Generation","cumulative":true,"min":0,"max":40000000},
  {"key":"power","kind":"power","unit":"kW","label":"Output","min":0,"max":1000}]'),
('soil_npk_ph','Generic','Soil pH / NPK probe (trend only)','lorawan','fixed',24,'[
  {"key":"ph","kind":"soil_ph","unit":"pH","label":"Soil pH","bytes":2,"scale":0.01,"min":0,"max":14},
  {"key":"n","kind":"soil_nutrient","unit":"mg/kg","label":"Nitrogen","bytes":2,"min":0,"max":2000},
  {"key":"p","kind":"soil_nutrient","unit":"mg/kg","label":"Phosphorus","bytes":2,"min":0,"max":2000},
  {"key":"k","kind":"soil_nutrient","unit":"mg/kg","label":"Potassium","bytes":2,"min":0,"max":2000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('leaf_wetness_par','Generic','Leaf wetness + PAR','lorawan','fixed',36,'[
  {"key":"leaf_wetness","kind":"leaf_wetness","unit":"%","label":"Leaf wetness","bytes":1,"min":0,"max":100},
  {"key":"par","kind":"solar_radiation","unit":"µmol/m²/s","label":"PAR","bytes":2,"min":0,"max":3000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('dendrometer','Generic','Dendrometer / fruit-size band','lorawan','fixed',36,'[
  {"key":"diameter","kind":"trunk_diameter","unit":"mm","label":"Diameter","bytes":4,"scale":0.001,"min":0,"max":2000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('trap_counter','Generic','Pheromone / sticky trap counter','lorawan','fixed',12,'[
  {"key":"count","kind":"pest_count","unit":"count","label":"Insects caught","bytes":2,"min":0,"max":10000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('drip_line_quality','Generic','Drip line pressure + inline EC/pH','lorawan','fixed',24,'[
  {"key":"pressure","kind":"water_pressure","unit":"bar","label":"Line pressure","bytes":2,"scale":0.01,"min":0,"max":16,"alert_min":0.5},
  {"key":"ec","kind":"water_ec","unit":"dS/m","label":"Water EC","bytes":2,"scale":0.01,"min":0,"max":20},
  {"key":"ph","kind":"water_ph","unit":"pH","label":"Water pH","bytes":2,"scale":0.01,"min":0,"max":14},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('diesel_tank_level','Generic','Diesel tank level','lorawan','fixed',36,'[
  {"key":"level","kind":"fuel","unit":"l","label":"Diesel in tank","cumulative":false,"bytes":2,"scale":0.1,"min":0,"max":6000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('machine_hour_meter','Generic','Machine hour meter (hours only, no GPS)','lorawan','fixed',60,'[
  {"key":"hours","kind":"machine_hours","unit":"h","label":"Engine hours","cumulative":true,"bytes":4,"scale":0.1,"min":0,"max":200000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('polyhouse_climate','Generic','Polyhouse / nursery temp, RH, CO2','lorawan','fixed',24,'[
  {"key":"air_temp","kind":"air_temp","unit":"°C","label":"Air temperature","bytes":2,"signed":true,"scale":0.1,"min":-10,"max":60,"alert_max":40},
  {"key":"humidity","kind":"humidity","unit":"%","label":"Humidity","bytes":1,"min":0,"max":100},
  {"key":"co2","kind":"co2","unit":"ppm","label":"CO2","bytes":2,"min":0,"max":10000},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('store_door_smoke','Generic','Chemical/fuel store door + smoke','lorawan','fixed',36,'[
  {"key":"door","kind":"door","unit":"open","label":"Door open","bytes":1,"min":0,"max":1},
  {"key":"smoke","kind":"smoke","unit":"alarm","label":"Smoke","bytes":1,"min":0,"max":1,"alert_max":0.5},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]');

-- ---------------------------------------------------------------- devices
CREATE TABLE devices (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  farm_id     uuid NOT NULL REFERENCES farms(id),
  model_id    uuid NOT NULL REFERENCES sensor_models(id),
  ext_id      text NOT NULL CHECK (ext_id ~ '^[0-9a-z_-]{4,64}$'),  -- devEUI (lower-case hex) or vendor id
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  token_hash  bytea NOT NULL,                                       -- keyed HMAC of the device token (shown once)
  target_type text CHECK (target_type IN ('feature','field','plot','asset')),
  target_id   uuid,
  status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  last_seen   timestamptz,
  battery     numeric CHECK (battery BETWEEN 0 AND 100),
  rssi        numeric,
  snr         numeric,
  notes       text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz,
  CHECK ((target_type IS NULL) = (target_id IS NULL))
);
CREATE TRIGGER devices_updated BEFORE UPDATE ON devices FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX devices_token ON devices(token_hash);
CREATE UNIQUE INDEX devices_ext ON devices(org_id, ext_id) WHERE deleted_at IS NULL;
CREATE INDEX devices_name ON devices(org_id, name, id) WHERE deleted_at IS NULL;
CREATE INDEX devices_seen ON devices(org_id, last_seen) WHERE deleted_at IS NULL AND status = 'active';
ALTER TABLE meters ADD CONSTRAINT meters_device_fk FOREIGN KEY (device_id) REFERENCES devices(id);

-- Org tokens for network-server webhooks (one per ChirpStack application / TTN app).
CREATE TABLE ingest_keys (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
  token_hash   bytea NOT NULL UNIQUE,
  last_used_at timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  deleted_at   timestamptz
);
CREATE INDEX ingest_keys_org ON ingest_keys(org_id) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- rollups
-- One row per meter and local day (org time zone), all sources. Kept forever; raw sensor rows go after 90 days.
CREATE TABLE reading_daily (
  org_id   uuid NOT NULL,
  meter_id uuid NOT NULL,
  day      date NOT NULL,
  min      numeric NOT NULL,
  max      numeric NOT NULL,
  avg      numeric NOT NULL,
  sum      numeric NOT NULL,
  count    int NOT NULL,
  first    numeric NOT NULL,
  last     numeric NOT NULL,
  PRIMARY KEY (meter_id, day)
);
CREATE INDEX reading_daily_org ON reading_daily(org_id, day);

ALTER TABLE orgs ADD COLUMN sensors_rolled_on date;            -- last local day the rollup/retention job ran
