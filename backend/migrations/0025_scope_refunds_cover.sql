-- 0025: M10c-B11 scope, refunds, cover pushes.
-- (1) A worker's farm: scoped members (perm scope) see only people of their farms, their attendance and the
--     complaints on sales of their farms' lots. NULL = org-wide (hidden from scoped members).
ALTER TABLE people ADD COLUMN farm_id uuid REFERENCES farms(id);
CREATE INDEX people_farm ON people(org_id, farm_id) WHERE deleted_at IS NULL;
COMMENT ON COLUMN people.farm_id IS 'pii=employment(workplace) basis=contract retention=org+grace';

-- (2) A return's credit past what the buyer still owes is paid back: the refund is an outgoing payment that
--     points at its return (locked: it changes only with the return).
ALTER TABLE sale_returns ADD COLUMN refund numeric NOT NULL DEFAULT 0 CHECK (refund >= 0);
ALTER TABLE payments ADD COLUMN sale_return_id uuid REFERENCES sale_returns(id);
CREATE UNIQUE INDEX payments_sale_return ON payments(sale_return_id) WHERE sale_return_id IS NOT NULL;

-- (3) A task created or re-assigned into an absence (activities_cover, 0022) bumps the absence's `reassigned`
--     count and tells the cover person by push (one queued push per absence at a time; no names in it).
CREATE OR REPLACE FUNCTION activities_cover() RETURNS trigger LANGUAGE plpgsql AS $$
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
  SELECT a.id, a.cover_user_id, a.from_date, a.to_date INTO ab FROM absences a
  WHERE a.org_id = NEW.org_id AND a.user_id = NEW.assignee_id AND a.deleted_at IS NULL AND a.cover_user_id IS NOT NULL
    AND (NEW.due_at AT TIME ZONE org_tz(NEW.org_id))::date BETWEEN a.from_date AND a.to_date
  ORDER BY a.from_date LIMIT 1;
  IF FOUND THEN
    NEW.covered_user_id := NEW.assignee_id;
    NEW.assignee_id := ab.cover_user_id;
    NEW.cover_absence_id := ab.id;
    UPDATE absences SET reassigned = reassigned + 1 WHERE id = ab.id;
    IF EXISTS (SELECT 1 FROM push_devices WHERE user_id = ab.cover_user_id)
       AND NOT EXISTS (SELECT 1 FROM jobs WHERE kind = 'push.send' AND status = 'queued'
                       AND payload->'msg'->'data'->>'absence_id' = ab.id::text) THEN
      INSERT INTO jobs(kind, payload, max_attempts) VALUES ('push.send', jsonb_build_object(
        'org', NEW.org_id, 'users', jsonb_build_array(ab.cover_user_id), 'kind', 'tasks',
        'msg', jsonb_build_object('title', 'Task moved to you',
          'body', 'A new task while a teammate is away (' || ab.from_date || ' to ' || ab.to_date || ')',
          'data', jsonb_build_object('type', 'cover', 'absence_id', ab.id::text))), 1);
    END IF;
  END IF;
  RETURN NEW;
END $$;
