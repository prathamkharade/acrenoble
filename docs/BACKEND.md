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
  `platform/meterkind` and the migration CHECK (a test keeps them equal). Simulator: `go run ./cmd/simulate -token dv_…` (`-ago 3h` backfills, e.g. a collar baseline before a `-set activity=…` spike).
  Partitions: `platform/partition` keeps `readings` and `record_history` in monthly UTC partitions (hourly jobs
  `sensors.rollup` and `history.partitions`). Dates "today" in SQL use `org_today(org_id)` / `org_tz(org_id)` (migration
  0017), never `CURRENT_DATE`. Per-org ingest limit: `ingest_counters` (shared by all API instances).
  Automation (M10b, `sensors/automation.go`): commands request → confirm → queued; `afterIngest` (in the ingest
  transaction) acks commands from the state metric and fires stop interlocks; job `sensors.downlink` (ChirpStack/TTN
  REST, `sensors.HTTPClient`, token decrypted from `ingest_keys.downlink_token`, never logged); periodic
  `sensors.commands` (every minute: pending → expired after 5 min, not acked 30 min after confirm → failed).
  Simulator `-act`: pull queued commands, ack, report the new state.
  M10c-B8: `stops()` is shared by ingest and the timed check (`TimedStops`, run by `sensors.commands`; a silent
  meter past `max_age_minutes` also stops, once an hour per interlock). A device may pin `downlink_key_id`.
  Vendor clouds (`sensors/vendor.go`): `vendor_connections` + job `sensors.vendor_poll` (every minute, claims due
  rows by moving `last_polled_at`) → `store()` like any ingest; `sensors.vendor_command` sends pump-starter commands.
  Outbound client refuses private/loopback/link-local addresses after DNS (`VENDOR_ALLOW_PRIVATE` for local
  simulators only; refused in production), no redirects, 1 MiB answers.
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
  (`records.absenceAfter`: "N tasks while a teammate is away", no names), and tasks the `activities_cover` trigger
  moves later (migration 0025: bumps `absences.reassigned`, queues one `push.send` per absence while one is queued). Morning digest: `push.digest` every 15 min,
  from 07:00 org time, once per member per org day (`memberships.digest_sent_on`); nothing to say = nothing sent.
- Per-person switches `users.notify_prefs` {alerts, digest, tasks} (absent = on). Dead tokens (404/UNREGISTERED) are
  deleted; other failures retry that device twice, a minute apart. Devices unused 270 days are deleted.
- Payloads carry titles + ids only (no phone/email); alert titles may name a party or task (see COMPLIANCE.md).
- Flutter: `lib/core/push/push.dart` registers after sign-in (not platform admins / before the forced password
  change), deletes on sign-out; needs `FIREBASE_*` in `env/*.env` (public client values). Web push (M10c-B11) is
  FCM web push too: on the web the app registers only when `FIREBASE_VAPID_KEY` (the project's *public* Web Push
  key) is set, platform `web`; `web/firebase-messaging-sw.js` shows the notification and opens the app on a tap. The
  VAPID private key stays in Firebase, so the server has no new secret (no prod guard needed beyond FCM's).
- The FlutterFire web plugin loads the Firebase JS SDK from `https://www.gstatic.com`; the Caddyfile CSP `script-src` allows it.

## Ask your farm (M10c-B8, `internal/ask`)
- Claude API through the official Go SDK (`anthropic-sdk-go`, MIT), manual tool loop (≤ 8 rounds, 3 min), model
  `ASK_MODEL` (default `claude-opus-5-5`), system prompt cached. A `refusal` stop is asked once more, whole, on
  `ASK_FALLBACK_MODEL` (default `claude-opus-4-8`; empty = answer 422 `ask_refused`); the answer's `model` says which. Off when `ANTHROPIC_API_KEY` is empty; each org turns
  it on (`orgs.ask_enabled`, Settings → Ask your farm, after a notice of what is sent where).
- Tools = the `tools` table in `ask.go`: whitelisted GET paths + allowed query keys (`BuildPath`; ids must be uuids).
  They run through `app.Test` with the asker's own `Authorization` and a per-process `X-Internal-Call` secret that
  skips the per-IP limiter, so every permission, farm scope and see_money rule applies unchanged. Add a tool = add a
  row; never add endpoints that list people (members, people, attendance, worker money, parties, sales, /me).
- Limits: `ASK_DAILY_LIMIT` questions per org per local day (`ask_usage`, also input/output tokens). Errors are logged
  with the status only, never the question, answer or body. Tests use a fake Claude server (`ANTHROPIC_ENDPOINT`,
  production refuses anything but the Anthropic API).
- Weather: `weather.OWM.CheckPlan` runs once when the worker starts (geocoding + One Call 3.0) and logs `ok`,
  `no_onecall` (key works, One Call by Call not subscribed), `invalid_key`, `rate_limited` or `unreachable`. Live test:
  `OPENWEATHER_API_KEY=… go test -run OWMLive ./internal/weather` (skipped without a key).
- Visitors (M13-B7, `internal/records` spec `visits`): phone through the spec's `phone` flag (AES-GCM in `phone_enc`,
  plain on read); job `visitors.purge` (hourly) hard-deletes visits checked in over a year ago and their
  record_history; `insights.Job` runs `RunVisitorAlerts` hourly for orgs with someone on site (overstay alert).
