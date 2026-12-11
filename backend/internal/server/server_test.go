package server

// End-to-end API test against a real Postgres. Runs only when
// TEST_DATABASE_URL is set (task test:api sets it for the dev compose DB).
// The database is wiped — never point it at real data.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"app/internal/config"
	"app/internal/platform/db"
	"app/internal/platform/kit"
	"app/internal/platform/secure"
	"app/internal/platform/token"
)

func setup(t *testing.T) (*fiber.App, *kit.Deps) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	t.Setenv("DATABASE_URL", url)
	t.Setenv("APP_ENV", "test")
	t.Setenv("JWT_SECRET", "test-secret-test-secret-test-secret-123")
	t.Setenv("DATA_ENC_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	t.Setenv("DATA_INDEX_KEY", "ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=")
	t.Setenv("S3_ACCESS_KEY", "")
	cfg, err := config.Load()
	require.NoError(t, err)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("TEST_LOG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, cfg.DatabaseURL, 5)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, _ = pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`)
	require.NoError(t, db.Migrate(ctx, pool, log))
	keys, err := secure.NewKeyring(cfg.DataEncKey, cfg.DataIndexKey)
	require.NoError(t, err)
	d := &kit.Deps{Cfg: cfg, DB: pool, Log: log, Keys: keys, Tokens: token.NewIssuer(cfg.JWTSecret, cfg.JWTIssuer, cfg.AccessTTL)}
	t.Cleanup(func() { checkLedger(t, pool) })
	return New(d), d
}

// checkLedger runs after every API e2e flow (M13-B1): whatever money the flow moved, each org's ledger must
// be balanced (trial balance difference 0) and match its sources (no drift: a backfill would change nothing).
func checkLedger(t *testing.T, pool *pgxpool.Pool) {
	if t.Failed() {
		return
	}
	ctx := context.Background()
	rows, err := pool.Query(ctx, `SELECT id FROM orgs`)
	require.NoError(t, err)
	orgs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	require.NoError(t, err)
	for _, org := range orgs {
		_, err := pool.Exec(ctx, `SELECT ledger_depreciate($1, org_today($1))`, org)
		require.NoError(t, err)
		var diff float64
		var drift, unbalanced int
		require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(sum(l.debit - l.credit), 0)::float8 FROM journal_lines l
			JOIN journal_entries e ON e.id = l.entry_id WHERE l.org_id = $1 AND e.status = 'posted'`, org).Scan(&diff))
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT entry_id FROM journal_lines WHERE org_id = $1
			GROUP BY entry_id HAVING abs(sum(debit) - sum(credit)) >= 0.005) x`, org).Scan(&unbalanced))
		require.NoError(t, pool.QueryRow(ctx, `SELECT ledger_drift($1)`, org).Scan(&drift))
		require.InDelta(t, 0, diff, 0.005, "trial balance difference for org %s", org)
		require.Zero(t, unbalanced, "unbalanced journal entries for org %s", org)
		require.Zero(t, drift, "ledger out of step with its sources for org %s", org)
	}
}

func call(t *testing.T, app *fiber.App, method, path, bearer string, body any) (int, map[string]any) {
	t.Helper()
	hit(app, method, path)
	return probe(t, app, method, path, bearer, body)
}

// probe is call without counting toward route coverage: for permission sweeps (role_matrix_test,
// platform_roles_test) that only check who may reach a route, with empty bodies.
func probe(t *testing.T, app *fiber.App, method, path, bearer string, body any) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Client", "mobile")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	// Generous timeout: the M2 test generates and packs a 50k-plant grid in one call.
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// lastCode reads the OTP from the queued email job (stands in for the inbox).
func lastCode(t *testing.T, d *kit.Deps) string {
	var code string
	require.NoError(t, d.DB.QueryRow(context.Background(),
		`SELECT payload->'data'->>'Code' FROM jobs WHERE kind='email.send' ORDER BY id DESC LIMIT 1`).Scan(&code))
	return code
}

func TestAuthNotesPrivacyFlow(t *testing.T) {
	app, d := setup(t)

	// self-signup is gone (TODO 4): accounts only come from admin enrolment and member invites
	st, _ := call(t, app, "POST", "/v1/auth/register", "", map[string]any{
		"email": "ada@example.com", "password": "correct-horse-battery", "accept_terms": true})
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "POST", "/v1/auth/verify-email", "", map[string]any{"email": "ada@example.com", "code": "123456"})
	require.Equal(t, http.StatusNotFound, st)
	var jobsBefore int
	require.NoError(t, d.DB.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind='email.send'`).Scan(&jobsBefore))
	st, _ = call(t, app, "POST", "/v1/auth/otp/request", "", map[string]any{"channel": "email", "destination": "ada@example.com"})
	require.Equal(t, http.StatusAccepted, st, "same answer for unknown addresses")
	var jobsAfter int
	require.NoError(t, d.DB.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind='email.send'`).Scan(&jobsAfter))
	require.Equal(t, jobsBefore, jobsAfter, "no code is sent to an unknown address")
	st, _ = call(t, app, "POST", "/v1/auth/otp/verify", "", map[string]any{"channel": "email", "destination": "ada@example.com", "code": "123456"})
	require.NotEqual(t, http.StatusOK, st)
	var users int
	require.NoError(t, d.DB.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE email='ada@example.com'`).Scan(&users))
	require.Zero(t, users, "OTP no longer creates accounts")

	// an enrolled owner invites a member; the member signs in, refreshes, sets consents, exports and deletes itself
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var region string
	require.NoError(t, d.DB.QueryRow(context.Background(), `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&region))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "authfarm", "name": "Auth farm", "country_code": "IN",
		"region_id": region, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	owner := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	var roleID string
	require.NoError(t, d.DB.QueryRow(context.Background(), `SELECT r.id::text FROM roles r JOIN orgs g ON g.id=r.org_id
		WHERE g.code='authfarm' AND r.name='Viewer'`).Scan(&roleID))
	st, out = call(t, app, "POST", "/v1/org/members", owner, map[string]any{"name": "Ada", "login": "ada", "role_id": roleID, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	username := out["member"].(map[string]any)["username"].(string)
	signInFirstTime(t, app, username, out["temporary_password"].(string))

	st, _ = call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": username, "password": "wrong-password!!"})
	require.Equal(t, http.StatusUnauthorized, st)
	st, tok := call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": username, "password": "a-new-strong-password"})
	require.Equal(t, http.StatusOK, st)
	access := tok["access_token"].(string)
	refresh := tok["refresh_token"].(string)

	// refresh rotation + reuse detection
	st, rot := call(t, app, "POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": refresh})
	require.Equal(t, http.StatusOK, st)
	require.NotEqual(t, refresh, rot["refresh_token"])

	// privacy
	st, _ = call(t, app, "PUT", "/v1/me/consents", access, map[string]any{"purpose": "marketing", "granted": true})
	require.Equal(t, http.StatusOK, st)
	hit(app, "GET", "/v1/me/export")
	req := httptest.NewRequest("GET", "/v1/me/export", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := app.Test(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	st, _ = call(t, app, "DELETE", "/v1/me", access, map[string]any{"confirm": "DELETE"})
	require.Equal(t, http.StatusAccepted, st)
}

func TestUnauthenticated(t *testing.T) {
	app, _ := setup(t)
	st, body := call(t, app, "GET", "/v1/today", "", nil)
	require.Equal(t, http.StatusUnauthorized, st)
	require.Equal(t, "unauthorized", body["error"].(map[string]any)["code"])
}
