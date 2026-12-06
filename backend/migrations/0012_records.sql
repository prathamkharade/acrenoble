-- 0012: knowledge, compliance and risk records (M9, DATA_MODEL.md §Knowledge, compliance, risk):
-- documents vault + attachments (files are kit media uploaded by a member; the org row points at them),
-- knowledge (SOPs, protocols, manuals, training material, lessons) + training records, cover plans +
-- absences (an absence reassigns the person's open tasks to the first available backup and puts them
-- back when the absence is removed), waste, ecology, certifications + inspections, risks + incidents.
-- Personal data: absences (who is away, why), incident descriptions (free text, no medical details),
-- cover-plan duties/handover notes, training trainer names, document/knowledge free text.

INSERT INTO lookup_lists(key, names) VALUES
 ('document_type',  '{"en":"Document type","hi":"दस्तावेज़ प्रकार"}'),
 ('absence_reason', '{"en":"Absence reason","hi":"अनुपस्थिति का कारण"}'),
 ('waste_stream',   '{"en":"Waste stream","hi":"कचरे का प्रकार"}'),
 ('waste_method',   '{"en":"Waste handling","hi":"कचरा निपटान"}'),
 ('cert_type',      '{"en":"Certification","hi":"प्रमाणन"}');
INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('document_type','land','{"en":"Land record","hi":"भूमि अभिलेख"}',1),
 ('document_type','lease','{"en":"Lease / agreement","hi":"पट्टा / अनुबंध"}',2),
 ('document_type','invoice','{"en":"Invoice / bill","hi":"बिल"}',3),
 ('document_type','certificate','{"en":"Certificate","hi":"प्रमाणपत्र"}',4),
 ('document_type','licence','{"en":"Licence / permit","hi":"लाइसेंस / परमिट"}',5),
 ('document_type','insurance','{"en":"Insurance","hi":"बीमा"}',6),
 ('document_type','scheme','{"en":"Government scheme / subsidy","hi":"सरकारी योजना / सब्सिडी"}',7),
 ('document_type','soil_card','{"en":"Soil Health Card","hi":"मृदा स्वास्थ्य कार्ड"}',8),
 ('document_type','manual','{"en":"Manual / warranty","hi":"मैनुअल / वारंटी"}',9),
 ('document_type','other','{"en":"Other","hi":"अन्य"}',99),
 ('absence_reason','leave','{"en":"Leave","hi":"छुट्टी"}',1),
 ('absence_reason','sick','{"en":"Unwell","hi":"अस्वस्थ"}',2),
 ('absence_reason','travel','{"en":"Travel","hi":"यात्रा"}',3),
 ('absence_reason','training','{"en":"Training","hi":"प्रशिक्षण"}',4),
 ('absence_reason','other','{"en":"Other","hi":"अन्य"}',99),
 ('waste_stream','crop_residue','{"en":"Crop residue","hi":"फसल अवशेष"}',1),
 ('waste_stream','prunings','{"en":"Prunings","hi":"छंटाई"}',2),
 ('waste_stream','rejected_produce','{"en":"Rejected produce","hi":"खराब उपज"}',3),
 ('waste_stream','chemical_containers','{"en":"Empty chemical containers","hi":"खाली रसायन डिब्बे"}',4),
 ('waste_stream','plastic','{"en":"Plastic / mulch film","hi":"प्लास्टिक / मल्च फिल्म"}',5),
 ('waste_stream','packaging','{"en":"Packaging","hi":"पैकेजिंग"}',6),
 ('waste_stream','oil','{"en":"Used oil","hi":"इस्तेमाल किया तेल"}',7),
 ('waste_stream','other','{"en":"Other","hi":"अन्य"}',99),
 ('waste_method','compost','{"en":"Compost","hi":"खाद"}',1),
 ('waste_method','reuse','{"en":"Reuse","hi":"पुनः उपयोग"}',2),
 ('waste_method','recycle','{"en":"Recycle","hi":"पुनर्चक्रण"}',3),
 ('waste_method','return','{"en":"Return to supplier","hi":"विक्रेता को वापस"}',4),
 ('waste_method','landfill','{"en":"Landfill","hi":"लैंडफिल"}',5),
 ('waste_method','burn','{"en":"Burning","hi":"जलाना"}',6),
 ('cert_type','organic','{"en":"Organic (NPOP)","hi":"जैविक (NPOP)"}',1),
 ('cert_type','pgs','{"en":"PGS-India","hi":"पीजीएस-इंडिया"}',2),
 ('cert_type','gap','{"en":"GAP / IndGAP","hi":"जीएपी / इंडजीएपी"}',3),
 ('cert_type','globalgap','{"en":"GLOBALG.A.P.","hi":"ग्लोबलगैप"}',4),
 ('cert_type','fssai','{"en":"FSSAI","hi":"एफएसएसएआई"}',5),
 ('cert_type','export','{"en":"Export registration","hi":"निर्यात पंजीकरण"}',6),
 ('cert_type','other','{"en":"Other","hi":"अन्य"}',99),
 ('activity_type','corrective','{"en":"Corrective action","hi":"सुधारात्मक कार्य"}',11);