- Market prices (M13-B6, `internal/market`): job `market.agmarknet` runs hourly and fetches at most once per 20 h when
  `AGMARKNET_API_KEY` (data.gov.in) is set: every state an org is in, up to 40 pages of 500, commodities matched to
  shared catalogue crops by name or `attrs.agmarknet`, upserted as shared rows (org NULL, source api, ₹/quintal). The
  key travels in the query string, so request errors never include the URL. Tests use a fake server
  (`AGMARKNET_ENDPOINT`; production refuses anything but `https://api.data.gov.in`).

## Commands
`go run ./cmd/app secrets` (fresh keys) · `migrate` · `worker` · `purge-user <uuid>` (immediate erasure for support) ·
`demo-reset` (rebuild the demo org now; needs `DEMO_PASSWORD`) · `ledger-backfill` (post every org's missing or stale
journal entries; idempotent, run once after deploying M13-B1).

**Ledger** (M13-B1, migration 0033 + `internal/ledger`): the books are posted by the database. Deferred constraint
triggers on purchases, sales, sale_returns, payments, expenses, worker_ledger, stock_moves and assets call
`ledger_sync_<table>(id)` at COMMIT of the writer's transaction, on the row's final state. A sync builds the entry the
row should have and calls `ledger_post(org, entity, id, event, date, narration, lines)`, which nets the lines and
compares them with the live entry for that source: equal → nothing; different → `ledger_reverse` + a new entry. So any
code path (handlers, approvals, jobs, demo seed, raw SQL) is covered, and `ledger_sync_all(org)` (backfill) is
idempotent. New money table → add its `ledger_sync_<table>` + trigger + a line in `ledger_sync_all`. Errors at commit:
AN001 → 409 `period_locked`, AN002/AN004 → 409 `journal_immutable` (`httpx.ErrorHandler`). Journal rows are immutable
(trigger) except under `app.purging` (org purge). `ledger_drift(org)` dry-runs the sync (nightly `ledger_mismatch`
rule); the nightly insights job posts depreciation (`ledger_depreciate`). Every API e2e test ends with `checkLedger`
(server_test.go): trial balance zero and no drift for every org.

**Trips & cold chain** (M13-B4, migration 0036 + `internal/money/trips.go`, `internal/coldchain`): trips with
loads, depart/deliver/cancel (offline-safe), freight posted by `ledger_sync_trips` (deferred trigger, event
`freight`). `coldchain.Check(ctx, tx, org, trip)` re-judges a trip (excursions, alert via `push.EventAlert`, trip and
lot flags); called from trip writes, `assets` manual readings and the sensor ingest (`coldchain.CheckMeters`) in the
same transaction. Sensor model `cold_chain_logger` (metric kind `cargo_temp`, permission module `trips`); a device
leaving a trip leaves its meters behind (metric key cleared, fresh meters made). Trip photos are attachments
(entity `trips`, gated by trips.*).

