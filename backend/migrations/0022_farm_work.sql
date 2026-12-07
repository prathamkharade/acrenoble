-- 0022: M10c-B6 farm & work.
-- (1) Structured inspection findings (TODO 29): one row per non-compliance, with its own corrective task.
CREATE TABLE inspection_findings (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  inspection_id uuid NOT NULL REFERENCES inspections(id),
  clause        text NOT NULL DEFAULT '' CHECK (length(clause) <= 120),
  severity      text NOT NULL DEFAULT 'minor' CHECK (severity IN ('observation','minor','major','critical')),
  description   text NOT NULL CHECK (length(description) BETWEEN 1 AND 2000),
  due_date      date,
  corrective_id uuid REFERENCES activities(id),
  closed        boolean NOT NULL DEFAULT false,
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  device_time   timestamptz,
  deleted_at    timestamptz
);
CREATE TRIGGER inspection_findings_updated BEFORE UPDATE ON inspection_findings FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX inspection_findings_list ON inspection_findings(org_id, inspection_id, created_at DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN inspection_findings.description IS 'pii=free_text(T1) basis=contract retention=org+grace';

-- (2) Tasks created or (re)assigned while the assignee is away go to that absence's cover person (TODO 29).
-- Covers every writer (API, schedules job, maintenance job). Skipped when the row is already covered or is
-- being given back (OLD.cover_absence_id set), so giveBack/absenceAfter keep working as before.
CREATE FUNCTION activities_cover() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE ab record;
BEGIN
  IF NEW.assignee_id IS NULL OR NEW.cover_absence_id IS NOT NULL OR NEW.due_at IS NULL
     OR NEW.deleted_at IS NOT NULL OR NEW.status NOT IN ('todo','in_progress','blocked') THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'UPDATE' THEN
    IF OLD.cover_absence_id IS NOT NULL OR (NEW.assignee_id IS NOT DISTINCT FROM OLD.assignee_id
       AND NEW.due_at IS NOT DISTINCT FROM OLD.due_at) THEN
      RETURN NEW;
    END IF;
  END IF;
  SELECT a.id, a.cover_user_id INTO ab FROM absences a
  WHERE a.org_id = NEW.org_id AND a.user_id = NEW.assignee_id AND a.deleted_at IS NULL AND a.cover_user_id IS NOT NULL
    AND (NEW.due_at AT TIME ZONE org_tz(NEW.org_id))::date BETWEEN a.from_date AND a.to_date
  ORDER BY a.from_date LIMIT 1;
  IF FOUND THEN
    NEW.covered_user_id := NEW.assignee_id;
    NEW.assignee_id := ab.cover_user_id;
    NEW.cover_absence_id := ab.id;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER activities_cover BEFORE INSERT OR UPDATE OF assignee_id, due_at ON activities
  FOR EACH ROW EXECUTE FUNCTION activities_cover();
