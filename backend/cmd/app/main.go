// Command app is the single backend binary.
//
//	app serve        HTTP API (+ embedded worker when WORKER_EMBEDDED=true)
//	app worker       background jobs only (media processing, email, SMS, retention)
//	app migrate      apply database migrations and exit
//	app secrets      print fresh secrets for .env
//	app purge-user <uuid>   immediately erase a user (support / DSAR tooling)
//	app demo-reset   rebuild the demo org now (DEMO_PASSWORD; see internal/demo)
//	app create-admin <username> <super_admin|support|catalog_editor>
//	                 create a platform admin; password is read from stdin, TOTP secret is printed once
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/config"
	"app/internal/ledger"
	"app/internal/platform/audit"
	"app/internal/platform/db"
	"app/internal/platform/kit"
	"app/internal/platform/notify"
	"app/internal/platform/secure"
	"app/internal/platform/storage"
	"app/internal/platform/token"
	"app/internal/server"
	"app/internal/users"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if cmd == "secrets" {
		printSecrets()
		return
	}
	if err := run(cmd); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run(cmd string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer pool.Close()

	if cmd == "migrate" || cmd == "serve" {
		if err := db.Migrate(ctx, pool, log); err != nil {
			return err
		}
		if cmd == "migrate" {
			return nil
		}
	}

	keys, err := secure.NewKeyring(cfg.DataEncKey, cfg.DataIndexKey)
	if err != nil {
		return err
	}
	d := &kit.Deps{Cfg: cfg, DB: pool, Log: log, Keys: keys,
		Tokens: token.NewIssuer(cfg.JWTSecret, cfg.JWTIssuer, cfg.AccessTTL)}
	if cfg.S3AccessKey != "" {
		s3, err := storage.New(cfg)
		if err != nil {
			return err
		}
		d.Store = s3
		if !cfg.IsProd() {
			if err := d.Store.EnsureBucket(ctx); err != nil {
				log.Warn("object storage unreachable; media endpoints will fail", "err", err)
			}
		}
	} else {
		log.Warn("S3_ACCESS_KEY not set: media uploads disabled")
	}

	switch cmd {
	case "create-admin":
		if len(os.Args) < 4 {
			return fmt.Errorf("usage: app create-admin <username> <super_admin|support|catalog_editor>  (password on stdin)")
		}
		return createAdmin(ctx, d, os.Args[2], os.Args[3])
	case "purge-user":
		if len(os.Args) < 3 {
			return fmt.Errorf("usage: app purge-user <uuid>")
		}
		id, err := uuid.Parse(os.Args[2])
		if err != nil {
			return err
		}
		return users.Purge(ctx, d, id, true)
	case "demo-reset":
		if len(cfg.DemoPassword) < 12 {
			return fmt.Errorf("set DEMO_PASSWORD (12+ characters) first")
		}
		return server.DemoReset(ctx, d)
	case "ledger-backfill": // M13-B1: post every org's missing or stale journal entries (idempotent)
		rows, err := d.DB.Query(ctx, `SELECT id FROM orgs ORDER BY created_at`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			n, err := ledger.Backfill(ctx, d.DB, id)
			if err != nil {
				return fmt.Errorf("org %s: %w", id, err)
			}
			log.Info("ledger backfill", "org", id, "changed", n)
		}
		return nil
	case "worker":
		w, err := buildWorker(d)
		if err != nil {
			return err
		}
		w.Run(ctx)
		return nil
	case "serve":
		if cfg.WorkerEmbedded {
			w, err := buildWorker(d)
			if err != nil {
				return err
			}
			go w.Run(ctx)
		}
		app := server.New(d)
		errc := make(chan error, 1)
		go func() {
			log.Info("listening", "addr", cfg.HTTPAddr, "env", cfg.Env)
			errc <- app.Listen(cfg.HTTPAddr, fiber.ListenConfig{DisableStartupMessage: true})
		}()
		select {
		case err := <-errc:
			return err
		case <-ctx.Done():
		}
		log.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return app.ShutdownWithContext(sctx)
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func buildWorker(d *kit.Deps) (interface{ Run(context.Context) }, error) {
	email, err := notify.NewEmailSender(d.Cfg, d.Log)
	if err != nil {
		return nil, err
	}
	sms, err := notify.NewSMSSender(d.Cfg, d.Log)
	if err != nil {
		return nil, err
	}
	return server.NewWorker(d, email, sms), nil
}

func newLogger(cfg *config.Config) *slog.Logger {
	lvl := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		lvl = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: lvl}
	if cfg.IsProd() {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func printSecrets() {
	b := func(n int) string {
		k := make([]byte, n)
		if _, err := rand.Read(k); err != nil {
			panic(err)
		}
		return base64.StdEncoding.EncodeToString(k)
	}
	fmt.Printf("JWT_SECRET=%s\nDATA_ENC_KEY=%s\nDATA_INDEX_KEY=%s\n", b(48), b(32), b(32))
}

// createAdmin is the only way to create a platform admin (no default accounts, RULES.md §15).
// The password is read from stdin so it never lands in shell history or process lists.
func createAdmin(ctx context.Context, d *kit.Deps, username, role string) error {
	username = strings.ToLower(strings.TrimSpace(username))
	if !regexp.MustCompile(`^[a-z][a-z0-9]{2,19}$`).MatchString(username) {
		return fmt.Errorf("username: 3-20 lowercase letters/digits, starting with a letter (no dot: dots are for farm members)")
	}
	switch role {
	case "super_admin", "support", "catalog_editor":
	default:
		return fmt.Errorf("role must be super_admin, support or catalog_editor")
	}
	fmt.Fprint(os.Stderr, "Password (min 12 characters), then Enter: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return fmt.Errorf("read password: %w", err)
	}
	pw := strings.TrimRight(line, "\r\n")
	if len(pw) < 12 || len(pw) > 128 {
		return fmt.Errorf("password must be 12-128 characters")
	}
	hash, err := secure.HashPassword(pw)
	if err != nil {
		return err
	}
	secret := secure.NewTOTPSecret()
	enc, err := d.Keys.Encrypt([]byte(secret))
	if err != nil {
		return err
	}
	var id uuid.UUID
	if err := d.DB.QueryRow(ctx, `INSERT INTO users(username, name, password_hash, platform_role, totp_secret_enc, terms_version, terms_accepted_at)
		VALUES ($1,$2,$3,$4,$5,$6,now()) RETURNING id`, username, username, hash, role, enc, d.Cfg.TermsVersion).Scan(&id); err != nil {
		return fmt.Errorf("create admin: %w", err)
	}
	audit.Log(ctx, d.DB, d.Log, id, audit.AdminCreated, nil, map[string]any{"platform_role": role})
	fmt.Fprintf(os.Stderr, "\nCreated %s (%s).\nAdd this to an authenticator app now; it is not shown again:\n", username, role)
	fmt.Println(secure.TOTPURI(d.Cfg.AppName, username, secret))
	return nil
}
