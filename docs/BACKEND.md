# Backend (Go 1.26+, Fiber v3, pgx v5, PostgreSQL 18)

## Run
`task infra:up` → `task api` (migrates, serves :8080, runs jobs in-process). Emails appear at http://localhost:8025.
Config: `backend/.env` (copied from `.env.example`, which documents every variable).

## Add a module
Use the `/add-entity` skill, or by hand: add a spec to `internal/work/spec.go` (or copy the package for a new area), add a migration, register in
`internal/server/server.go`. A module exposes `Register(r fiber.Router, d *kit.Deps)` and optionally job handlers.

## Patterns
- **Handler**: `var req T; httpx.Bind(c, &req)` → SQL with `$n` params → `c.JSON(...)` or `return httpx.Err(...)`.
- **Tenancy**: org modules mount as `x.Register(v1.Group("/x", requireAuth, member, idem), d)` (`member = perm.Load`).
  Gate every route with `perm.Require("<module>.<action>")` (missing `.view` → 404, other actions → 403
  `permission_denied`). Every query: `WHERE org_id = httpx.OrgID(c)`; add `perm.ScopeSQL(perm.FromCtx(c), cols, n)`
  for farm/block/field-scoped rows; hide amounts when `!perm.FromCtx(c).SeeMoney`. Other orgs' ids → 404.
  New module → add it to `perm.Registry`. Kit tables (notes, media) still use `owner_id = httpx.UserID(c)`.