-- ---------------------------------------------------------------- documents + attachments
CREATE TABLE documents (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  type        uuid NOT NULL REFERENCES lookup_values(id),
  media_id    uuid REFERENCES media(id) ON DELETE SET NULL,  -- null only after the uploader's account is purged
  issued_on   date,
  expires_on  date,
  tags        text[] NOT NULL DEFAULT '{}',
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 4000),
  search      tsvector GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || notes)) STORED,
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER documents_updated BEFORE UPDATE ON documents FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX documents_list ON documents(org_id, updated_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX documents_expires ON documents(org_id, expires_on) WHERE deleted_at IS NULL AND expires_on IS NOT NULL;
CREATE INDEX documents_search ON documents USING gin(search);
CREATE INDEX documents_title_trgm ON documents USING gin(title gin_trgm_ops);
COMMENT ON COLUMN documents.title IS 'pii=free_text(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN documents.notes IS 'pii=free_text(T1) basis=contract retention=org+grace';

CREATE TABLE attachments (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  entity      text NOT NULL CHECK (entity ~ '^[a-z_]{2,40}$'),
  entity_id   uuid NOT NULL,
  media_id    uuid REFERENCES media(id) ON DELETE CASCADE,
  document_id uuid REFERENCES documents(id),
  caption     text NOT NULL DEFAULT '' CHECK (length(caption) <= 200),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz,
  CHECK ((media_id IS NULL) <> (document_id IS NULL))
);
CREATE TRIGGER attachments_updated BEFORE UPDATE ON attachments FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX attachments_entity ON attachments(org_id, entity, entity_id, created_at DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN attachments.caption IS 'pii=free_text(T1) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- knowledge + training
CREATE TABLE knowledge (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  kind           text NOT NULL CHECK (kind IN ('sop','protocol','manual','training','lesson')),
  title          text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  body           text NOT NULL DEFAULT '' CHECK (length(body) <= 50000),   -- markdown
  revision       text NOT NULL DEFAULT '' CHECK (length(revision) <= 20),
  crops          uuid[] NOT NULL DEFAULT '{}',                             -- catalog crops
  activity_types uuid[] NOT NULL DEFAULT '{}',                             -- lookup activity_type
  doc_ids        uuid[] NOT NULL DEFAULT '{}',                             -- documents
  notes          text NOT NULL DEFAULT '' CHECK (length(notes) <= 4000),
  search         tsvector GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || body)) STORED,
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  device_time    timestamptz,
  deleted_at     timestamptz
);
CREATE TRIGGER knowledge_updated BEFORE UPDATE ON knowledge FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX knowledge_list ON knowledge(org_id, updated_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX knowledge_search ON knowledge USING gin(search);
CREATE INDEX knowledge_title_trgm ON knowledge USING gin(title gin_trgm_ops);
COMMENT ON COLUMN knowledge.body IS 'pii=free_text(T1, lessons may name people) basis=contract retention=org+grace';

-- SOP link on tasks (M3 TODO): which procedure to follow
ALTER TABLE activities ADD CONSTRAINT activities_sop_fk FOREIGN KEY (sop_id) REFERENCES knowledge(id);

CREATE TABLE training_records (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  person_id    uuid NOT NULL REFERENCES people(id),
  knowledge_id uuid NOT NULL REFERENCES knowledge(id),
  date         date NOT NULL,
  trainer      text NOT NULL DEFAULT '' CHECK (length(trainer) <= 120),
  notes        text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  device_time  timestamptz,
  deleted_at   timestamptz
);
CREATE TRIGGER training_records_updated BEFORE UPDATE ON training_records FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX training_records_list ON training_records(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX training_records_person ON training_records(org_id, person_id, date DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN training_records.person_id IS 'pii=person_ref(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN training_records.trainer IS 'pii=name(T1) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- cover plans + absences
-- A plan belongs to a member (user_id) or to a role (role_id); backups are members in order of preference.
CREATE TABLE cover_plans (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id         uuid NOT NULL REFERENCES orgs(id),
  user_id        uuid REFERENCES users(id),
  role_id        uuid REFERENCES roles(id),
  backups        uuid[] NOT NULL DEFAULT '{}',
  duties         text NOT NULL DEFAULT '' CHECK (length(duties) <= 4000),
  handover_notes text NOT NULL DEFAULT '' CHECK (length(handover_notes) <= 4000),
  notes          text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  created_by     uuid,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  updated_by     uuid,
  device_time    timestamptz,
  deleted_at     timestamptz,
  CHECK ((user_id IS NULL) <> (role_id IS NULL))
);
CREATE TRIGGER cover_plans_updated BEFORE UPDATE ON cover_plans FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX cover_plans_user ON cover_plans(org_id, user_id) WHERE deleted_at IS NULL AND user_id IS NOT NULL;
CREATE UNIQUE INDEX cover_plans_role ON cover_plans(org_id, role_id) WHERE deleted_at IS NULL AND role_id IS NOT NULL;
CREATE INDEX cover_plans_list ON cover_plans(org_id, updated_at DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN cover_plans.user_id IS 'pii=member_ref(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN cover_plans.backups IS 'pii=member_ref(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN cover_plans.duties IS 'pii=free_text(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN cover_plans.handover_notes IS 'pii=free_text(T1) basis=contract retention=org+grace';

CREATE TABLE absences (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  user_id       uuid NOT NULL REFERENCES users(id),
  from_date     date NOT NULL,
  to_date       date NOT NULL,
  reason        uuid REFERENCES lookup_values(id),
  cover_user_id uuid REFERENCES users(id),     -- who took the tasks (null = nobody available)
  reassigned    int NOT NULL DEFAULT 0,
  notes         text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz             -- to_date >= from_date is checked by the API (field error)
);
CREATE TRIGGER absences_updated BEFORE UPDATE ON absences FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX absences_list ON absences(org_id, from_date DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX absences_user ON absences(org_id, user_id, from_date) WHERE deleted_at IS NULL;
COMMENT ON COLUMN absences.user_id IS 'pii=member_absence(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN absences.from_date IS 'pii=member_absence(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN absences.to_date IS 'pii=member_absence(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN absences.reason IS 'pii=member_absence(T1, coarse reason only, no medical details) basis=contract retention=org+grace';
COMMENT ON COLUMN absences.cover_user_id IS 'pii=member_ref(T1) basis=contract retention=org+grace';
COMMENT ON COLUMN absences.notes IS 'pii=free_text(T1) basis=contract retention=org+grace';

-- Tasks moved by an absence remember whose they were, so removing the absence gives them back.
ALTER TABLE activities ADD COLUMN cover_absence_id uuid REFERENCES absences(id), ADD COLUMN covered_user_id uuid REFERENCES users(id);
COMMENT ON COLUMN activities.covered_user_id IS 'pii=member_ref(T1) basis=contract retention=org+grace';
CREATE INDEX activities_cover ON activities(cover_absence_id) WHERE cover_absence_id IS NOT NULL;

-- ---------------------------------------------------------------- waste + ecology
CREATE TABLE waste_records (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  farm_id     uuid REFERENCES farms(id),
  field_id    uuid REFERENCES fields(id),
  stream      uuid NOT NULL REFERENCES lookup_values(id),
  qty         numeric NOT NULL CHECK (qty >= 0),
  unit        text NOT NULL CHECK (length(unit) BETWEEN 1 AND 20),
  date        date NOT NULL,
  method      uuid NOT NULL REFERENCES lookup_values(id),
  destination text NOT NULL DEFAULT '' CHECK (length(destination) <= 200),
  source      text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER waste_records_updated BEFORE UPDATE ON waste_records FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX waste_records_list ON waste_records(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;

CREATE TABLE ecology_records (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  farm_id     uuid REFERENCES farms(id),
  field_id    uuid REFERENCES fields(id),
  kind        text NOT NULL CHECK (kind IN ('pollinator','beehive','beneficial','wildlife','tree_planting','habitat','conservation')),
  subject_id  uuid REFERENCES catalog_items(id),
  count       int CHECK (count >= 0),
  date        date NOT NULL,
  source      text NOT NULL DEFAULT 'measured' CHECK (source IN ('measured','estimated','sensor','import','calculated')),
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER ecology_records_updated BEFORE UPDATE ON ecology_records FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX ecology_records_list ON ecology_records(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- certifications + inspections
CREATE TABLE certifications (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  type        uuid NOT NULL REFERENCES lookup_values(id),
  body        text NOT NULL DEFAULT '' CHECK (length(body) <= 200),     -- certifying body
  number      text NOT NULL DEFAULT '' CHECK (length(number) <= 80),
  valid_from  date,
  valid_to    date,
  scope       text NOT NULL DEFAULT '' CHECK (length(scope) <= 2000),
  document_id uuid REFERENCES documents(id),
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER certifications_updated BEFORE UPDATE ON certifications FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX certifications_list ON certifications(org_id, valid_to DESC, id DESC) WHERE deleted_at IS NULL;

CREATE TABLE inspections (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id           uuid NOT NULL REFERENCES orgs(id),
  certification_id uuid REFERENCES certifications(id),
  date             date NOT NULL,
  authority        text NOT NULL DEFAULT '' CHECK (length(authority) <= 200),
  findings         text NOT NULL DEFAULT '' CHECK (length(findings) <= 4000),
  corrective_ids   uuid[] NOT NULL DEFAULT '{}',                        -- activities (corrective tasks)
  closed           boolean NOT NULL DEFAULT false,
  notes            text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL DEFAULT now(),
  created_by       uuid,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  updated_by       uuid,
  device_time      timestamptz,
  deleted_at       timestamptz
);
CREATE TRIGGER inspections_updated BEFORE UPDATE ON inspections FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX inspections_list ON inspections(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------- risks + incidents
CREATE TABLE risks (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  description text NOT NULL CHECK (length(description) BETWEEN 1 AND 2000),
  probability int CHECK (probability BETWEEN 1 AND 5),
  impact      int CHECK (impact BETWEEN 1 AND 5),
  asset_id    uuid REFERENCES assets(id),
  mitigation  text NOT NULL DEFAULT '' CHECK (length(mitigation) <= 4000),
  owner_id    uuid REFERENCES users(id),
  review_on   date,
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER risks_updated BEFORE UPDATE ON risks FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX risks_list ON risks(org_id, updated_at DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN risks.owner_id IS 'pii=member_ref(T1) basis=contract retention=org+grace';

CREATE TABLE incidents (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  farm_id     uuid REFERENCES farms(id),
  field_id    uuid REFERENCES fields(id),
  date        date NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('accident','theft','fire','flood','weather','spill','outbreak','power','other')),
  severity    text NOT NULL DEFAULT 'low' CHECK (severity IN ('low','medium','high','critical')),
  description text NOT NULL DEFAULT '' CHECK (length(description) <= 4000),
  loss        numeric CHECK (loss >= 0),
  actions     text NOT NULL DEFAULT '' CHECK (length(actions) <= 4000),
  asset_id    uuid REFERENCES assets(id),
  risk_id     uuid REFERENCES risks(id),
  closed      boolean NOT NULL DEFAULT false,
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  device_time timestamptz,
  deleted_at  timestamptz
);
CREATE TRIGGER incidents_updated BEFORE UPDATE ON incidents FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX incidents_list ON incidents(org_id, date DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN incidents.description IS 'pii=free_text(T1, may name people; no medical details) basis=contract retention=org+grace';
COMMENT ON COLUMN incidents.actions IS 'pii=free_text(T1) basis=contract retention=org+grace';

-- New permission module "cover" (cover plans + absences). Pre-launch: give existing template roles what the templates give.
UPDATE roles SET permissions = permissions || ARRAY['cover.view','cover.create','cover.edit','cover.delete'], version = version + 1
WHERE name IN ('Partner','Manager') AND NOT is_owner AND NOT ('cover.view' = ANY(permissions));
UPDATE roles SET permissions = permissions || ARRAY['cover.view','cover.create','cover.edit'], version = version + 1
WHERE name = 'Supervisor' AND NOT is_owner AND NOT ('cover.view' = ANY(permissions));
UPDATE roles SET permissions = array_append(permissions, 'cover.view'), version = version + 1
WHERE name = 'Viewer' AND NOT is_owner AND NOT ('cover.view' = ANY(permissions));
