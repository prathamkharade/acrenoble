package server

// TODO 10: plan expiry (14-day grace with a banner, then read-only: writes → 402 plan_expired; reads and export
// keep working; sensor ingest refused) and the storage limit (plans.storage_mb over every member's media).

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/media"
	"app/internal/platform/refs"
	"app/internal/sensors"
	"app/migrations"
)

func TestPlanExpiryAndStorage(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var region string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&region))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "planfarm", "name": "Plan farm", "country_code": "IN",
		"region_id": region, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	a := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code='planfarm'`)
	require.NoError(t, err)
	st, out = call(t, app, "POST", "/v1/farms", a, map[string]any{"name": "Home"})
	require.Equal(t, http.StatusCreated, st, out)
	var model string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM sensor_models WHERE code='tank_level_ultrasonic'`).Scan(&model))
	st, dev := call(t, app, "POST", "/v1/devices", a, map[string]any{"model_id": model, "ext_id": "c000000000000001", "name": "Tank"})
	require.Equal(t, http.StatusCreated, st, dev)
	tok := dev["token"].(string)
	ingest := func() int {
		st, _ := call(t, app, "POST", "/v1/ingest", tok, map[string]any{"readings": []any{map[string]any{"values": map[string]any{"level": 100}}}})
		return st
	}
	access := func() map[string]any {
		st, out := call(t, app, "GET", "/v1/org/access", a, nil)
		require.Equal(t, http.StatusOK, st)
		return out
	}
	expire := func(sql string) {
		_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_expires_at=`+sql+` WHERE code='planfarm'`)
		require.NoError(t, err)
	}

	require.Equal(t, "ok", access()["plan_state"])

	// expired 3 days ago: grace — banner state, everything still works
	expire(`now() - interval '3 days'`)
	require.Equal(t, "grace", access()["plan_state"])
	st, out = call(t, app, "POST", "/v1/farms", a, map[string]any{"name": "Second"})
	require.Equal(t, http.StatusCreated, st, out)
	require.Equal(t, http.StatusAccepted, ingest())

	// past the 14-day grace: read-only
	expire(`now() - interval '15 days'`)
	require.Equal(t, "expired", access()["plan_state"])
	st, out = call(t, app, "POST", "/v1/farms", a, map[string]any{"name": "Third"})
	require.Equal(t, http.StatusPaymentRequired, st)
	require.Equal(t, "plan_expired", errCode(out))
	st, _ = call(t, app, "PATCH", "/v1/farms/"+uuid.NewString(), a, map[string]any{"name": "x", "version": 1})
	require.Equal(t, http.StatusPaymentRequired, st)
	st, out = call(t, app, "GET", "/v1/farms", a, nil)
	require.Equal(t, http.StatusOK, st, "reads keep working")
	require.Len(t, out["items"], 2)
	st, _ = call(t, app, "GET", "/v1/export/farms", a, nil)
	require.NotEqual(t, http.StatusPaymentRequired, st, "export keeps working")
	require.Equal(t, http.StatusPaymentRequired, ingest(), "sensors stop writing")

	// an admin extends the plan: writable again
	var orgID string
	var version int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text, version FROM orgs WHERE code='planfarm'`).Scan(&orgID, &version))
	st, out = call(t, app, "PATCH", "/v1/admin/orgs/"+orgID, admin, map[string]any{"plan_expires_at": "2099-01-01T00:00:00Z", "version": version})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "ok", access()["plan_state"])
	st, _ = call(t, app, "POST", "/v1/farms", a, map[string]any{"name": "Third"})
	require.Equal(t, http.StatusCreated, st)

	// ---- per-org ingest limit is shared by every API instance (TODO 30): a counter another instance filled
	require.Equal(t, http.StatusAccepted, ingest())
	_, err = d.DB.Exec(ctx, `UPDATE ingest_counters SET n=$2 WHERE org_id=$1::uuid AND minute=date_trunc('minute', now())`, orgID, sensors.IngestPerMinute)
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, ingest())
	_, err = d.DB.Exec(ctx, `DELETE FROM ingest_counters`)
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, ingest())

	// ---- storage: plans.storage_mb over every member's media
	var owner uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM users WHERE username=$1`, o["username"]).Scan(&owner))
	_, err = d.DB.Exec(ctx, `UPDATE plans SET storage_mb=1 WHERE code='large'`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = d.DB.Exec(ctx, `UPDATE plans SET storage_mb=NULL WHERE code='large'`) })
	over, err := media.OrgStorageExceeded(ctx, d.DB, owner, 600_000)
	require.NoError(t, err)
	require.False(t, over)
	_, err = d.DB.Exec(ctx, `INSERT INTO media(owner_id, kind, original_name, content_type, size_bytes, stored_bytes, storage_key, status)
		VALUES ($1,'image','a.jpg','image/jpeg',700000,300000,'k1','ready'), ($1,'image','b.jpg','image/jpeg',900000,0,'k2','failed')`, owner)
	require.NoError(t, err)
	over, err = media.OrgStorageExceeded(ctx, d.DB, owner, 400_000)
	require.NoError(t, err)
	require.True(t, over, "700 kB used + 400 kB > 1 MiB (failed uploads do not count)")
	over, err = media.OrgStorageExceeded(ctx, d.DB, owner, 300_000)
	require.NoError(t, err)
	require.False(t, over)
	var adminID uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM users WHERE username='rootadmin'`).Scan(&adminID))
	over, err = media.OrgStorageExceeded(ctx, d.DB, adminID, 1<<40)
	require.NoError(t, err)
	require.False(t, over, "no org: no org limit")
}

