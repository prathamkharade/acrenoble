-- 0006: field workers tick their own tasks done (RULES §4: task status daily). The template gains activities.edit
-- (perm.Templates); existing "Field worker" roles get it too. Pre-launch, so no owner-customised roles exist yet.
-- visibility=assigned keeps it to the worker's own rows; reassigning still needs tasks_assign.edit.
UPDATE roles SET permissions = array_append(permissions, 'activities.edit'), version = version + 1
WHERE name = 'Field worker' AND NOT is_owner AND NOT ('activities.edit' = ANY(permissions));
