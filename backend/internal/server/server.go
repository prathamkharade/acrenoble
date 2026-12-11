// Package server wires middleware, routes and background jobs. This is the
// one file to read to see every endpoint and job the backend exposes.
package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"

	"app/internal/approvals"
	"app/internal/ask"
	"app/internal/assets"
	"app/internal/auth"
	"app/internal/catalog"
	"app/internal/demo"
	"app/internal/insights"
	"app/internal/ledger"
	"app/internal/market"
	"app/internal/legal"
	"app/internal/media"
	"app/internal/money"
	"app/internal/orgs"
	"app/internal/platform/httpx"
	"app/internal/platform/jobs"
	"app/internal/platform/kit"
	"app/internal/platform/notify"
	"app/internal/platform/partition"
	"app/internal/platform/perm"
	"app/internal/platform/push"
	"app/internal/platform/refs"
	"app/internal/records"
	"app/internal/refdata"
	"app/internal/sensors"
	"app/internal/stock"
	"app/internal/structure"
	"app/internal/users"
	"app/internal/weather"
	"app/internal/work"
)

func New(d *kit.Deps) *fiber.App {
	cfg := d.Cfg
	fc := fiber.Config{
		AppName:      cfg.AppName,
		BodyLimit:    1 << 20, // 1 MiB: JSON only — files go straight to object storage
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
		ErrorHandler: httpx.ErrorHandler(d.Log),
	}
	if cfg.TrustProxy { // behind Caddy / Cloudflare: read the real client IP
		fc.TrustProxy = true
		fc.ProxyHeader = fiber.HeaderXForwardedFor
		fc.EnableIPValidation = true
		fc.TrustProxyConfig = fiber.TrustProxyConfig{Proxies: cfg.Proxies, Loopback: true, Private: true}
	}
	app := fiber.New(fc)
	app.Use(
		recoverer.New(),
		requestid.New(),
		httpx.RequestLogger(d.Log),
		helmet.New(),
		cors.New(cors.Config{
			AllowOrigins:     cfg.CORSOrigins,
			AllowCredentials: true,
			AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
			AllowHeaders:     []string{"Authorization", "Content-Type", "Idempotency-Key", "X-Client", "X-Requested-With"},
			MaxAge:           600,
		}),
		limiter.New(limiter.Config{ // global per-IP ceiling; per-route limits are stricter
			Max: 300, Expiration: time.Minute,
			// sensor ingest has its own per-IP and per-org limits (a network server posts every device from one IP)
			Next: func(c fiber.Ctx) bool {
				return strings.HasPrefix(c.Path(), "/v1/ingest") || c.Get(internalHeader) == internal
			},
			LimitReached: func(fiber.Ctx) error { return httpx.ErrRateLimited },
		}),
	)

	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })
	legal.RegisterPublic(app, d) // /privacy.html, /terms.html (Caddy sends these paths to the API)
	app.Get("/readyz", func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c, 2*time.Second)
		defer cancel()
		if err := d.DB.Ping(ctx); err != nil {
			return httpx.Err(503, "db_unavailable", "Database unavailable")
		}
		return c.SendString("ready")
	})

	if cfg.Maintenance {
		app.Use(func(c fiber.Ctx) error {
			if strings.HasPrefix(c.Path(), "/v1/app/config") {
				return c.Next()
			}
			return httpx.Err(503, "maintenance", "We are doing maintenance. Back soon.")
		})
	}

	v1 := app.Group("/v1")
	// Remote config: force-update, maintenance banner, feature flags. Cached by clients.
	v1.Get("/app/config", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "public, max-age=300")
		return c.JSON(fiber.Map{
			"min_version": cfg.AppMinVersion, "latest_version": cfg.AppLatestVersion,
			"maintenance": cfg.Maintenance, "sms_login": cfg.SMSProvider != "none",
			"terms_version": cfg.TermsVersion, "privacy_version": cfg.PrivacyVersion,
			"features": fiber.Map{}, // add flags here
			"push":     cfg.FCMServiceAccount != "",
		})
	})

	requireAuth := httpx.Auth(d.Tokens)
	idem := httpx.Idempotency(d.DB)

	auth.Register(v1, d, requireAuth)
	users.Register(v1.Group("/me", requireAuth, idem), d)
	media.Register(v1.Group("/media", requireAuth, idem), d)
	refdata.Register(v1.Group("/ref", requireAuth), d)
	// Sensor ingest: device tokens / org ingest keys, no user session (internal/sensors/ingest.go).
	sensors.RegisterIngest(v1.Group("/ingest"), d)

	// Platform admin panel: TOTP was verified at login for every platform role.
	// Each module's sub-group sets which platform roles it allows (support: farms/plans;
	// catalog_editor: catalogue, lookups, countries/units; super_admin: all).
	admin := v1.Group("/admin", requireAuth, httpx.RequireRole("super_admin", "support", "catalog_editor"), idem)
	orgs.RegisterAdmin(admin, d)
	legal.RegisterAdmin(admin, d)
	catalog.RegisterAdmin(admin, d)
	refdata.RegisterAdmin(admin, d)
	sensors.RegisterAdmin(admin, d)
	registerDemoAdmin(admin, d)

	// Org routes: perm.Load resolves membership + role and sets httpx.OrgID.
	member := perm.Load(d.DB)
	orgs.Register(v1.Group("/org", requireAuth, member, idem), d)
	catalog.Register(v1.Group("/catalog", requireAuth, member, idem), d)
	structure.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	work.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	stock.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	approvals.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	money.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	ledger.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	assets.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	weather.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	insights.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	records.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	sensors.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	market.Register(func(p string) fiber.Router { return v1.Group(p, requireAuth, member, idem) }, d)
	ask.Register(v1.Group("/ask", requireAuth, member, idem), d, func(ctx context.Context, path, authz string) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/v1"+path, nil)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set(fiber.HeaderAuthorization, authz)
		req.Header.Set(internalHeader, internal)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second, FailOnTimeout: true})
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return resp.StatusCode, b, err
	})
	// ↑ register new org modules here: x.Register(v1.Group("/x", requireAuth, member, idem), d)
	//   and gate each route with perm.Require("<module>.<action>").

	app.Use(func(fiber.Ctx) error { return httpx.ErrNotFound })
	return app
}

