package server

// Admin → Farms → Demo farm: status for super_admin and support, reset for super_admin only, refused while
// DEMO_ENABLED=false or while another reset holds the lock; a reset rebuilds the org and is audited.

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"app/internal/platform/secure"
)

func TestDemoAdminReset(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	d.Cfg.DemoPassword = "demo-password-for-tests"
	root := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))

	hash, err := secure.HashPassword("support-password-123")
	require.NoError(t, err)
	secret := secure.NewTOTPSecret()
	enc, err := d.Keys.Encrypt([]byte(secret))
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `INSERT INTO users(username, name, password_hash, platform_role, totp_secret_enc)
		VALUES ('helpdesk','helpdesk',$1,'support',$2)`, hash, enc)
	require.NoError(t, err)
	support := adminLogin(t, app, "helpdesk", "support-password-123", secret)

	st, out := call(t, app, "GET", "/v1/admin/demo", support, nil)
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, false, out["enabled"])
	require.Nil(t, out["built_at"])

	st, out = call(t, app, "POST", "/v1/admin/demo/reset", root, nil)
	require.Equal(t, http.StatusConflict, st, out)
	require.Equal(t, "demo_disabled", errCode(out))

	d.Cfg.DemoEnabled = true
	st, out = call(t, app, "POST", "/v1/admin/demo/reset", support, nil)
	require.Equal(t, http.StatusForbidden, st, out)

	// another reset holds the lock → 409, nothing rebuilt
	conn, err := d.DB.Acquire(ctx)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, demoLock)
	require.NoError(t, err)
	st, out = call(t, app, "POST", "/v1/admin/demo/reset", root, nil)
	require.Equal(t, http.StatusConflict, st, out)
	require.Equal(t, "demo_reset_running", errCode(out))
	_, err = conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, demoLock)
	require.NoError(t, err)
	conn.Release()

	st, out = call(t, app, "POST", "/v1/admin/demo/reset", root, nil)
	require.Equal(t, http.StatusOK, st, out)
	first := out["built_at"]
	require.NotNil(t, first)
	st, out = call(t, app, "POST", "/v1/admin/demo/reset", root, nil)
	require.Equal(t, http.StatusOK, st, out)
	require.NotEqual(t, first, out["built_at"], "rebuilt, not kept")
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM orgs WHERE is_demo`).Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='demo.reset'`).Scan(&n))
	require.Equal(t, 2, n)
	st, out = call(t, app, "GET", "/v1/admin/demo", support, nil)
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, true, out["enabled"])
	require.Equal(t, "demo", out["code"])
}
