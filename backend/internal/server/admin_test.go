package server

// M1 e2e: a farmer adds a pesticide → visible only to its org → admin approves →
// a second org sees it; renaming a lookup value shows up in old records; merges
// re-point references; plan member limit; org display settings.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/platform/refs"
	"app/internal/platform/secure"
)

func adminLogin(t *testing.T, app *fiber.App, username, password, secret string) string {
	t.Helper()
	code, err := secure.TOTPCode(secret, time.Now().Unix()/30)
	require.NoError(t, err)
	st, tok := call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": username, "password": password, "totp_code": code})
	require.Equal(t, http.StatusOK, st, tok)
	return tok["access_token"].(string)
}

func ids(list map[string]any) map[string]bool {
	out := map[string]bool{}
	items, _ := list["items"].([]any)
	for _, it := range items {
		out[it.(map[string]any)["id"].(string)] = true
	}
	return out
}

func TestAdminCatalogFlow(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))

	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	enrol := func(code string) string {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
			"code": code, "name": "Farm " + code, "country_code": "IN", "region_id": state,
			"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		o := out["owner"].(map[string]any)
		return signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	}
	a, b := enrol("alphafarm"), enrol("betafarm")

	// ---- catalogue: private → pending → approved
	st, item := call(t, app, "POST", "/v1/catalog", a, map[string]any{"kind": "pesticide", "name": "Neem Shield 1500ppm",
		"attrs": map[string]any{"active_ingredient": "Azadirachtin", "phi_days": 3, "bogus": 1}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "unknown", item["error"].(map[string]any)["fields"].(map[string]any)["attrs.bogus"])
	st, item = call(t, app, "POST", "/v1/catalog", a, map[string]any{"kind": "pesticide", "name": "Neem Shield 1500ppm",
		"attrs": map[string]any{"active_ingredient": "Azadirachtin", "phi_days": 3}, "reg_status": "registered"})
	require.Equal(t, http.StatusCreated, st, item)
	require.Equal(t, "pending", item["status"])
	require.Equal(t, "unknown", item["reg_status"], "farmers cannot self-certify registration")
	pid := item["id"].(string)

	st, list := call(t, app, "GET", "/v1/catalog?filter[kind]=pesticide&q=neem", a, nil)
	require.Equal(t, http.StatusOK, st, list)
	require.True(t, ids(list)[pid], "own org sees its pending item at once")
	_, list = call(t, app, "GET", "/v1/catalog?filter[kind]=pesticide", b, nil)
	require.False(t, ids(list)[pid], "other orgs do not see it before approval")
	st, _ = call(t, app, "GET", "/v1/catalog/"+pid, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	for _, it := range list["items"].([]any) {
		require.NotEqual(t, "Endosulfan", it.(map[string]any)["name"], "banned products are not offered")
	}

	st, queue := call(t, app, "GET", "/v1/admin/catalog?filter[status]=pending", admin, nil)
	require.Equal(t, http.StatusOK, st)
	require.True(t, ids(queue)[pid])
	st, item = call(t, app, "POST", "/v1/admin/catalog/"+pid+"/approve", admin, nil)
	require.Equal(t, http.StatusOK, st, item)
	require.Equal(t, "approved", item["status"])
	_, list = call(t, app, "GET", "/v1/catalog?filter[kind]=pesticide", b, nil)
	require.True(t, ids(list)[pid], "approved item is visible to every org")
	require.Nil(t, list["items"].([]any)[0].(map[string]any)["origin_org_id"], "origin org stays hidden from other orgs")

	// ---- duplicate merge re-points references (crop → variety parent)
	st, dup := call(t, app, "POST", "/v1/catalog", b, map[string]any{"kind": "crop", "name": "Tamatar"})
	require.Equal(t, http.StatusCreated, st, dup)
	st, variety := call(t, app, "POST", "/v1/catalog", b, map[string]any{"kind": "variety", "name": "Desi red", "parent_id": dup["id"]})
	require.Equal(t, http.StatusCreated, st, variety)
	var tomato string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE name='Tomato'`).Scan(&tomato))
	st, merged := call(t, app, "POST", "/v1/admin/catalog/"+dup["id"].(string)+"/merge", admin, map[string]any{"into": pid})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "merge_kind_mismatch", errCode(merged))
	st, merged = call(t, app, "POST", "/v1/admin/catalog/"+dup["id"].(string)+"/merge", admin, map[string]any{"into": tomato})
	require.Equal(t, http.StatusOK, st, merged)
	require.Equal(t, "merged", merged["status"])
	_, err := refs.Repoint(ctx, d.DB, refs.Catalog, uuid.MustParse(dup["id"].(string)), uuid.MustParse(tomato)) // what the job runs
	require.NoError(t, err)
	_, v := call(t, app, "GET", "/v1/catalog/"+variety["id"].(string), b, nil)
	require.Equal(t, tomato, v["parent_id"])

	// catalog_editor role: catalogue yes, farms no
	createEditor := func() string {
		hash, _ := secure.HashPassword("editor-password-123")
		secret := secure.NewTOTPSecret()
		enc, _ := d.Keys.Encrypt([]byte(secret))
		_, err := d.DB.Exec(ctx, `INSERT INTO users(username, name, password_hash, platform_role, totp_secret_enc)
			VALUES ('editor1','Editor',$1,'catalog_editor',$2)`, hash, enc)
		require.NoError(t, err)
		return adminLogin(t, app, "editor1", "editor-password-123", secret)
	}
	ed := createEditor()
	st, _ = call(t, app, "GET", "/v1/admin/catalog", ed, nil)
	require.Equal(t, http.StatusOK, st)
	st, _ = call(t, app, "GET", "/v1/admin/orgs", ed, nil)
	require.Equal(t, http.StatusForbidden, st)
	st, _ = call(t, app, "GET", "/v1/admin/catalog", a, nil)
	require.Equal(t, http.StatusForbidden, st, "farm owners are not catalogue editors")

	// ---- lookups: rename shows in old records, merge re-points
	// a real referencing column (TODO 9): fields.soil_type
	var clay, loam string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key='soil_type' AND code='clay'`).Scan(&clay))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key='soil_type' AND code='loam'`).Scan(&loam))
	st, farm := call(t, app, "POST", "/v1/farms", a, map[string]any{"name": "Lookup farm"})
	require.Equal(t, http.StatusCreated, st, farm)
	st, block := call(t, app, "POST", "/v1/blocks", a, map[string]any{"farm_id": farm["id"], "name": "B"})
	require.Equal(t, http.StatusCreated, st, block)
	st, field := call(t, app, "POST", "/v1/fields", a, map[string]any{"block_id": block["id"], "name": "Clay field", "soil_type": clay})
	require.Equal(t, http.StatusCreated, st, field)

	st, val := call(t, app, "PATCH", "/v1/admin/lookup-values/"+clay, ed, map[string]any{"labels": map[string]string{"en": "Heavy clay", "hi": "भारी चिकनी"}})
	require.Equal(t, http.StatusOK, st, val)
	var label string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT v.labels->>'en' FROM fields r JOIN lookup_values v ON v.id=r.soil_type WHERE r.id=$1`, field["id"]).Scan(&label))
	require.Equal(t, "Heavy clay", label, "old records show the new label")
	_, lv := call(t, app, "GET", "/v1/ref/lookups/soil_type", a, nil)
	found := false
	for _, it := range lv["items"].([]any) {
		if it.(map[string]any)["id"] == clay {
			found = it.(map[string]any)["labels"].(map[string]any)["en"] == "Heavy clay"
		}
	}
	require.True(t, found)

	st, val = call(t, app, "POST", "/v1/admin/lookups/soil_type/values", ed, map[string]any{"code": "clay-loam", "labels": map[string]string{"en": "Clay loam"}})
	require.Equal(t, http.StatusCreated, st, val)
	st, val = call(t, app, "POST", "/v1/admin/lookup-values/"+clay+"/merge", ed, map[string]any{"into": loam})
	require.Equal(t, http.StatusOK, st, val)
	require.Equal(t, loam, val["merged_into"])
	var jobs int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind=$1`, refs.JobRepoint).Scan(&jobs))
	require.Equal(t, 2, jobs, "catalogue merge + lookup merge each queue a re-point job")
	n, err := refs.Repoint(ctx, d.DB, refs.Lookup, uuid.MustParse(clay), uuid.MustParse(loam))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	st, field = call(t, app, "GET", "/v1/fields/"+field["id"].(string), a, nil)
	require.Equal(t, http.StatusOK, st)
	require.Equal(t, loam, field["soil_type"], "merge re-points the field")

	// ---- plans: member limit
	st, plans := call(t, app, "GET", "/v1/admin/plans", admin, nil)
	require.Equal(t, http.StatusOK, st)
	require.GreaterOrEqual(t, len(plans["items"].([]any)), 3)
	_, roles := call(t, app, "GET", "/v1/org/roles", a, nil)
	roleID := roles["items"].([]any)[1].(map[string]any)["id"].(string)
	for i, login := range []string{"m1", "m2", "m3"} {
		st, out := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": login, "login": login, "role_id": roleID, "age_confirmed": true})
		if i < 2 {
			require.Equal(t, http.StatusCreated, st, out)
		} else {
			require.Equal(t, http.StatusUnprocessableEntity, st, out)
			require.Equal(t, "plan_limit_reached", errCode(out), "free plan allows 3 members")
		}
	}

	// ---- country formatting + org overrides
	st, info := call(t, app, "GET", "/v1/org", a, nil)
	require.Equal(t, http.StatusOK, st, info)
	f := info["format"].(map[string]any)
	require.Equal(t, "INR", f["currency"])
	require.Equal(t, "dd/MM/yyyy", f["date_format"])
	require.Equal(t, "acre", f["area_unit"])
	st, info = call(t, app, "PATCH", "/v1/org/settings", a, map[string]any{"version": info["version"],
		"overrides": map[string]any{"area_unit": "guntha", "time_format": 24}})
	require.Equal(t, http.StatusOK, st, info)
	require.Equal(t, "guntha", info["format"].(map[string]any)["area_unit"])
	require.EqualValues(t, 24, info["format"].(map[string]any)["time_format"])
	st, out := call(t, app, "PATCH", "/v1/org/settings", a, map[string]any{"version": info["version"], "overrides": map[string]any{"area_unit": "furlong"}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "PATCH", "/v1/admin/countries/IN", ed, map[string]any{"date_format": "dd-MM-yyyy"})
	require.Equal(t, http.StatusOK, st, out)
	_, info = call(t, app, "GET", "/v1/org", b, nil)
	require.Equal(t, "dd-MM-yyyy", info["format"].(map[string]any)["date_format"], "country settings apply to its orgs")
}