const internalHeader = "X-Internal-Call"

// "Ask your farm" and the demo seed call the API in-process; those calls skip the per-IP limiter (they all
// come from one fake address) and carry this per-process secret instead.
var internal = randHex()

// InProcess returns a demo.Call that runs JSON requests against app without a network.
func InProcess(app *fiber.App) demo.Call {
	return func(ctx context.Context, method, path, bearer string, body any) (int, []byte, error) {
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return 0, nil, err
			}
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, path, r)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		req.Header.Set("X-Client", "mobile")
		req.Header.Set(fiber.HeaderAuthorization, "Bearer "+bearer)
		req.Header.Set(internalHeader, internal)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 60 * time.Second, FailOnTimeout: true})
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		return resp.StatusCode, b, err
	}
}

func randHex() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// NewWorker registers every background job and periodic task.
func NewWorker(d *kit.Deps, email notify.EmailSender, sms notify.SMSSender) *jobs.Worker {
	w := jobs.NewWorker(d.DB, d.Log, d.Cfg.WorkerConcurrency)

	w.Handle(kit.JobEmail, func(ctx context.Context, p json.RawMessage) error {
		var j kit.EmailJob
		if err := json.Unmarshal(p, &j); err != nil {
			return jobs.Permanent{Err: err}
		}
		e, err := notify.Render(d.Cfg.AppName, j.Template, j.Data)
		if err != nil {
			return jobs.Permanent{Err: err}
		}
		e.To = j.To
		return email.Send(ctx, e)
	})
	w.Handle(kit.JobSMS, func(ctx context.Context, p json.RawMessage) error {
		var j kit.SMSJob
		if err := json.Unmarshal(p, &j); err != nil {
			return jobs.Permanent{Err: err}
		}
		return sms.Send(ctx, j.To, j.Body)
	})
	if d.Store != nil {
		w.Handle(kit.JobMediaProcess, media.ProcessJob(d))
		w.Every(time.Hour, "media.sweep_pending", media.SweepPending(d))
	}
	w.Handle(kit.JobUserPurge, users.PurgeJob(d))
	w.Handle(refs.JobRepoint, refs.Job(d.DB))
	w.Handle(sensors.JobAlerts, func(ctx context.Context, p json.RawMessage) error {
		var j sensors.AlertJob
		if err := json.Unmarshal(p, &j); err != nil {
			return jobs.Permanent{Err: err}
		}
		return insights.RunSensorAlerts(ctx, d.DB, j.OrgID)
	})

	w.Every(time.Hour, "privacy.retention", users.Retention(d))
	w.Every(15*time.Minute, "work.schedules", work.GenerateAll(d.DB))
	w.Every(15*time.Minute, "assets.maintenance", assets.GenerateAll(d.DB))
	owm := weather.NewOWM(d.Cfg.OpenWeatherKey, d.Cfg.OpenWeatherEndpoint)
	if o, ok := owm.(*weather.OWM); ok { // TODO 27: say once at start what the key's plan allows
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if p := o.CheckPlan(ctx); p == weather.PlanOK {
				d.Log.Info("openweathermap: key works with One Call 3.0")
			} else {
				d.Log.Warn("openweathermap: plan check failed; API weather will not update", "result", p)
			}
		}()
	}
	w.Every(time.Hour, "weather.fetch", weather.Job(d.DB, owm))
	w.Every(time.Hour, "insights.nightly", insights.Job(d.DB))
	w.Every(time.Hour, "visitors.purge", records.PurgeVisits(d.DB)) // visits older than 1 year (RULES §17)
	w.Every(time.Hour, "market.agmarknet", market.Job(d.DB, market.NewAgmarknet(d.Cfg.AgmarknetKey, d.Cfg.AgmarknetEndpoint)))
	w.Handle(sensors.JobDownlink, sensors.DownlinkJob(d))
	w.Handle(sensors.JobVendorCommand, sensors.VendorCommandJob(d))
	w.Every(time.Hour, "sensors.rollup", sensors.Job(d.DB))
	w.Every(time.Minute, "sensors.commands", sensors.Sweep(d.DB))
	w.Every(time.Minute, "sensors.vendor_poll", sensors.VendorPoll(d))
	fcm, err := push.NewFCM(d.Cfg.FCMServiceAccount, d.Cfg.FCMEndpoint)
	if err != nil { // config.validate already checked the key; a PEM that does not parse lands here
		d.Log.Error("push disabled", "err", err)
	}
	var sender push.Sender
	if fcm != nil {
		sender = fcm
	}
	w.Handle(push.JobSend, push.Job(d.DB, sender, d.Log))
	w.Every(15*time.Minute, "push.digest", push.Digest(d.DB, sender != nil))
	w.Every(10*time.Minute, "jobs.maintenance", jobs.Maintenance(d.DB))
	w.Every(time.Hour, "orgs.purge", orgs.PurgeDue(d)) // farms whose owner asked for deletion, after the grace period
	if d.Cfg.DemoEnabled { // once a day after 03:00 India time (demo.Due)
		w.Every(time.Hour, "demo.reset", func(ctx context.Context) error {
			if due, err := demo.Due(ctx, d, time.Now()); err != nil || !due {
				return err
			}
			return DemoReset(ctx, d)
		})
	}
	w.Every(time.Hour, "history.partitions", func(ctx context.Context) error {
		return partition.Ensure(ctx, d.DB, partition.History, time.Now())
	})
	return w
}
