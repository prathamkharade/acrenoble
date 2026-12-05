-- 0002_tenancy: platform reference data (countries, regions, units, lookups), tenancy core
-- (orgs, username login, roles, memberships), platform roles + TOTP, record_history.
-- Seeds are synthetic reference data only. No accounts are seeded (RULES.md §15).

-- ---------------------------------------------------------------- platform reference data
CREATE TABLE countries (
  code              text PRIMARY KEY CHECK (code ~ '^[A-Z]{2}$'),
  name              text NOT NULL,
  currency          text NOT NULL,
  currency_symbol   text NOT NULL DEFAULT '',
  locale            text NOT NULL,
  date_format       text NOT NULL DEFAULT 'dd/MM/yyyy',
  time_format       smallint NOT NULL DEFAULT 12 CHECK (time_format IN (12, 24)),
  week_start        smallint NOT NULL DEFAULT 1 CHECK (week_start BETWEEN 1 AND 7), -- 1 = Monday
  default_area_unit text NOT NULL DEFAULT 'acre',
  weight_unit       text NOT NULL DEFAULT 'kg',
  volume_unit       text NOT NULL DEFAULT 'l',
  tax_name          text NOT NULL DEFAULT '',
  languages         text[] NOT NULL DEFAULT '{en}',
  updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER countries_updated BEFORE UPDATE ON countries FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE regions (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  country_code text NOT NULL REFERENCES countries(code),
  parent_id    uuid REFERENCES regions(id),
  level        text NOT NULL CHECK (level IN ('state', 'district')),
  code         text NOT NULL,                 -- ISO 3166-2 subdivision code for states (IN-MH)
  name         text NOT NULL,
  names        jsonb NOT NULL DEFAULT '{}',   -- {"hi": "…"}
  forecast_lat numeric(6,3),                  -- district centroid, weather only; never a user location
  forecast_lon numeric(6,3),
  UNIQUE (country_code, code)
);
CREATE INDEX regions_parent ON regions(country_code, level, parent_id);

CREATE TABLE units (
  code         text PRIMARY KEY,
  kind         text NOT NULL CHECK (kind IN ('area','weight','volume','count','length','energy','time')),
  names        jsonb NOT NULL,                -- {"en": "Acre", "hi": "एकड़"}
  to_base      numeric NOT NULL CHECK (to_base > 0), -- base: m², kg, l, 1, m, kWh, h
  country_code text REFERENCES countries(code),      -- NULL = universal
  region_id    uuid REFERENCES regions(id),          -- local land units differ per state
  active       boolean NOT NULL DEFAULT true
);

CREATE TABLE lookup_lists (
  key         text PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_]{1,40}$'),
  names       jsonb NOT NULL,
  description text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,             -- bumped on any value change → client ETag
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE lookup_values (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  list_key    text NOT NULL REFERENCES lookup_lists(key),
  code        text NOT NULL,
  labels      jsonb NOT NULL,
  sort        int NOT NULL DEFAULT 0,
  active      boolean NOT NULL DEFAULT true,
  merged_into uuid REFERENCES lookup_values(id),
  attrs       jsonb NOT NULL DEFAULT '{}',
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (list_key, code)
);
CREATE TRIGGER lookup_values_updated BEFORE UPDATE ON lookup_values FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX lookup_values_list ON lookup_values(list_key, sort, code);

-- ---------------------------------------------------------------- orgs
CREATE TABLE orgs (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  code             citext NOT NULL UNIQUE CHECK (code ~ '^[a-z][a-z0-9]{2,19}$'), -- username prefix
  name             text NOT NULL,
  country_code     text NOT NULL REFERENCES countries(code),
  region_id        uuid NOT NULL REFERENCES regions(id),   -- state
  district_id      uuid REFERENCES regions(id),
  language         text NOT NULL DEFAULT 'en',
  overrides        jsonb NOT NULL DEFAULT '{}',            -- currency/date/time/area unit
  plan_id          uuid,                                   -- FK added with plans (M1)
  plan_expires_at  timestamptz,
  status           text NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','closed')),
  approval_enabled boolean NOT NULL DEFAULT false,
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL DEFAULT now(),
  created_by       uuid,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  updated_by       uuid,
  deleted_at       timestamptz,
  search           tsvector GENERATED ALWAYS AS (to_tsvector('simple', code || ' ' || name)) STORED
);
CREATE TRIGGER orgs_updated BEFORE UPDATE ON orgs FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX orgs_created ON orgs(created_at DESC, id DESC);
CREATE INDEX orgs_search ON orgs USING gin(search);
CREATE INDEX orgs_name_trgm ON orgs USING gin(name gin_trgm_ops);
COMMENT ON COLUMN orgs.name IS 'pii=identity basis=contract retention=org+grace';

-- ---------------------------------------------------------------- users: username login, org, platform role, TOTP
ALTER TABLE users
  ADD COLUMN username             citext UNIQUE CHECK (username ~ '^[a-z][a-z0-9]{2,19}(\.[a-z][a-z0-9_]{1,29})?$'),
  ADD COLUMN org_id               uuid REFERENCES orgs(id),
  ADD COLUMN platform_role        text NOT NULL DEFAULT 'none'
                                  CHECK (platform_role IN ('none','super_admin','support','catalog_editor')),
  ADD COLUMN must_change_password boolean NOT NULL DEFAULT false,
  ADD COLUMN totp_secret_enc      bytea,     -- AES-GCM (secure.Keyring)
  ADD COLUMN totp_last_step       bigint,    -- replay protection
  ADD COLUMN age_confirmed_by     uuid;      -- owner/admin who confirmed the person is an adult
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_check;
ALTER TABLE users ADD CONSTRAINT users_identifier CHECK (email IS NOT NULL OR phone_hash IS NOT NULL OR username IS NOT NULL);
ALTER TABLE users ADD CONSTRAINT users_platform_no_org CHECK (platform_role = 'none' OR org_id IS NULL);
CREATE INDEX users_org ON users(org_id) WHERE org_id IS NOT NULL;
COMMENT ON COLUMN users.username        IS 'pii=identifier basis=contract retention=account+grace';
COMMENT ON COLUMN users.totp_secret_enc IS 'pii=credential basis=contract retention=account encrypted=aes-gcm';
COMMENT ON COLUMN users.age_confirmed_by IS 'pii=pseudonymous basis=contract retention=account';

-- ---------------------------------------------------------------- roles (permission toggles per org)
CREATE TABLE roles (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  name        text NOT NULL,
  is_owner    boolean NOT NULL DEFAULT false,
  permissions text[] NOT NULL DEFAULT '{}',   -- codes from the Go registry (perm.Registry)
  see_money   boolean NOT NULL DEFAULT false,
  visibility  text NOT NULL DEFAULT 'all' CHECK (visibility IN ('all','assigned')),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz
);
CREATE TRIGGER roles_updated BEFORE UPDATE ON roles FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX roles_name ON roles(org_id, lower(name)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX roles_one_owner ON roles(org_id) WHERE is_owner AND deleted_at IS NULL;

-- ---------------------------------------------------------------- memberships (one org per user in v1)
CREATE TABLE memberships (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  user_id     uuid NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
  role_id     uuid NOT NULL REFERENCES roles(id),
  scope       jsonb,                          -- NULL = all; {"farms":[],"blocks":[],"fields":[]}
  reports_to  uuid REFERENCES users(id) ON DELETE SET NULL,
  title       text NOT NULL DEFAULT '',
  active      boolean NOT NULL DEFAULT true,
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz
);
CREATE TRIGGER memberships_updated BEFORE UPDATE ON memberships FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX memberships_org ON memberships(org_id, created_at DESC, id DESC);
CREATE INDEX memberships_role ON memberships(role_id);
COMMENT ON COLUMN memberships.title IS 'pii=employment basis=contract retention=org+grace';

-- ---------------------------------------------------------------- record_history (append-only, monthly partitions)
CREATE TABLE record_history (
  id          uuid NOT NULL DEFAULT uuidv7(),
  org_id      uuid,                           -- NULL for platform records
  entity      text NOT NULL,
  entity_id   uuid NOT NULL,
  op          text NOT NULL CHECK (op IN ('create','update','delete','restore','merge')),
  diff        jsonb NOT NULL DEFAULT '{}',
  by_user     uuid,                           -- no FK: survives erasure as a pseudonymous id
  at          timestamptz NOT NULL DEFAULT now(),
  source      text NOT NULL DEFAULT 'measured',
  device_time timestamptz,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);
CREATE TABLE record_history_default PARTITION OF record_history DEFAULT;
CREATE INDEX record_history_entity ON record_history(entity, entity_id, at DESC);
CREATE INDEX record_history_org ON record_history(org_id, at DESC);
COMMENT ON COLUMN record_history.diff IS 'pii=possible basis=contract retention=3y (min 1y DPDP)';

-- ---------------------------------------------------------------- seed: India
INSERT INTO countries(code, name, currency, currency_symbol, locale, date_format, time_format, week_start,
                      default_area_unit, weight_unit, volume_unit, tax_name, languages)
VALUES ('IN', 'India', 'INR', '₹', 'en_IN', 'dd/MM/yyyy', 12, 1, 'acre', 'kg', 'l', 'GST', '{en,hi}');

INSERT INTO regions(country_code, level, code, name, names) VALUES
 ('IN','state','IN-AP','Andhra Pradesh','{"hi":"आंध्र प्रदेश"}'),
 ('IN','state','IN-AR','Arunachal Pradesh','{"hi":"अरुणाचल प्रदेश"}'),
 ('IN','state','IN-AS','Assam','{"hi":"असम"}'),
 ('IN','state','IN-BR','Bihar','{"hi":"बिहार"}'),
 ('IN','state','IN-CT','Chhattisgarh','{"hi":"छत्तीसगढ़"}'),
 ('IN','state','IN-GA','Goa','{"hi":"गोवा"}'),
 ('IN','state','IN-GJ','Gujarat','{"hi":"गुजरात"}'),
 ('IN','state','IN-HR','Haryana','{"hi":"हरियाणा"}'),
 ('IN','state','IN-HP','Himachal Pradesh','{"hi":"हिमाचल प्रदेश"}'),
 ('IN','state','IN-JH','Jharkhand','{"hi":"झारखंड"}'),
 ('IN','state','IN-KA','Karnataka','{"hi":"कर्नाटक"}'),
 ('IN','state','IN-KL','Kerala','{"hi":"केरल"}'),
 ('IN','state','IN-MP','Madhya Pradesh','{"hi":"मध्य प्रदेश"}'),
 ('IN','state','IN-MH','Maharashtra','{"hi":"महाराष्ट्र"}'),
 ('IN','state','IN-MN','Manipur','{"hi":"मणिपुर"}'),
 ('IN','state','IN-ML','Meghalaya','{"hi":"मेघालय"}'),
 ('IN','state','IN-MZ','Mizoram','{"hi":"मिज़ोरम"}'),
 ('IN','state','IN-NL','Nagaland','{"hi":"नागालैंड"}'),
 ('IN','state','IN-OR','Odisha','{"hi":"ओडिशा"}'),
 ('IN','state','IN-PB','Punjab','{"hi":"पंजाब"}'),
 ('IN','state','IN-RJ','Rajasthan','{"hi":"राजस्थान"}'),
 ('IN','state','IN-SK','Sikkim','{"hi":"सिक्किम"}'),
 ('IN','state','IN-TN','Tamil Nadu','{"hi":"तमिलनाडु"}'),
 ('IN','state','IN-TG','Telangana','{"hi":"तेलंगाना"}'),
 ('IN','state','IN-TR','Tripura','{"hi":"त्रिपुरा"}'),
 ('IN','state','IN-UP','Uttar Pradesh','{"hi":"उत्तर प्रदेश"}'),
 ('IN','state','IN-UT','Uttarakhand','{"hi":"उत्तराखंड"}'),
 ('IN','state','IN-WB','West Bengal','{"hi":"पश्चिम बंगाल"}'),
 ('IN','state','IN-AN','Andaman and Nicobar Islands','{"hi":"अंडमान और निकोबार द्वीपसमूह"}'),
 ('IN','state','IN-CH','Chandigarh','{"hi":"चंडीगढ़"}'),
 ('IN','state','IN-DH','Dadra and Nagar Haveli and Daman and Diu','{"hi":"दादरा और नगर हवेली और दमन और दीव"}'),
 ('IN','state','IN-DL','Delhi','{"hi":"दिल्ली"}'),
 ('IN','state','IN-JK','Jammu and Kashmir','{"hi":"जम्मू और कश्मीर"}'),
 ('IN','state','IN-LA','Ladakh','{"hi":"लद्दाख"}'),
 ('IN','state','IN-LD','Lakshadweep','{"hi":"लक्षद्वीप"}'),
 ('IN','state','IN-PY','Puducherry','{"hi":"पुडुचेरी"}');

-- Universal units (to_base: m², kg, l, 1, m, kWh, h). State-specific land units (bigha, biswa…) vary by
-- state and are added per region by catalog editors (M1), never guessed here.
INSERT INTO units(code, kind, names, to_base, country_code) VALUES
 ('m2',      'area',   '{"en":"Square metre","hi":"वर्ग मीटर"}', 1, NULL),
 ('ha',      'area',   '{"en":"Hectare","hi":"हेक्टेयर"}', 10000, NULL),
 ('acre',    'area',   '{"en":"Acre","hi":"एकड़"}', 4046.8564224, NULL),
 ('sqft',    'area',   '{"en":"Square foot","hi":"वर्ग फुट"}', 0.09290304, NULL),
 ('guntha',  'area',   '{"en":"Guntha","hi":"गुंठा"}', 101.17141056, 'IN'),
 ('cent',    'area',   '{"en":"Cent","hi":"सेंट"}', 40.468564224, 'IN'),
 ('kanal',   'area',   '{"en":"Kanal","hi":"कनाल"}', 505.857, 'IN'),
 ('marla',   'area',   '{"en":"Marla","hi":"मरला"}', 25.29285, 'IN'),
 ('g',       'weight', '{"en":"Gram","hi":"ग्राम"}', 0.001, NULL),
 ('kg',      'weight', '{"en":"Kilogram","hi":"किलोग्राम"}', 1, NULL),
 ('quintal', 'weight', '{"en":"Quintal","hi":"क्विंटल"}', 100, NULL),
 ('t',       'weight', '{"en":"Tonne","hi":"टन"}', 1000, NULL),
 ('ml',      'volume', '{"en":"Millilitre","hi":"मिलीलीटर"}', 0.001, NULL),
 ('l',       'volume', '{"en":"Litre","hi":"लीटर"}', 1, NULL),
 ('kl',      'volume', '{"en":"Kilolitre","hi":"किलोलीटर"}', 1000, NULL),
 ('pcs',     'count',  '{"en":"Pieces","hi":"नग"}', 1, NULL),
 ('m',       'length', '{"en":"Metre","hi":"मीटर"}', 1, NULL),
 ('ft',      'length', '{"en":"Foot","hi":"फुट"}', 0.3048, NULL),
 ('kwh',     'energy', '{"en":"Kilowatt-hour","hi":"किलोवाट-घंटा"}', 1, NULL),
 ('h',       'time',   '{"en":"Hour","hi":"घंटा"}', 1, NULL);

INSERT INTO lookup_lists(key, names) VALUES
 ('field_status',      '{"en":"Field status","hi":"खेत की स्थिति"}'),
 ('soil_type',         '{"en":"Soil type","hi":"मिट्टी का प्रकार"}'),
 ('irrigation_method', '{"en":"Irrigation method","hi":"सिंचाई विधि"}'),
 ('season',            '{"en":"Season","hi":"मौसम"}'),
 ('feature_type',      '{"en":"Feature type","hi":"संरचना प्रकार"}'),
 ('growth_stage',      '{"en":"Growth stage","hi":"वृद्धि अवस्था"}');

INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('field_status','active','{"en":"Active","hi":"सक्रिय"}',1),
 ('field_status','fallow','{"en":"Fallow","hi":"परती"}',2),
 ('field_status','preparing','{"en":"Preparing","hi":"तैयारी में"}',3),
 ('field_status','retired','{"en":"Retired","hi":"बंद"}',4),
 ('soil_type','alluvial','{"en":"Alluvial","hi":"जलोढ़"}',1),
 ('soil_type','black','{"en":"Black (regur)","hi":"काली (रेगुर)"}',2),
 ('soil_type','red','{"en":"Red","hi":"लाल"}',3),
 ('soil_type','laterite','{"en":"Laterite","hi":"लैटेराइट"}',4),
 ('soil_type','sandy','{"en":"Sandy / desert","hi":"रेतीली"}',5),
 ('soil_type','clay','{"en":"Clay","hi":"चिकनी"}',6),
 ('soil_type','loam','{"en":"Loam","hi":"दोमट"}',7),
 ('irrigation_method','drip','{"en":"Drip","hi":"टपक (ड्रिप)"}',1),
 ('irrigation_method','sprinkler','{"en":"Sprinkler","hi":"फव्वारा"}',2),
 ('irrigation_method','flood','{"en":"Flood","hi":"बाढ़ सिंचाई"}',3),
 ('irrigation_method','furrow','{"en":"Furrow","hi":"कूंड"}',4),
 ('irrigation_method','rainfed','{"en":"Rainfed","hi":"वर्षा आधारित"}',5),
 ('season','kharif','{"en":"Kharif","hi":"खरीफ"}',1),
 ('season','rabi','{"en":"Rabi","hi":"रबी"}',2),
 ('season','zaid','{"en":"Zaid","hi":"ज़ायद"}',3),
 ('season','perennial','{"en":"Perennial","hi":"बारहमासी"}',4),
 ('feature_type','well','{"en":"Well","hi":"कुआँ"}',1),
 ('feature_type','borewell','{"en":"Borewell","hi":"बोरवेल"}',2),
 ('feature_type','tank','{"en":"Tank","hi":"टंकी"}',3),
 ('feature_type','pond','{"en":"Farm pond","hi":"खेत तालाब"}',4),
 ('feature_type','building','{"en":"Building","hi":"भवन"}',5),
 ('feature_type','store','{"en":"Store","hi":"गोदाम"}',6),
 ('feature_type','gate','{"en":"Gate","hi":"फाटक"}',7),
 ('growth_stage','nursery','{"en":"Nursery","hi":"नर्सरी"}',1),
 ('growth_stage','vegetative','{"en":"Vegetative","hi":"वानस्पतिक"}',2),
 ('growth_stage','flowering','{"en":"Flowering","hi":"फूल आना"}',3),
 ('growth_stage','fruiting','{"en":"Fruiting","hi":"फल आना"}',4),
 ('growth_stage','harvest','{"en":"Harvest","hi":"कटाई"}',5),
 ('growth_stage','dormant','{"en":"Dormant","hi":"सुप्त"}',6);
