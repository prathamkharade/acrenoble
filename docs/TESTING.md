# Testing

| Layer | Tool | Where | Run |
|---|---|---|---|
| Go unit | `testing` + testify | `backend/**/_test.go` (secure, listquery, notify…) | `task test:api:unit` |
| API end-to-end | Fiber `app.Test` + real Postgres | `backend/internal/server/*_test.go` (one flow per milestone) | `task test:api` (needs `task infra:up`) |
| Flutter unit/widget | flutter_test + mocktail | `frontend/test/` | `task test:web` |
| Device end-to-end | integration_test on the Android emulator + real API | `frontend/integration_test/e2e_flow_test.dart` | `task test:e2e` = `bash frontend/tool/e2e_android.sh` |
| Browser end-to-end | same test in Chrome | same file | CI only (job `e2e-web`); locally only if a web-only bug needs it |
| Load | k6 (Docker, no install) | `infra/k6/smoke.js` | `task test:load` |
| Static / vulns | go vet, govulncheck, flutter analyze, gitleaks | CI | `task lint` |
| Security headers | securityheaders.com, SSL Labs | prod URL | manual, per release |
| Accessibility | TalkBack/VoiceOver, keyboard on web, `meetsGuideline` in widget tests | – | per feature |

Rules: every bug fix gets a failing test first; every new endpoint gets a line in the e2e flow — enforced: when the whole `internal/server` package runs
against a database, `coverage_test.go` fails if any API route was never called (list deliberate gaps in its
`notCovered` map with a reason; full report with `ROUTE_COVERAGE_OUT=<file>`); CI must be green
to deploy. Mock HTTP in Flutter tests by overriding `dioProvider` in `ProviderScope(overrides: [...])`.

### Who may do what (every user type)
- `TestRoleMatrix` (`internal/server/role_matrix_test.go`): each of the 8 farm role templates × every module's list,
  create, edit and delete route, every CSV export, approval decisions and meters per kind (≈ 2 000 checks): allowed
  exactly when the template (`perm.Templates()`) holds the code. A new module or route needs a row in
  `roleMatrixPaths`.
- `TestPlatformRoles` (`platform_roles_test.go`): every `/v1/admin` route (read from the router) × super_admin,
  support, catalog_editor and a farm owner; an admin route missing from `platformRules` fails the test.
- Both send empty bodies through `probe()`, which does not count toward route coverage (a real e2e test must still
  call each route).
- `frontend/test/permission_codes_test.dart`: every `module.action` code the app checks exists in the server registry.
- Android e2e "roles UI" steps: a Field worker, a Viewer and an Accountant each sign in on the phone (tabs shown,
  own tasks only, no add buttons, money only).

## Which test to run, and how long it may take
Every run has a hard time limit. If a run is not finished inside its limit, stop it and look at the last
`E2E STEP:` line in the log; never let a test run on.

