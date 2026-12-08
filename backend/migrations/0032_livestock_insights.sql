-- 0032: livestock insights, alerts and sensors (M12-B5, RULES §16 + §10 row M12). Collars (activity and
-- rumination, no GPS), milk meters and barn climate are ordinary sensor models; their meters carry livestock kinds
-- (permission module livestock, internal/platform/meterkind) and a device or meter may now be placed on an animal or
-- an animal group. Alert thresholds stay in orgs.alert_thresholds (new keys default in Go). No personal data:
-- devices carry radio ids and placement only.

ALTER TABLE meters DROP CONSTRAINT meters_kind_check;
ALTER TABLE meters ADD CONSTRAINT meters_kind_check CHECK (kind IN ('electricity','water_flow','water_level','fuel','rain',
  'soil_moisture','soil_temp','air_temp','humidity','solar','cold_store','machine_hours','other',
  'soil_ec','soil_ph','soil_nutrient','water_pressure','water_ec','water_ph','wind','solar_radiation','leaf_wetness','co2','power',
  'trunk_diameter','pest_count','door','smoke','actuator',
  'activity','rumination','milk_yield','barn_temp','barn_humidity'));

ALTER TABLE devices DROP CONSTRAINT devices_target_type_check;
ALTER TABLE devices ADD CONSTRAINT devices_target_type_check
  CHECK (target_type IN ('feature','field','plot','asset','animal','animal_group'));
ALTER TABLE meters DROP CONSTRAINT meters_target_type_check;
ALTER TABLE meters ADD CONSTRAINT meters_target_type_check
  CHECK (target_type IN ('feature','field','plot','asset','animal','animal_group'));

-- readings of one meter over a window (collar baseline vs. the last hours)
CREATE INDEX IF NOT EXISTS meters_livestock ON meters(org_id, kind) WHERE deleted_at IS NULL
  AND kind IN ('activity','rumination','milk_yield','barn_temp','barn_humidity');

INSERT INTO sensor_models(code, vendor, model, transport, decoder, battery_life_months, metrics) VALUES
('livestock_collar','Generic','Cow activity + rumination collar (no GPS)','lorawan','fixed',60,'[
  {"key":"activity","kind":"activity","unit":"index","label":"Activity","bytes":2,"min":0,"max":1000},
  {"key":"rumination","kind":"rumination","unit":"min/h","label":"Rumination","bytes":1,"min":0,"max":60},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]'),
('milk_meter','Generic','In-line milk meter (per milking)','modbus-gw','fixed',NULL,'[
  {"key":"milk","kind":"milk_yield","unit":"l","label":"Milk this milking","bytes":2,"scale":0.01,"min":0,"max":80}]'),
('barn_climate','Generic','Barn / coop temperature + RH','lorawan','fixed',36,'[
  {"key":"temp","kind":"barn_temp","unit":"°C","label":"Barn temperature","bytes":2,"signed":true,"scale":0.1,"min":-10,"max":60},
  {"key":"humidity","kind":"barn_humidity","unit":"%","label":"Barn humidity","bytes":1,"min":0,"max":100},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]');