**Nursery & weather damage** (M13-B5, migration 0037 + `internal/money/nursery.go`, `internal/money/impacts.go`):
nursery batches keep their history in `nursery_logs`; `nurseryRebuild` recomputes the counts/cost caches from the
logs in every write transaction and `nurseryCheckCounts` refuses impossible counts. Inputs are stock issues
(`ref_entity` nursery_logs, so the ledger posts them as inputs used); a transplant rewrites the crop batch's
`planting_material` (`cropBatchPlanting`); a sale of seedlings is a lot with `nursery_batch_id`. Incidents gain
`event`/`start_on`/`end_on` (records spec; `incidentAfter` checks the dates); `incident_impacts` checks area-or-qty
and fills the sales-based estimate in `impactAfter` (same transaction). `costs.BatchImpactCond` is the one SQL
condition for "impacts of a crop batch", shared by the API list and `insights.BatchMetrics` (metrics
`planting_cost` — part of `cost` — `weather_loss`, `weather_loss_kg`; an unpriced impact is a missing-data reason).
Tests: set `TEST_LOG=1` to see the server's error log in the API e2e tests.

**Procurement** (M13-B3, migration 0035 + `internal/stock/procurement.go`, `receipts.go`): requests → RFQs → quotes
→ award → purchase order → goods receipts. The comparison (`landed`, `loadRFQ`) is computed on read in Go; the
quote's `landed_total` is a cache refreshed on every quote change. Award creates a normal purchase (lines carry the
freight share in `purchase_lines.freight`), runs the purchase approval (`submit`) and `placeOrder` gives the
`PO<yy>-NNNN` number (`doc_next_no`, also PR/RFQ/GRN); `decidePurchase` orders an approved quote purchase. A goods
receipt posts stock at price × (1 + tax) + freight ÷ qty and `ledger_sync_purchases` posts one entry per receipt
(event `grn:<id>`) instead of the single `received` entry, so a purchase received in parts keeps stock, payables
and the trial balance in step. `autoReview` writes the vendor review; `vendor_score(party)` (SQL) is the 12-month
weighted score read with every party.

**Loans** (M13-B2, migration 0034 + `internal/money/loans.go`, `loan_schedule.go`): a loan stores its terms; its
`loan_installments` are derived by `rebuildLoan` (regenerate from the terms with `loanSchedule`, replay every posted
repayment oldest first with `replayLoan`, write each repayment's principal/interest split back into its payment
allocation, refresh the cached `disbursed`/`outstanding`/status). It runs on loan create/edit and from
`applyAllocations` (payment create/edit/delete/approval; a payment being taken back is skipped). The split in the
allocation is what `ledger_sync_payments` posts (Dr `loan:<id>` + Dr interest / Cr cash); `ledger_acct` creates the
per-loan liability account on first use. The schedule maths are pure and unit-tested (`loan_schedule_test.go`).

**Demo org** (`internal/demo`, M11): with `DEMO_ENABLED=true` the worker's hourly `demo.reset` rebuilds org `demo`
once a day after 03:00 IST (`demo.Due`). `demo.Reset` purges the old one with `orgs.Purge` and writes three
seasons through the real API in-process (`server.InProcess`: same validation, history and stock moves as a
user; fixed random seed, dates relative to today), then recomputes insights. Change the farm in `demo.farm`;
`TestDemoSeedM11` checks login, three seasons of yield, determinism and a clean purge.
**Org purge** (`orgs.Purge`): deletes every row of an org in one transaction — tables with `org_id`, tables reached
from them by a foreign key without ON DELETE, the org's users — reading the table list from the catalogue (new
tables need no code); cycles are broken by clearing nullable links. Returns media keys for the caller to delete.

## Testing
Unit tests next to code. `internal/server/server_test.go` is an end-to-end flow against a real DB
(`task test:api` creates `app_test`). It reads OTP codes from the `jobs` table instead of an inbox.
