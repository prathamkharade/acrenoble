-- 0016: roles seeded before a module existed get that module's template codes (TODO 11, 29 and M10b
-- automation). Only roles still named like a template, not the owner, and only when the role has no code of
-- that module at all (an owner who changed the module's codes keeps their choice). Bumps version so cached
-- permission sets reload.
WITH late(name, module, codes) AS (VALUES
  ('Partner','catalog','{catalog.view,catalog.create}'::text[]),
  ('Partner','compliance','{compliance.view,compliance.create,compliance.edit,compliance.delete,compliance.export}'),
  ('Partner','automation','{automation.view,automation.create,automation.edit,automation.delete}'),
  ('Manager','catalog','{catalog.view,catalog.create}'),
  ('Manager','compliance','{compliance.view,compliance.create,compliance.edit,compliance.delete,compliance.export}'),
  ('Manager','automation','{automation.view,automation.create,automation.edit,automation.delete}'),
  ('Supervisor','catalog','{catalog.view,catalog.create}'),
  ('Supervisor','compliance','{compliance.view,compliance.create,compliance.edit}'),
  ('Field worker','catalog','{catalog.view}'),
  ('Accountant','catalog','{catalog.view}'),
  ('Storekeeper','catalog','{catalog.view,catalog.create}'),
  ('Viewer','catalog','{catalog.view}'),
  ('Viewer','compliance','{compliance.view}'),
  ('Viewer','automation','{automation.view}')
), add AS (
  SELECT r.id, array_agg(DISTINCT c) AS codes
  FROM roles r JOIN late l ON l.name = r.name, unnest(l.codes) c
  WHERE NOT r.is_owner
    AND NOT EXISTS (SELECT 1 FROM unnest(r.permissions) p WHERE p LIKE l.module || '.%')
  GROUP BY r.id
)
UPDATE roles r SET permissions = (SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(r.permissions || add.codes) x),
  version = r.version + 1
FROM add WHERE add.id = r.id;
