# Frontend (Flutter: web + Android + iOS)

Stack: flutter_riverpod 3 (Notifier/AsyncNotifier), go_router, dio, flutter_form_builder +
form_builder_validators, flutter_dotenv (public config only), permission_handler, hive_ce (offline),
flutter_secure_storage, connectivity_plus, file_picker.

## Run
`task web` (Chrome, port 5000 — matches `CORS_ORIGINS`) · `task mobile` (Android emulator → API at 10.0.2.2).
Physical phone: `flutter run --dart-define=API_BASE_URL=http://<your-PC-LAN-IP>:8080`.

## Customise the look (UI/UX)
- Name + colours: edit `brand.yaml` (repo root), run `task brand` → env files, web, Android, iOS and
  `lib/app/theme/brand_colors.g.dart`. Never type the app name or a brand colour in code.
- Font, component shapes, status colours (`StatusColors.of(context)`), key numbers (`AppTheme.keyNumber`):
  `lib/app/theme/app_theme.dart`. Noto Sans + Noto Sans Devanagari are bundled (OFL, registered in
  `bootstrap.dart`). `test/theme_test.dart` checks contrast (AA min, AAA body text) — keep it green.
- Spacing/radius/breakpoints: `Tokens` in the same file. Never hard-code colours/sizes in widgets.
- Navigation tabs: `destinations` in `lib/app/router.dart`. `AppShell` turns them into a bottom bar (phone),
  rail (tablet) or extended rail (desktop) automatically.
- Splash colour/text for web: `web/index.html` (pure CSS, shows instantly).
- Shared UX building blocks: `PagedListView`, `SearchFilterBar`, `EmptyState`, `ErrorState`, `ContentWidth`,
  `showError` (`lib/shared/widgets/`).
UX defaults baked in: one-field sign-in with code autofill, auto-submit on 6 digits, password optional,
48dp touch targets (56dp primary actions), 16sp minimum body text, light theme by default (sunlight),
readable max width, pull-to-refresh, infinite scroll, offline banner, dark mode, system text scaling
respected, i18n (en + hi).
Sign-in is username + password (no self sign-up); the router forces `/change-password` while
`user.mustChangePassword`; platform admins are asked for a TOTP code when the API answers `totp_required`.

## Logo and app icons
Master: `docs/brand/logo.png` (1254², dark-green background `#0C2818`). Derived from it, never edited by hand:
web `favicon.png` + `icons/Icon-*.png` (also maskable, the mark sits inside the safe zone), Android
`mipmap-*/ic_launcher.png` + `launch_image.png` (splash on `@color/brand_bg`), in-app `assets/brand/logo.png` (256², sign-in).
After changing the master, regenerate all sizes with Pillow (LANCZOS) at the same paths.

## Add a feature
`/add-entity` skill, or copy `lib/features/work`: repository (dio + cache + outbox, client uuidv7 ids) → controller
(`extends PagedNotifier<T>`, implement `fetch`) → pages. Register routes in `app/router.dart` with
`deferred as` and wrap with `DeferredPage`.

## Role rights in the UI
`ref.watch(canProvider('<module>.<action>'))` (lib/core/access/org_access.dart) hides buttons the member's role
lacks (from `GET /v1/org/access`, cached offline). Unknown (loading/offline, no copy) = shown; the server enforces
everything anyway, so a hidden button is convenience, never security. Tests override `orgAccessProvider`.
Shell tabs follow `tabViewCodes` → `visibleTabsProvider` (Farm needs structure.view, Work activities.view, Money any of
people.view / attendance.create / expenses.view; Today and Settings always); More items check their module's `.view`.
Optional modules (M12: livestock → Animals tab, branch 5) are listed in `/v1/org/access` `modules_off` while switched
off; `OrgAccess.can` then refuses their codes even for owners, and their tab shows only once the codes are known.
`tabOrder` puts branch 5 before Settings. The switch is in Settings → Farm settings ("Things we do on this farm").
Animals tab = Animals · Groups · Due (doses due in 14 days, births expected in 30). Animal page: Health (medicine from
stock, withdrawal overrides) and, for females, Breeding (service, pregnancy check, birth with up to two young, dry-off);
withheld milk/meat shows in red on the card. A sale/cull answered `meat_withdrawal` asks for the reason and sends it
again (`LivestockForms._withReason`, single and bulk). The drug label is edited from the item page (`item-label`).
`seeMoneyProvider` = false hides amount fields, balances and money entry (the server also omits the amounts).
People to pick (absences, cover) come from `GET /v1/org/directory`, not `/v1/org/members`.

