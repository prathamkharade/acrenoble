-- 0023: M10c-B8 integrations & AI.
-- (1) Vendor-cloud connections (TODO 30, 31): a configurable HTTP/JSON adapter. The poll job GETs base_url +
-- read_path ({ext_id} replaced) for each active device on the connection every poll_minutes and maps JSON paths
-- (dotted, array indexes as numbers) to the model's metric keys. Commands for pump starters go out as
-- command_method base_url + command_path with command_body ({ext_id} {command} {minutes} {state} {fport}
-- {payload_hex} replaced). token is encrypted (secure.Keyring) and never returned.
CREATE TABLE vendor_connections (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  name           text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
  base_url       text NOT NULL CHECK (base_url ~ '^https?://[^\s/]{1,120}(/[^\s]{0,200})?$'),
  auth_header    text NOT NULL DEFAULT 'Authorization' CHECK (auth_header ~ '^[A-Za-z0-9-]{1,40}$'),
  auth_prefix    text NOT NULL DEFAULT 'Bearer ' CHECK (length(auth_prefix) <= 20),
  token          bytea,
  read_path      text NOT NULL CHECK (read_path ~ '^/\S*$' AND length(read_path) <= 300),
  value_paths    jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(value_paths) = 'object'),
  ts_path        text NOT NULL DEFAULT '' CHECK (length(ts_path) <= 120),
  command_path   text CHECK (command_path ~ '^/\S*$' AND length(command_path) <= 300),
  command_method text NOT NULL DEFAULT 'POST' CHECK (command_method IN ('POST','PUT')),
  command_body   text NOT NULL DEFAULT '' CHECK (length(command_body) <= 2000),
  poll_minutes   int NOT NULL DEFAULT 15 CHECK (poll_minutes BETWEEN 1 AND 1440),
  last_polled_at timestamptz,
  last_status    text CHECK (last_status IN ('ok','partial','failed')),
  last_error     text CHECK (length(last_error) <= 200),
  active         boolean NOT NULL DEFAULT true,
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  deleted_at     timestamptz
);
CREATE TRIGGER vendor_connections_updated BEFORE UPDATE ON vendor_connections FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX vendor_connections_org ON vendor_connections(org_id, name) WHERE deleted_at IS NULL;
CREATE INDEX vendor_connections_due ON vendor_connections(last_polled_at) WHERE deleted_at IS NULL AND active;

-- (2) A device may name its vendor connection (vendor-api models) and its own downlink key (TODO 31; default: the
-- org's newest ingest key with downlink settings).
ALTER TABLE devices ADD COLUMN connection_id uuid REFERENCES vendor_connections(id);
ALTER TABLE devices ADD COLUMN downlink_key_id uuid REFERENCES ingest_keys(id);
CREATE INDEX devices_connection ON devices(connection_id) WHERE deleted_at IS NULL AND connection_id IS NOT NULL;

-- (3) Ask your farm (Claude API, opt-in per org). Questions and answers are not stored; only daily counts.
ALTER TABLE orgs ADD COLUMN ask_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE orgs ADD COLUMN ask_enabled_at timestamptz;
CREATE TABLE ask_usage (
  org_id        uuid NOT NULL REFERENCES orgs(id),
  day           date NOT NULL,
  questions     int NOT NULL DEFAULT 0,
  input_tokens  bigint NOT NULL DEFAULT 0,
  output_tokens bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (org_id, day)
);

-- (4) The vendor-cloud pump starter can be commanded now (TODO 31): a state metric and start/stop commands.
-- fport/payload are unused by vendor clouds (the command body template is) but keep the command spec valid.
-- Devices registered before this keep their meters; add the "Pump running" meter by re-registering.
UPDATE sensor_models SET
  metrics = metrics || '[{"key":"state","kind":"actuator","unit":"on","label":"Pump running","min":0,"max":1}]'::jsonb,
  commands = '[
  {"key":"start","label":"Start pump","fport":10,"payload_hex":"01","duration":true,"state":1,"state_key":"state"},
  {"key":"stop","label":"Stop pump","fport":10,"payload_hex":"00","safe":true,"state":0,"state_key":"state"}]'::jsonb,
  version = version + 1
WHERE code = 'pump_starter' AND NOT metrics @> '[{"key":"state"}]'::jsonb;
