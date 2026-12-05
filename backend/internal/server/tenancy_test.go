package server

// M0 e2e: admin enrols an org → owner forced password change → owner creates a role
// without money/member rights → member is denied; another org's ids answer 404.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"

	"app/internal/platform/kit"
	"app/internal/platform/secure"
)

func createTestAdmin(t *testing.T, d *kit.Deps, username, password string) string {
	t.Helper()
	hash, err := secure.HashPassword(password)
	require.NoError(t, err)
	secret := secure.NewTOTPSecret()
	enc, err := d.Keys.Encrypt([]byte(secret))
	require.NoError(t, err)
	_, err = d.DB.Exec(context.Background(), `INSERT INTO users(username, name, password_hash, platform_role, totp_secret_enc)
		VALUES ($1,$2,$3,'super_admin',$4)`, username, username, hash, enc)
	require.NoError(t, err)
	return secret
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

// signInFirstTime logs in with a temporary password and replaces it.
func signInFirstTime(t *testing.T, app *fiber.App, username, temp string) string {
	t.Helper()
	st, tok := call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": username, "password": temp})
	require.Equal(t, http.StatusOK, st)
	require.Equal(t, true, tok["user"].(map[string]any)["must_change_password"])
	access := tok["access_token"].(string)

	st, body := call(t, app, "GET", "/v1/org/roles", access, nil)
	require.Equal(t, http.StatusForbidden, st)
	require.Equal(t, "password_change_required", errCode(body))

	st, _ = call(t, app, "POST", "/v1/auth/password/change", access, map[string]any{
		"current_password": temp, "new_password": "a-new-strong-password"})
	require.Equal(t, http.StatusNoContent, st)
	return access
}

func TestTenancyFlow(t *testing.T) {
	app, d := setup(t)
	secret := createTestAdmin(t, d, "rootadmin", "admin-password-123")

	// platform admin: password alone is not enough
	st, body := call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": "rootadmin", "password": "admin-password-123"})
	require.Equal(t, http.StatusUnauthorized, st)
	require.Equal(t, "totp_required", errCode(body))
	code, err := secure.TOTPCode(secret, time.Now().Unix()/30)
	require.NoError(t, err)
	st, tok := call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": "rootadmin", "password": "admin-password-123", "totp_code": code})
	require.Equal(t, http.StatusOK, st)
	admin := tok["access_token"].(string)
	st, _ = call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": "rootadmin", "password": "admin-password-123", "totp_code": code})
	require.Equal(t, http.StatusUnauthorized, st, "a TOTP code must not be accepted twice")

	// reference data
	st, regions := call(t, app, "GET", "/v1/ref/regions?country=IN&level=state", admin, nil)
	require.Equal(t, http.StatusOK, st)
	var state string
	for _, r := range regions["items"].([]any) {
		if r.(map[string]any)["code"] == "IN-MH" {
			state = r.(map[string]any)["id"].(string)
		}
	}
	require.NotEmpty(t, state)

	enrol := func(code, login string) (string, string, string) {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
			"code": code, "name": "Test farm " + code, "country_code": "IN", "region_id": state,
			"owner": map[string]any{"name": "Owner " + code, "login": login}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		owner := out["owner"].(map[string]any)
		return owner["username"].(string), owner["temporary_password"].(string), owner["id"].(string)
	}
	ownerA, tempA, ownerAID := enrol("greenacre", "asha")
	require.Equal(t, "greenacre.asha", ownerA)
	st, _ = call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
		"code": "greenacre", "name": "dup", "country_code": "IN", "region_id": state,
		"owner": map[string]any{"name": "x", "login": "x1"}, "age_confirmed": true})
	require.Equal(t, http.StatusConflict, st)

	// owner: forced password change, then full access
	a := signInFirstTime(t, app, ownerA, tempA)
	st, roles := call(t, app, "GET", "/v1/org/roles", a, nil)
	require.Equal(t, http.StatusOK, st)
	require.Len(t, roles["items"], 8)
	var ownerRoleID string
	for _, r := range roles["items"].([]any) {
		if r.(map[string]any)["is_owner"] == true {
			ownerRoleID = r.(map[string]any)["id"].(string)
		}
	}
	st, body = call(t, app, "PATCH", "/v1/org/roles/"+ownerRoleID, a, map[string]any{"name": "Boss", "version": 1})
	require.Equal(t, http.StatusForbidden, st)
	require.Equal(t, "owner_role_locked", errCode(body))
	st, body = call(t, app, "POST", "/v1/org/roles", a, map[string]any{"name": "Helper", "permissions": []string{"money.view"}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "unknown_permission", errCode(body))

	// role without money or member rights
	st, role := call(t, app, "POST", "/v1/org/roles", a, map[string]any{
		"name": "Helper", "permissions": []string{"crops.view", "activities.view", "activities.create"}, "see_money": false})
	require.Equal(t, http.StatusCreated, st)
	roleID := role["id"].(string)

	st, mem := call(t, app, "POST", "/v1/org/members", a, map[string]any{
		"name": "Ravi", "login": "ravi", "role_id": roleID, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, mem)
	require.Equal(t, "greenacre.ravi", mem["member"].(map[string]any)["username"])
	st, body = call(t, app, "POST", "/v1/org/members", a, map[string]any{
		"name": "Ravi 2", "login": "ravi", "role_id": roleID, "age_confirmed": true})
	require.Equal(t, http.StatusConflict, st)
	require.Equal(t, "username_taken", errCode(body))

	// member: permissions enforced server-side
	r := signInFirstTime(t, app, "greenacre.ravi", mem["temporary_password"].(string))
	st, acc := call(t, app, "GET", "/v1/org/access", r, nil)
	require.Equal(t, http.StatusOK, st)
	require.Equal(t, false, acc["see_money"])
	require.ElementsMatch(t, []any{"activities.create", "activities.view", "crops.view"}, acc["permissions"])
	st, _ = call(t, app, "GET", "/v1/org/members", r, nil)
	require.Equal(t, http.StatusNotFound, st, "module without .view must not exist for the member")
	st, body = call(t, app, "POST", "/v1/org/roles", r, map[string]any{"name": "Sneaky", "permissions": []string{}})
	require.Equal(t, http.StatusForbidden, st)
	require.Equal(t, "permission_denied", errCode(body))
	st, _ = call(t, app, "GET", "/v1/admin/orgs", r, nil)
	require.Equal(t, http.StatusForbidden, st, "members are not platform admins")

	// second org: the first org's ids are invisible
	ownerB, tempB, _ := enrol("bluefield", "vikram")
	b := signInFirstTime(t, app, ownerB, tempB)
	for _, path := range []string{"/v1/org/members/" + ownerAID, "/v1/org/roles/" + roleID} {
		st, _ = call(t, app, "GET", path, b, nil)
		require.Equal(t, http.StatusNotFound, st, path)
	}
	st, _ = call(t, app, "PATCH", "/v1/org/roles/"+roleID, b, map[string]any{"name": "x", "version": 1})
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "POST", "/v1/org/members/"+ownerAID+"/reset-password", b, nil)
	require.Equal(t, http.StatusNotFound, st)

	// owner A cannot remove the last owner (themselves) and history is recorded
	st, body = call(t, app, "DELETE", "/v1/org/members/"+ownerAID, a, nil)
	require.Equal(t, http.StatusForbidden, st)
	require.Equal(t, "cannot_change_self", errCode(body))
	var n int
	require.NoError(t, d.DB.QueryRow(context.Background(), `SELECT count(*) FROM record_history WHERE entity='memberships'`).Scan(&n))
	require.GreaterOrEqual(t, n, 1)
}
