package server

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"app/internal/demo"
	"app/internal/platform/audit"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
)

// demoLock is the Postgres advisory lock key held while the demo org is rebuilt, so the admin button, the
// nightly worker job and `app demo-reset` (possibly in different processes) never seed at the same time.
const demoLock int64 = 0x64656d6f // "demo"

// ErrDemoBusy: another reset holds the lock.
var ErrDemoBusy = errors.New("demo: a reset is already running")

// DemoReset rebuilds the demo org (internal/demo) through the API in-process, one at a time.
func DemoReset(ctx context.Context, d *kit.Deps) error {
	conn, err := d.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, demoLock).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrDemoBusy
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, demoLock) //nolint:errcheck
	return demo.Reset(ctx, d, InProcess(New(d)), d.Cfg.DemoPassword, time.Now())
}

// registerDemoAdmin: Admin → Farms → Demo farm card. GET for every platform role on the Farms tab, reset for
// super_admin only. Off (DEMO_ENABLED=false) → 409 demo_disabled.
func registerDemoAdmin(admin fiber.Router, d *kit.Deps) {
	ops := httpx.RequireRole("super_admin", "support")
	admin.Get("/demo", ops, func(c fiber.Ctx) error { return c.JSON(demoStatus(c, d)) })
	admin.Post("/demo/reset", httpx.RequireRole("super_admin"), func(c fiber.Ctx) error {
		if !d.Cfg.DemoEnabled {
			return httpx.Err(409, "demo_disabled", "The demo farm is turned off on this server (DEMO_ENABLED)")
		}
		// Detached from the request: a closed tab must not stop the seed half way.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c), 3*time.Minute)
		defer cancel()
		err := DemoReset(ctx, d)
		if errors.Is(err, ErrDemoBusy) {
			return httpx.Err(409, "demo_reset_running", "A reset is already running. Try again in a minute.")
		}
		if err != nil {
			d.Log.Error("demo reset failed", "err", err)
			return httpx.Err(500, "demo_reset_failed", "The demo farm could not be rebuilt. Check the server log.")
		}
		audit.Log(c, d.DB, d.Log, httpx.UserID(c), audit.DemoReset, d.IPHash(c), nil)
		return c.JSON(demoStatus(c, d))
	})
}

func demoStatus(ctx context.Context, d *kit.Deps) fiber.Map {
	out := fiber.Map{"enabled": d.Cfg.DemoEnabled, "code": demo.Code, "built_at": nil}
	var built time.Time
	if err := d.DB.QueryRow(ctx, `SELECT created_at FROM orgs WHERE is_demo`).Scan(&built); err == nil {
		out["built_at"] = built
	} else if !errors.Is(err, pgx.ErrNoRows) {
		d.Log.Warn("demo status", "err", err)
	}
	return out
}
