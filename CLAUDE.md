# CLAUDE.md — read first, then load ONLY the doc you need

Monorepo: Go API (`backend/`), Flutter web+mobile (`frontend/`), Docker/Caddy infra (`infra/`).
App-specific facts live in `docs/APP.md` (created by `/new-app`). Keep this file short.

## "Start M<n>" (one milestone per session, after `/clear`)
Read `docs/APP.md` (Build plan + Progress), then only the `docs/app/DATA_MODEL.md` / `RULES.md` sections that milestone
touches. Use `/add-entity` per entity. Implement → run the milestone's check + `task test` + `task lint` → fix →
update `docs/APP.md` Progress (done / next / open TODOs) and touched docs → commit (no push) → summarise in 3 lines.

## Where things are (open only what the task needs)
| Task | Read |
|---|---|
| Add an entity/feature end-to-end | `/add-entity` skill → copies `backend/internal/work` (table-driven spec) + `frontend/lib/features/work` |
| Endpoints, error envelope, list query contract | `docs/API.md` |
| Backend structure, jobs, config | `docs/BACKEND.md` |
| Flutter structure, theme, offline, web perf | `docs/FRONTEND.md` |
| Personal data, consent, retention, laws | `docs/compliance/COMPLIANCE.md`, `docs/compliance/DATA_CATALOG.md` |
| Security controls | `docs/SECURITY.md` |
| Media compression | `docs/MEDIA.md` |
| Hosting/cost/deploy | `docs/COST.md`, `docs/DEPLOYMENT.md` |
| Why things are the way they are | `docs/ARCHITECTURE.md#decisions` |

## Commands (Taskfile — works on Windows/WSL/Linux)
`task infra:up` (Postgres+Mailpit) · `task api` · `task web` · `task test` · `task test:api` (e2e, needs DB) · `task test:e2e` (Android emulator; one batch: `E2E_TEST=m13_b4 bash frontend/tool/e2e_android.sh`, ~1 min) · `task lint` · `task db:pii-report`
Tests: `docs/TESTING.md` says which test to run when and its hard time limit. Re-run only what changed; full suites once per batch. Never run the browser e2e locally by default.

## Non-negotiable rules
- PUBLIC repo, all rights reserved: no secrets, real data, credentials or internal hostnames in git; new secrets → `.env.example` (empty/`DEV-ONLY`) + prod guard in `config.validate()` + test; permissive-licence deps only (`docs/app/RULES.md` §15).
- IMPORTANT: every new column holding personal data gets `COMMENT ON COLUMN … IS 'pii=… basis=… retention=…'` in its migration, is added to `users.export` (backend/internal/users/users.go) and to `docs/compliance/DATA_CATALOG.md`.
- Migrations are forward-only: new file `backend/migrations/NNNN_name.sql`; never edit a shipped one.
- SQL: parameters only (`$1`), never string-concatenate user input. Lists use `listquery` (whitelisted fields).
- Org data: routes mount with `perm.Load` and gate each handler with `perm.Require("<module>.<action>")` (codes from
  `internal/platform/perm/registry.go`); every query filters `org_id = httpx.OrgID(c)` (+ `perm.ScopeSQL` for scoped
  members); another org's ids → 404; writes append `history.Record`. (`owner_id` remains only on the kit media table.)
- Errors: return `httpx.Err(status, "snake_code", "Human message")`; clients switch on `code`.
- Crypto only via `internal/platform/secure`. Secrets only via env (`backend/.env.example` documents all).
- Never log bodies, tokens, emails, phones. Side effects (email/SMS/media) go through `jobs.Enqueue`.
- Flutter: Riverpod `Notifier`/`AsyncNotifier` only (no legacy providers); colours/sizes from `AppTheme`/`Tokens`; new screens are `deferred as` in `app/router.dart`; `env/*.env` is PUBLIC.
- Lists in Flutter extend `PagedNotifier`; writes that must survive offline go through `Outbox`.
- After changes run the narrowest check: `go test ./internal/<pkg>/...` or `flutter test test/<file>`; then `task lint` before finishing.
- Update the relevant doc in the same change when behaviour changes (docs are the AI's memory).

## Token discipline (for Claude)
Prefer `grep`/targeted reads over reading whole dirs. Don't open `frontend/build`, `.dart_tool`, `*.lock`, `go.sum`, `lib/l10n/gen`.
When compacting, keep: files changed, commands that verify them, open TODOs.