**One provider container per session** (`lib/app/session_scope.dart`, used by `bootstrap`): when a signed-in session
ends, the whole Riverpod container is thrown away and a fresh one starts at sign-in, so nothing one user loaded
(lists, details, Today) is shown to the next person on a shared phone. Tests that need overrides pass them to
`SessionScope(overrides: …)`. Floating buttons carry no hero (`heroTag: null`): the shell keeps every tab alive, and
default hero tags clashed on leaving it.

## Formatting (country settings)
Amounts, dates, times and areas go through `orgFormatProvider` (`lib/core/format/org_format.dart`), loaded from
`GET /v1/org` → `format` (country defaults with the owner's overrides). Areas are stored in m² and shown in the org's
unit (`to_base` from `/v1/ref/units`): `orgAreaUnitProvider` (`lib/core/format/area_units.dart`) gives the unit for
labels and for converting typed values (`toM2`). Never hard-code ₹, dd/MM or acres.

## Browser e2e (integration_test)
`integration_test/e2e_flow_test.dart` drives the real app in Chrome against a running API (see its header for the
command). Lessons that cost hours: restore `FlutterError.onError`/`PlatformDispatcher.onError` after `bootstrap()`
(else failures hang instead of reporting); tap a field before `enterText` (web focus); never `pumpAndSettle` (spinners);
wait out snackbars before tapping bottom buttons; respect the 10/min login rate limit (retry on 429).

## Admin panel
`/admin` (`lib/features/admin`, deferred): Farms (enrol, plan, expiry, suspend, reset owner password), Catalogue
(review queue, approve/reject/merge, registration status), Lookups (filter + list chips; add, rename, deactivate,
merge), Plans. Long pickers (36 states) are type-to-filter `DropdownMenu`s.
Platform staff land there after sign-in; farmers are redirected away. Tabs follow the platform role; the server
enforces it. Staff-only screens are English-only (farmer-facing strings stay in en + hi).

## Web performance (fast first load)
1. **Instant paint**: CSS splash in `index.html`; no external fonts or scripts.
2. **Code splitting**: every non-first screen is a `deferred as` import → separate chunk downloaded on demand.
3. **Wasm build** (`--wasm`): Skwasm renderer in modern browsers, automatic JS fallback.
4. **Self-hosted engine** (`--no-web-resources-cdn` + `canvasKitBaseUrl` in `web/flutter_bootstrap.js`):
   no extra DNS/TLS to Google, and no IP leak to a third party (GDPR).
5. **Pre-compressed** brotli + gzip at build (`infra/web.Dockerfile`), served by Caddy; HTTP/3; Cloudflare CDN.
6. **Caching**: engine files immutable; app files `no-cache` + ETag (Flutter doesn't fingerprint file names).
7. **Service worker** (`web/sw.js`): network-first, offline fallback for the app shell.
8. Tree-shaken icons (default in release). Every package adds download weight: CI runs
   `bash tool/size_budget.sh` after the web build (gzip sizes of `main.dart.js`, `main.dart.wasm`, the largest
   deferred `*.part.js` and all code vs. limits set in M11); raise a limit only on purpose.
9. SEO/marketing pages: keep them as static HTML (any static site) at `/`, and mount the Flutter app at `/app`
   (`flutter build web --base-href /app/`) — Flutter web is not crawl-friendly.
Fonts: bundle your font in `assets/fonts` (pubspec) — never fetch Google Fonts at runtime. The Latin Noto Sans is
subset (`tool/subset_fonts.sh`: Latin, punctuation, ₹, arrows/math; no Cyrillic/Greek/Vietnamese) — ≈ 620 → 165 KB
per weight, on web and in the APK.

**Lighthouse (M11, 2026-12-08, Lighthouse 12, local release build, gzip):** app `/` mobile perf 58 · a11y 100 ·
best practices 82 · SEO 63; desktop perf 72. `/privacy.html` 100 · 100 · 100 · 100. Before the M11 fixes the app scored
perf 0: Flutter paints on a canvas, so Lighthouse found no Largest Contentful Paint (`NO_LCP`); the splash now has the
app name as real text. Known and accepted: SEO 63 is `robots.txt` `Disallow: /` (the app is behind a sign-in; only
`/privacy.html` and `/terms` are indexable); mobile TBT ≈ 1.4 s and time-to-interactive come from starting the Flutter
engine on a throttled phone; "deprecated APIs" are inside the engine (SharedArrayBuffer without
`Cross-Origin-Embedder-Policy` — not set, because COEP could block cross-origin media from R2; skwasm runs single-threaded).
Re-run against a deployed URL: `npx lighthouse@12 https://<host>/ --only-categories=performance,accessibility,best-practices,seo`.

## Offline
- **Reads**: repositories cache the first page per query and individual records (`LocalCache`, Hive). When the
  network fails, the cached copy is returned and lists show "Showing saved data".
- **Writes**: `Outbox.send()` tries immediately; if offline, persists `{method,path,body,id}` and replays in order
  on reconnect with `Idempotency-Key = id` (server dedupes). 409 conflicts / 4xx are surfaced via
  `outbox.failures` and dropped so the queue never blocks. Optimistic items show a "waiting to sync" icon.
  `send()` returns the body (empty map for 204) or null when queued; screens then say "saved on this phone".
- **What is queued** (M10c-B10): records, observations, stage logs, task/batch/schedule edits and deletes
  (`WorkRepository.patch` keeps the edited copy with version + 1, so a second offline edit replays cleanly),
  task lines (inputs, labour, machine, energy/fuel), stock moves, purchase receive, payments, expenses, ledger,
  attendance, lots, sales, readings, weather, irrigation, asset hours/breakdowns, maintenance plans + "done",
  lab tests, and the records screens (`editEntity(offline: true)`: certifications, inspections + findings,
  risks, ecology, training, cover plans, knowledge). Online only: device commands (never queued), asset and
  device create, budgets, wages, reversals, approvals, absences (the answer says who took the tasks), uploads.
- **Conflicts**: entities carry `version`; server rejects stale writes with 409 + `current`. Default policy:
  server wins, user is told and sees the latest copy. For collaborative editing consider CRDTs later.
- Web: data offline via IndexedDB; app shell offline via `sw.js`.
- Sign-out and account deletion wipe the cache and outbox (shared devices).

## Permissions
Use `PermissionService.ensure(context, Permission.x, rationale: '…')` right before the feature needs it.
Also declare them natively, or the request silently fails:
- Android `android/app/src/main/AndroidManifest.xml`: e.g. `<uses-permission android:name="android.permission.CAMERA"/>`,
  `POST_NOTIFICATIONS`, `ACCESS_FINE_LOCATION`. File picking needs none on Android 13+.
- iOS `ios/Runner/Info.plist`: `NSCameraUsageDescription`, `NSPhotoLibraryUsageDescription`,
  `NSLocationWhenInUseUsageDescription` (+ the permission_handler Podfile macros for permissions you use).
Ask only for what you use (GDPR data minimisation; store reviewers reject unused permissions).

## Accessibility (EU Accessibility Act → EN 301 549 / WCAG 2.1 AA, aim for 2.2)
Semantics labels on icon-only buttons (`tooltip:`), contrast from Material 3 schemes, focus order follows
layout, no info by colour alone, text scales to 200%, `prefers-reduced-motion` respected on web splash.
Test: Android TalkBack, iOS VoiceOver, keyboard-only on web, `flutter test` with `meetsGuideline`.

## i18n
Add strings to `lib/l10n/app_en.arb` and `app_hi.arb` (every key in both), use `AppLocalizations.of(context).key`.
Generated code lands in `lib/l10n/gen` on `flutter pub get`/build.

## Security notes
`env/*.env` is shipped to users — public values only. Tokens: access in memory, refresh in Keychain/Keystore
(mobile) or HttpOnly cookie (web). Release builds: `--obfuscate --split-debug-info` (Taskfile `build:apk`).

## Imports
Use `package:material_ui/material_ui.dart` (and `package:cupertino_ui/cupertino_ui.dart` for Cupertino symbols), never `package:flutter/material.dart` — since Flutter 3.47 Material lives outside the SDK and mixing the two breaks types such as `InputDecoration` in `flutter_form_builder`.
