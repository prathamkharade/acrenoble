-- 0014: automation (M10b, RULES §10 "remote pump"). Valve/pump controllers are devices whose sensor model also
-- lists commands; a person requests a command and confirms it in a second step, interlocks (a meter below/above a
-- value) block it or, for running actuators, queue a stop on their own; commands go out as LoRaWAN downlinks
-- through the org's ChirpStack/TTN (ingest key with downlink settings) or are pulled by HTTP devices.
-- device_commands is the audit trail: rows are never deleted or edited except to move their status forward.
-- No personal data beyond the acting user's id (requested_by/confirmed_by, like created_by elsewhere).

ALTER TABLE meters DROP CONSTRAINT meters_kind_check;
ALTER TABLE meters ADD CONSTRAINT meters_kind_check CHECK (kind IN ('electricity','water_flow','water_level','fuel','rain',
  'soil_moisture','soil_temp','air_temp','humidity','solar','cold_store','machine_hours','other',
  'soil_ec','soil_ph','soil_nutrient','water_pressure','water_ec','water_ph','wind','solar_radiation','leaf_wetness','co2','power',
  'trunk_diameter','pest_count','door','smoke','actuator'));

-- commands: [{key, label, fport (1..223), payload_hex, duration (true: 2 bytes of minutes are appended; the
-- device switches itself off after them), safe (true: a stop/close command: never blocked, used by stop
-- interlocks), state (the value the state metric reports once done), state_key}] (decode.ValidateCommands).
ALTER TABLE sensor_models ADD COLUMN commands jsonb NOT NULL DEFAULT '[]';

INSERT INTO sensor_models(code, vendor, model, transport, decoder, battery_life_months, metrics, commands) VALUES
('valve_controller','Generic','Irrigation valve controller (latching solenoid)','lorawan','fixed',24,'[
  {"key":"state","kind":"actuator","unit":"open","label":"Valve open","bytes":1,"min":0,"max":1},
  {"key":"battery","kind":"battery","unit":"%","bytes":1,"min":0,"max":100}]','[
  {"key":"open","label":"Open valve","fport":10,"payload_hex":"01","duration":true,"state":1,"state_key":"state"},
  {"key":"close","label":"Close valve","fport":10,"payload_hex":"00","safe":true,"state":0,"state_key":"state"}]'),
('pump_controller','Generic','Pump controller (starter relay + power, mains)','lorawan','fixed',NULL,'[
  {"key":"state","kind":"actuator","unit":"on","label":"Pump running","bytes":1,"min":0,"max":1},
  {"key":"power","kind":"power","unit":"kW","label":"Pump power","bytes":2,"scale":0.01,"min":0,"max":100}]','[
  {"key":"start","label":"Start pump","fport":10,"payload_hex":"01","duration":true,"state":1,"state_key":"state"},
  {"key":"stop","label":"Stop pump","fport":10,"payload_hex":"00","safe":true,"state":0,"state_key":"state"}]');

-- Downlinks: an ingest key may also carry the network server's API (ChirpStack v4 REST or TTN v3) so commands
-- can be queued for its devices. downlink_token is encrypted (secure.Keyring), never returned.
ALTER TABLE ingest_keys ADD COLUMN network text CHECK (network IN ('chirpstack','ttn'));
ALTER TABLE ingest_keys ADD COLUMN downlink_url text CHECK (downlink_url ~ '^https?://[^\s]{1,200}$');
ALTER TABLE ingest_keys ADD COLUMN downlink_app text CHECK (downlink_app ~ '^[a-z0-9][a-z0-9_-]{0,63}(/[a-z0-9][a-z0-9_-]{0,63})?$'); -- TTN "app/webhook"
ALTER TABLE ingest_keys ADD COLUMN downlink_token bytea;
ALTER TABLE ingest_keys ADD CONSTRAINT ingest_keys_downlink CHECK ((downlink_url IS NULL) = (network IS NULL)
  AND (downlink_url IS NULL) = (downlink_token IS NULL));

-- ---------------------------------------------------------------- interlocks
-- kind block: the command is refused while meter <op> value, or while the meter has no reading newer than
--   max_age_minutes (fail safe: an unknown tank level blocks the pump).
-- kind stop: while the actuator is on (its state metric = 1) and meter <op> value, a safe command is queued
--   without confirmation (tank empty, dry run = pump power below x).
CREATE TABLE interlocks (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id          uuid NOT NULL REFERENCES orgs(id),
  device_id       uuid NOT NULL REFERENCES devices(id),
  name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  kind            text NOT NULL CHECK (kind IN ('block','stop')),
  meter_id        uuid NOT NULL REFERENCES meters(id),
  op              text NOT NULL CHECK (op IN ('below','above')),
  value           numeric NOT NULL,
  max_age_minutes int NOT NULL DEFAULT 60 CHECK (max_age_minutes BETWEEN 1 AND 10080),
  active          boolean NOT NULL DEFAULT true,
  version         int NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  updated_at      timestamptz NOT NULL DEFAULT now(),
  updated_by      uuid,
  deleted_at      timestamptz
);
CREATE TRIGGER interlocks_updated BEFORE UPDATE ON interlocks FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX interlocks_device ON interlocks(org_id, device_id) WHERE deleted_at IS NULL;
CREATE INDEX interlocks_meter ON interlocks(meter_id) WHERE deleted_at IS NULL AND active AND kind='stop';

-- ---------------------------------------------------------------- commands (audit trail)
-- status: pending (waiting for the manual confirm, expires after 5 min) → queued (confirmed; waiting for the
-- downlink job or the device to pull it) → sent → acked (device or state metric confirmed it).
-- Ends: blocked (an interlock refused it, at request or confirm), cancelled, expired, failed (downlink refused or
-- no ack within 30 min of sending).
CREATE TABLE device_commands (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  device_id    uuid NOT NULL REFERENCES devices(id),
  command      text NOT NULL CHECK (command ~ '^[a-z][a-z0-9_]{0,30}$'),
  minutes      int CHECK (minutes BETWEEN 1 AND 720),
  status       text NOT NULL CHECK (status IN ('pending','queued','sent','acked','blocked','cancelled','expired','failed')),
  source       text NOT NULL CHECK (source IN ('user','interlock')),
  fport        int NOT NULL CHECK (fport BETWEEN 1 AND 223),
  payload      bytea NOT NULL,
  expect_key   text,                 -- state metric and value that acknowledge it
  expect_value numeric,
  interlock_id uuid REFERENCES interlocks(id),
  reason       text NOT NULL DEFAULT '' CHECK (length(reason) <= 500), -- why blocked / stopped / failed
  requested_by uuid,
  requested_at timestamptz NOT NULL DEFAULT now(),
  confirmed_by uuid,
  confirmed_at timestamptz,
  expires_at   timestamptz,
  sent_at      timestamptz,
  acked_at     timestamptz,
  finished_at  timestamptz
);
CREATE INDEX device_commands_device ON device_commands(org_id, device_id, requested_at DESC);
CREATE INDEX device_commands_open ON device_commands(device_id, status) WHERE status IN ('pending','queued','sent');