- **Merges / references**: a column that stores lookup or catalogue ids is declared with
  `refs.Declare(refs.Lookup|refs.Catalog, refs.Column{Table, Column, Array})` (in the module's `init`). Admin merges
  enqueue `refs.repoint`, which rewrites every declared column. Undeclared columns keep the old (merged) id.
- **Catalogue attrs**: per-kind schemas live in `internal/catalog/schema.go`; add a key there before using it.
- **Plan limits**: `orgs.checkMemberLimit` (members, M1); area/plants (M2); sensors: `sensors.checkSensorLimit` (M10,
  locks the org row; deleted devices free a slot, disabled ones do not).
- **Sensors** (`internal/sensors`, M10): models (`sensor_models`, admin) name a decoder from `sensors/decode` (pure:
  `fixed` big-endian fields, `json` values only) and a metric spec; add a decoder there + a unit test for a new
  payload format. Devices get one meter per metric; ingest (`/v1/ingest*`, token auth, outside the user-auth group and
  the global per-IP limiter) writes `readings` with source `sensor`. Jobs: `sensors.rollup` (hourly; per org once a
  local day: `reading_daily`, delete raw sensor rows > 90 d, monthly `readings` partitions with rows moved out of
  DEFAULT) and `sensors.alerts` (queued by ingest → `insights.RunSensorAlerts`). Meter kinds live in
  `platform/meterkind` and the migration CHECK (a test keeps them equal). Simulator: `go run ./cmd/simulate -token dv_…`.
  Partitions: `platform/partition` keeps `readings` and `record_history` in monthly UTC partitions (hourly jobs
  `sensors.rollup` and `history.partitions`). Dates "today" in SQL use `org_today(org_id)` / `org_tz(org_id)` (migration
  0017), never `CURRENT_DATE`. Per-org ingest limit: `ingest_counters` (shared by all API instances).
  Automation (M10b, `sensors/automation.go`): commands request → confirm → queued; `afterIngest` (in the ingest
  transaction) acks commands from the state metric and fires stop interlocks; job `sensors.downlink` (ChirpStack/TTN
  REST, `sensors.HTTPClient`, token decrypted from `ingest_keys.downlink_token`, never logged); periodic
  `sensors.commands` (every minute: pending → expired after 5 min, not acked 30 min after confirm → failed).
  Simulator `-act`: pull queued commands, ack, report the new state.
- **Admin roles**: each admin sub-group sets its roles (`/orgs`, `/plans`: super_admin+support; `/catalog`,
  `/lookups`, `/lookup-values`, `/countries`, `/regions`, `/units`: super_admin+catalog_editor).
- **History**: every write of an org table calls `history.Record(ctx, tx, history.Entry{…})` in the same transaction.
- **Transactions**: `tx, _ := d.DB.Begin(c); defer tx.Rollback(c)`; pass `tx` to `jobs.Enqueue` and `audit.Log`
  so side effects commit atomically with the write.
- **Lists**: define a `listquery.Spec`, `listquery.Parse(c.Query, spec)`, `q.SQL(selectFrom, "org_id = $1", httpx.OrgID(c))`,
  `listquery.MakePage`. Add an index per sort: `(org_id, col DESC, id DESC)`.
- **Background work**: `jobs.Enqueue(ctx, q, kind, payload)`; register handler in `server.NewWorker`.
  Return `jobs.Permanent{Err}` for non-retryable failures. Periodic: `w.Every(d, name, fn)` (must be idempotent).
- **Email**: add a template to `notify.templates`, then `kit.EnqueueEmail(ctx, q, to, "template", data)`.
- **Encrypted field**: `d.Keys.Encrypt([]byte(v))` + blind index `d.Keys.Index("purpose", v)` for lookups.
- **Platform admin route**: mount under `/v1/admin` (requires `super_admin`/`support`, TOTP checked at login);
  narrower: `httpx.RequireRole("super_admin")`. Admins are created only by `app create-admin <user> <role>`.
- **Generic row maps** (`pgx.RowToMap`): cast uuid columns `::text`, otherwise they encode as byte arrays.

## Notifications (frictionless onboarding)
Only fill env vars — no code changes:
| Need | Cheapest sensible choice | Env |
|---|---|---|
| Email OTP / transactional | Amazon SES (high volume), Brevo or Resend free tiers (low volume) | `EMAIL_PROVIDER=smtp`, `SMTP_*` |
| SMS OTP | Use sparingly (expensive + fraud target). Twilio, or any HTTP gateway (MSG91, Vonage, Infobip, WhatsApp BSP) | `SMS_PROVIDER=twilio\|http` |
| Push | Firebase Cloud Messaging (free), HTTP v1 API — see **Push** below | `FCM_SERVICE_ACCOUNT` |
OTP abuse protection built in: hashed codes, 10-min TTL, 5 attempts, ≤5 sends/hour/destination, 30s cooldown,
per-IP limits. For SMS also restrict destination countries in your provider console (SMS pumping fraud).

## Push (M10c-B3, `internal/platform/push`)
- Off until `FCM_SERVICE_ACCOUNT` holds a service-account key (JSON or base64 JSON; `config.validate` checks it, prod
  refuses `DEV-ONLY` and a non-Google `FCM_ENDPOINT`). Off = devices still register, `push.send` jobs no-op, no digest.
- Writers never call FCM: `push.Notify` (enqueue a `push.send` job for some users, only if one has a device),
  `push.Alert` (a just-opened **medium/high** alert, once — `alerts.pushed_at` — to members with `alerts.view` and the
  alert's `<module>.view`, owners always), `push.EventAlert` (opens an event alert, e.g. `interlock_stop`, then
  pushes; event rules in `push.EventRules` are never auto-resolved by the rules run — people resolve them).
- Senders today: alert rules (`insights.run`), interlock stops (`sensors.afterIngest`), absence cover
  (`records.absenceAfter`: "N tasks while a teammate is away", no names). Morning digest: `push.digest` every 15 min,
  from 07:00 org time, once per member per org day (`memberships.digest_sent_on`); nothing to say = nothing sent.
- Per-person switches `users.notify_prefs` {alerts, digest, tasks} (absent = on). Dead tokens (404/UNREGISTERED) are
  deleted; other failures retry that device twice, a minute apart. Devices unused 270 days are deleted.
- Payloads carry titles + ids only (no phone/email); alert titles may name a party or task (see COMPLIANCE.md).
- Flutter: `lib/core/push/push.dart` registers after sign-in (not platform admins / before the forced password
  change), deletes on sign-out; needs `FIREBASE_*` in `env/*.env` (public client values) — Android/iOS only.

## Commands
`go run ./cmd/app secrets` (fresh keys) · `migrate` · `worker` · `purge-user <uuid>` (immediate erasure for support).

## Testing
Unit tests next to code. `internal/server/server_test.go` is an end-to-end flow against a real DB
(`task test:api` creates `app_test`). It reads OTP codes from the `jobs` table instead of an inbox.