| Test | When | Command | Normal time | Hard limit |
|---|---|---|---|---|
| Go unit | every change | `go test ./internal/<pkg>/...` | seconds | 2 min |
| Screen sizes | any UI change | `flutter test test/responsive_test.dart` (every farmer screen and its dialogs, incl. farm map edit mode and Records, × 9 sizes 320×568 → 1920×1080 incl. 568×320 and 1280×800 landscape × text 1.0/1.5/Hindi 1.3; fails on overflow or a hidden key control) + `test/admin_responsive_test.dart` (admin panel: tabs, farm detail, enrol, merge, lookups with 25 lists × 9 sizes × text 1.0/1.5) | 90 s | 3 min |
| Flutter unit/widget | every Flutter change | `flutter test test/<file>` · all: `flutter test` | < 1 min | 3 min |
| API end-to-end (all milestones) | backend changes, end of milestone | `TEST_DATABASE_URL=… go test -count=1 -p 1 ./...` (DB: Postgres 18; M10 sensors: `-run TestSensorsFlow ./internal/server/`, ~6 s; M10b automation: `-run TestAutomationFlow`, ~5 s; M10c-B8 Ask your farm / vendor clouds / timed stops: `-run TestIntegrationsAIB8`, ~4 s, fake Claude + vendor servers; live OWM: `OPENWEATHER_API_KEY=… go test -run OWMLive ./internal/weather`) | ~65 s | 5 min |
| Device end-to-end, one milestone | end of each batch (M13-B4 on) | `E2E_TEST=m13_b5 bash frontend/tool/e2e_android.sh` (`integration_test/m13_b<n>_test.dart`: own farm by API, owner signs in, only that batch's steps; m13_b4 trips, m13_b5 nursery + weather damage, m13_b6 bills + solar + market prices, m13_b7 visitor register, m13_b8 books reports + account ledger + journal reversal + manual market price) | ~1 min + build | 20 min |
| Device end-to-end, long regression (M0–M13-B3) | before a release / when shared flows change — not per fix | `bash frontend/tool/e2e_android.sh` (`E2E_TEST=all` also runs every milestone file) | ~15–20 min | 20 min (built into the script, `E2E_TIMEOUT`) |
| Frame timing on a device (profile mode) | grid/map rendering changed, before a release | `flutter drive --profile -d emulator-5554 --driver=test_driver/perf_driver.dart --target=integration_test/perf_grid_test.dart` (emulator must be running) | ~3 min | 8 min |
| Browser end-to-end | CI | (CI) | 6+ min, slow | don't run locally by default |

### Device end-to-end on the Android emulator (the main UI check)

**Run only what changed.** After a fix, re-run the one failing test (`go test -run TestX ./internal/server/`,
`flutter test test/responsive_test.dart --plain-name "Trips"`, `E2E_TEST=m13_b4 …`); full suites once at the end of a
batch, the long device regression only before a release. New batches add their own `integration_test/m<n>_b<k>_test.dart`
(copy `m13_b4_test.dart`: setup by API, shared helpers in `integration_test/e2e_support.dart`) instead of growing
`e2e_flow_test.dart`.
`frontend/tool/e2e_android.sh` does everything and cleans up after itself (also on failure): a throwaway
Postgres 18 (Docker; on Windows inside WSL, port 55433), the Go API on :8080 with a fresh super admin + TOTP,
boots the emulator headless, runs `integration_test/e2e_flow_test.dart`, prints each `E2E STEP`, and stops
everything. Logs: `frontend/build/e2e/` (`e2e_android.log`, `api.log`, `emulator.log`). Extra flutter args pass
through, e.g. `--dart-define=E2E_STOP_AFTER="farm UI: add farm"`.

Emulator: **Android 11 (API 30), AOSP ATD image** (Google's image for automated tests: fast boot, low RAM),
Pixel 3a screen, 2 GB RAM, i.e. an older budget phone like many farmers use. One-time setup (Windows, Git Bash;
uses Android Studio's Java):
```
export JAVA_HOME="C:/Program Files/Android/Android Studio/jbr"; SDK="$LOCALAPPDATA/Android/Sdk"
yes | "$SDK/cmdline-tools/latest/bin/sdkmanager.bat" "system-images;android-30;aosp_atd;x86_64" platform-tools emulator
echo no | "$SDK/cmdline-tools/latest/bin/avdmanager.bat" create avd -n acre_api30 -k "system-images;android-30;aosp_atd;x86_64" -d pixel_3a
# then set hw.ramSize=2048 in %USERPROFILE%/.android/avd/acre_api30.avd/config.ini
```
The first build on a new machine takes ~10 min (Gradle downloads the NDK and SDK platform once); after that ~20 s.
Debug builds allow plain http to the API (`android/app/src/debug/AndroidManifest.xml`); release stays https-only.

### Why not the browser test locally
`flutter drive -d chrome` rebuilds the whole web app every run and runs it as slow debug JavaScript; one run took
6 min when it worked and once hung for 30+ min. The same test file runs on the emulator in ~2 min and finds the
same bugs plus phone-only ones (it found three in M3: dialogs closing the wrong page, a list overwritten by a
racing load, Today and Work showing different task states).

### Writing device-safe UI steps
- After a navigation, `await settle(t)` before checking that the old page is gone (Android animates pages out).
- Don't wait for rows that may be off-screen on a small phone; scroll to the row you need.
- Dialogs and sheets close with their own context (`builder: (dialogCtx) => … Navigator.pop(dialogCtx)`), never the
  page's `context`: on phones the dialog lives on a different navigator.
- Steps whose screens don't exist yet call the API with the user's own login and are marked `[API]`.