// TODO 11/29: migration 0016 gives roles seeded before a module existed that module's template codes, but keeps an
// owner's choice when the role already has any code of the module.
func TestLateRoleCodesMigration(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var region string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&region))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "oldfarm", "name": "Old farm", "country_code": "IN",
		"region_id": region, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	// simulate an org enrolled before catalog/compliance/automation: strip them; Supervisor keeps one chosen code
	_, err := d.DB.Exec(ctx, `UPDATE roles r SET permissions = ARRAY(SELECT p FROM unnest(r.permissions) p
		WHERE p NOT LIKE 'catalog.%' AND p NOT LIKE 'compliance.%' AND p NOT LIKE 'automation.%')
		FROM orgs o WHERE o.id=r.org_id AND o.code='oldfarm'`)
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `UPDATE roles r SET permissions = permissions || '{compliance.view}' FROM orgs o
		WHERE o.id=r.org_id AND o.code='oldfarm' AND r.name='Supervisor'`)
	require.NoError(t, err)
	sql, err := migrations.FS.ReadFile("0016_role_codes.sql")
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, string(sql))
	require.NoError(t, err)
	codes := func(role string) []string {
		var c []string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT r.permissions FROM roles r JOIN orgs o ON o.id=r.org_id WHERE o.code='oldfarm' AND r.name=$1`, role).Scan(&c))
		return c
	}
	require.Subset(t, codes("Manager"), []string{"automation.create", "catalog.view", "compliance.export"})
	require.Contains(t, codes("Viewer"), "automation.view")
	sup := codes("Supervisor")
	require.Contains(t, sup, "catalog.create")
	require.Contains(t, sup, "compliance.view")
	require.NotContains(t, sup, "compliance.edit", "the owner's compliance choice is kept")
	require.NotContains(t, codes("Field worker"), "automation.view")
}

// TODO 25: a lookup merge re-points people.skills (uuid[]) and drops the duplicate when a person had both values.
func TestSkillsRepoint(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var region string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&region))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "skillfarm", "name": "Skill farm", "country_code": "IN",
		"region_id": region, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	a := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	skill := func(code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key='skill' AND code=$1`, code).Scan(&id))
		return id
	}
	pruning, grafting, spraying := skill("pruning"), skill("grafting"), skill("spraying")
	st, both := call(t, app, "POST", "/v1/people", a, map[string]any{"name": "Both", "type": "daily", "skills": []string{pruning, grafting}})
	require.Equal(t, http.StatusCreated, st, both)
	st, one := call(t, app, "POST", "/v1/people", a, map[string]any{"name": "One", "type": "daily", "skills": []string{pruning, spraying}})
	require.Equal(t, http.StatusCreated, st, one)
	_, err := refs.Repoint(ctx, d.DB, refs.Lookup, uuid.MustParse(pruning), uuid.MustParse(grafting))
	require.NoError(t, err)
	skills := func(id any) []string {
		var s []string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT skills::text[] FROM people WHERE id=$1`, id).Scan(&s))
		return s
	}
	require.Equal(t, []string{grafting}, skills(both["id"]), "duplicate dropped")
	require.Equal(t, []string{grafting, spraying}, skills(one["id"]), "order kept")
}
