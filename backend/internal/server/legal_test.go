package server

// Legal pages: /privacy.html and /terms.html are rendered by the API with the operator details staff keep under
// Admin → Legal pages. Blanks show as FILL-IN; values are HTML-escaped; support reads, only super_admin edits;
// farm users get 403; edits are version-checked and validated.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"app/internal/platform/secure"
)

func TestLegalPages(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	page := func(path string) (int, string, string) {
		t.Helper()
		hit(app, "GET", path)
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
	}

	// ---- nothing filled yet: every blank is a FILL-IN marker, the page is still served
	st, ct, body := page("/privacy.html")
	require.Equal(t, http.StatusOK, st)
	require.Contains(t, ct, "text/html")
	require.Contains(t, body, `<span class="fill">FILL-IN: Grievance`[:len(`<span class="fill">FILL-IN: `)])
	require.Contains(t, body, "FILL-IN: legal name of the operator")
	require.NotContains(t, body, "{{")
	st, _, short := page("/privacy")
	require.Equal(t, http.StatusOK, st)
	require.Equal(t, body, short, "/privacy is the same page")
	_, _, terms := page("/terms")
	require.Contains(t, terms, "FILL-IN: city")

	got := func() map[string]any {
		st, out := call(t, app, "GET", "/v1/admin/legal", admin, nil)
		require.Equal(t, http.StatusOK, st, out)
		return out
	}
	s := got()
	require.Len(t, s["missing"], 12)
	require.Len(t, s["fields"], 12)

	// ---- fill some: they appear on both pages, escaped
	st, out := call(t, app, "PUT", "/v1/admin/legal", admin, map[string]any{"version": s["version"], "values": map[string]any{
		"operator_name": "Acre <b>Noble</b> & Co LLP", "operator_address": "12 MG Road, Pune 411001",
		"privacy_email": "privacy@acrenoble.in", "jurisdiction_city": "Pune"}})
	require.Equal(t, http.StatusOK, st, out)
	require.Len(t, out["missing"], 8)
	_, _, body = page("/privacy.html")
	require.Contains(t, body, "Acre &lt;b&gt;Noble&lt;/b&gt; &amp; Co LLP")
	require.Contains(t, body, "privacy@acrenoble.in")
	require.NotContains(t, body, "FILL-IN: legal name of the operator")
	require.Contains(t, body, "FILL-IN: provider name", "still blank")
	_, _, terms = page("/terms.html")
	require.Contains(t, terms, "courts at Pune")
	require.Contains(t, terms, "12 MG Road, Pune 411001")

	// ---- stale version → 409 with the current values; unknown key / bad email / too long → 422
	st, out = call(t, app, "PUT", "/v1/admin/legal", admin, map[string]any{"version": s["version"], "values": map[string]any{"liability_cap": "₹5,000"}})
	require.Equal(t, http.StatusConflict, st, out)
	cur := got()
	st, out = call(t, app, "PUT", "/v1/admin/legal", admin, map[string]any{"version": cur["version"],
		"values": map[string]any{"nope": "x", "support_email": "not-an-email", "liability_cap": string(make([]byte, 101))}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	f := out["error"].(map[string]any)["fields"].(map[string]any)
	require.Equal(t, "unknown", f["nope"])
	require.Equal(t, "invalid", f["support_email"])
	require.Equal(t, "too_long", f["liability_cap"])
	// clearing a value brings its FILL-IN back
	st, out = call(t, app, "PUT", "/v1/admin/legal", admin, map[string]any{"version": cur["version"], "values": map[string]any{"jurisdiction_city": nil}})
	require.Equal(t, http.StatusOK, st, out)
	_, _, terms = page("/terms.html")
	require.Contains(t, terms, "FILL-IN: city")

	// ---- the change is audited by key, never by value
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='legal.changed' AND meta::text NOT LIKE '%Pune%'`).Scan(&n))
	require.Equal(t, 2, n)

	// ---- support reads but cannot edit; a farm owner gets neither
	hash, _ := secure.HashPassword("support-password-123")
	secret := secure.NewTOTPSecret()
	enc, _ := d.Keys.Encrypt([]byte(secret))
	_, err := d.DB.Exec(ctx, `INSERT INTO users(username, name, password_hash, platform_role, totp_secret_enc)
		VALUES ('support1','Support',$1,'support',$2)`, hash, enc)
	require.NoError(t, err)
	sup := adminLogin(t, app, "support1", "support-password-123", secret)
	st, _ = call(t, app, "GET", "/v1/admin/legal", sup, nil)
	require.Equal(t, http.StatusOK, st)
	st, _ = call(t, app, "PUT", "/v1/admin/legal", sup, map[string]any{"version": 1, "values": map[string]any{"liability_cap": "1"}})
	require.Equal(t, http.StatusForbidden, st)
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, o := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "legalfarm", "name": "Legal farm",
		"country_code": "IN", "region_id": state, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, o)
	ow := o["owner"].(map[string]any)
	owner := signInFirstTime(t, app, ow["username"].(string), ow["temporary_password"].(string))
	st, _ = call(t, app, "GET", "/v1/admin/legal", owner, nil)
	require.Equal(t, http.StatusForbidden, st)
}
