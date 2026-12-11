-- M13-B7: visitor register (DATA_MODEL "M13" visits, RULES §17 Visitors).
-- One row per visit to a farm: who came (name, optional phone, organisation), why (lookup visit_purpose), who
-- hosted them (a member or a person), vehicle, head count, in/out time, material brought in / taken out, the
-- biosecurity / safety checklist and the visitor's acknowledgement of the safety rules. No ID numbers or photos.
-- Rows are hard-deleted (with their history) one year after check-in by the visitors.purge job.

INSERT INTO lookup_lists(key, names) VALUES ('visit_purpose', '{"en":"Visit purpose","hi":"आने का कारण"}');
INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('visit_purpose','buyer','{"en":"Buyer / trader","hi":"खरीदार / व्यापारी"}',1),
 ('visit_purpose','supplier','{"en":"Supplier / delivery","hi":"सप्लायर / डिलीवरी"}',2),
 ('visit_purpose','advisor','{"en":"Advisor / extension officer","hi":"सलाहकार / कृषि अधिकारी"}',3),
 ('visit_purpose','vet','{"en":"Veterinarian","hi":"पशु चिकित्सक"}',4),
 ('visit_purpose','inspector','{"en":"Inspector / auditor","hi":"निरीक्षक / ऑडिटर"}',5),
 ('visit_purpose','contractor','{"en":"Contractor / repair","hi":"ठेकेदार / मरम्मत"}',6),
 ('visit_purpose','guest','{"en":"Guest / family","hi":"मेहमान / परिवार"}',7),
 ('visit_purpose','other','{"en":"Other","hi":"अन्य"}',99);

CREATE TABLE visits (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id          uuid NOT NULL REFERENCES orgs(id),
  farm_id         uuid NOT NULL REFERENCES farms(id),
  field_id        uuid REFERENCES fields(id),            -- unused by the app; the generic place columns
  name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  phone_enc       bytea,
  organisation    text NOT NULL DEFAULT '' CHECK (length(organisation) <= 120),
  purpose         uuid NOT NULL REFERENCES lookup_values(id),
  host_user_id    uuid REFERENCES users(id),
  host_person_id  uuid REFERENCES people(id),
  vehicle_no      text NOT NULL DEFAULT '' CHECK (length(vehicle_no) <= 20),
  people_count    int NOT NULL DEFAULT 1 CHECK (people_count BETWEEN 1 AND 500),
  in_at           timestamptz NOT NULL DEFAULT now(),
  out_at          timestamptz,                           -- check-out ≥ check-in (checked by the API)
  material_in     text NOT NULL DEFAULT '' CHECK (length(material_in) <= 500),
  material_out    text NOT NULL DEFAULT '' CHECK (length(material_out) <= 500),
  checklist       jsonb NOT NULL DEFAULT '{}',
  ack             boolean NOT NULL DEFAULT false,
  notes           text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version         int NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  updated_at      timestamptz NOT NULL DEFAULT now(),
  updated_by      uuid,
  device_time     timestamptz,
  deleted_at      timestamptz,
  search          tsvector GENERATED ALWAYS AS (to_tsvector('simple', name || ' ' || organisation || ' ' || vehicle_no)) STORED
);
CREATE TRIGGER visits_updated BEFORE UPDATE ON visits FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX visits_list ON visits(org_id, in_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX visits_on_site ON visits(org_id, farm_id) WHERE deleted_at IS NULL AND out_at IS NULL;
CREATE INDEX visits_purge ON visits(in_at);
CREATE INDEX visits_search ON visits USING gin(search);
COMMENT ON COLUMN visits.name IS 'pii=name(T1, visitor) basis=legitimate_interest(site safety) retention=1y';
COMMENT ON COLUMN visits.phone_enc IS 'pii=contact(T2 AES-GCM, visitor, optional) basis=legitimate_interest(site safety) retention=1y';
COMMENT ON COLUMN visits.organisation IS 'pii=affiliation(T1, visitor) basis=legitimate_interest(site safety) retention=1y';
COMMENT ON COLUMN visits.vehicle_no IS 'pii=identifier(vehicle registration) basis=legitimate_interest(site safety) retention=1y';
COMMENT ON COLUMN visits.material_in IS 'pii=free_text(T1, may name people) basis=legitimate_interest retention=1y';
COMMENT ON COLUMN visits.material_out IS 'pii=free_text(T1, may name people) basis=legitimate_interest retention=1y';
COMMENT ON COLUMN visits.notes IS 'pii=free_text(T1, may name people) basis=legitimate_interest retention=1y';

-- ---------------------------------------------------------------- permissions
-- New module `visitors`: Partner/Manager all, Supervisor view+create+edit (check-out is an edit), Viewer view.
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['visitors.view','visitors.create','visitors.edit','visitors.delete','visitors.export']) x), version = version + 1
  WHERE NOT is_owner AND name IN ('Partner','Manager') AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'visitors.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions ||
    ARRAY['visitors.view','visitors.create','visitors.edit']) x), version = version + 1
  WHERE NOT is_owner AND name = 'Supervisor' AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'visitors.%');
UPDATE roles SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(permissions || ARRAY['visitors.view']) x), version = version + 1
  WHERE NOT is_owner AND name = 'Viewer' AND NOT EXISTS (SELECT 1 FROM unnest(permissions) p WHERE p LIKE 'visitors.%');

-- visit_overstay: still on site after the farm's closing time (org alert threshold visitor_close_hour, default
-- 18:00 org-local) of the day they came; someone who came after closing has until closing the next day.
CREATE FUNCTION visit_overstay(p_org uuid, p_in timestamptz, p_out timestamptz) RETURNS boolean
LANGUAGE sql STABLE AS $$
  SELECT p_out IS NULL AND (now() AT TIME ZONE co.timezone) > (
    SELECT CASE WHEN l.t >= l.d THEN l.d + interval '1 day' ELSE l.d END
    FROM (SELECT p_in AT TIME ZONE co.timezone AS t, (p_in AT TIME ZONE co.timezone)::date
      + make_interval(hours => coalesce((o.alert_thresholds->>'visitor_close_hour')::int, 18)) AS d) l)
  FROM orgs o JOIN countries co ON co.code = o.country_code WHERE o.id = p_org
$$;
