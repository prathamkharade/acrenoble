# App-store readiness (Google Play first; iOS needs a Mac)

What the store forms ask, and where the answer comes from. Re-check the consoles before each submission:
their questions change.

## Reviewer access (demo org)
- Turn on `DEMO_ENABLED=true` and set `DEMO_PASSWORD` (12+ characters, from a password manager) in
  `infra/.env.prod`. The worker builds org **demo** on start and rebuilds it every night after 03:00 IST
  (`internal/demo`; by hand: **Admin → Farms → Demo farm → Reset demo** (super_admin), or `app demo-reset`). It holds a fictional farm with three seasons of mango and
  tomato (about 100 tasks, 27 harvest lots, sales, purchases, workers, attendance, a tractor, meters, open
  alerts).
- Give the reviewer, in "App access" (Play) / "Sign-in information" (App Store):
  - `demo.reviewer` + DEMO_PASSWORD: the owner, sees every screen, including money and settings.
  - `demo.worker` + DEMO_PASSWORD: a field worker, for the limited view.
- The demo accounts never get a forced password change, and they cannot change the password
  (`403 demo_account`), so one reviewer cannot lock out the next. Whatever a reviewer changes, deletes or adds
  is gone the next morning. Deleting a member account works on the demo too; deleting the demo farm is refused
  (`403 demo_account`).
- Org code `demo` is reserved: the admin panel cannot enrol it, and the reset refuses to touch an org with
  that code that is not marked `is_demo`.

## Android release build
1. Make an upload key once, outside the repo:
   `keytool -genkey -v -keystore ~/acrenoble-upload.jks -keyalg RSA -keysize 2048 -validity 10000 -alias upload`
2. Write `frontend/android/key.properties` (ignored by git):
   `storePassword=…`, `keyPassword=…`, `keyAlias=upload`, `storeFile=/absolute/path/acrenoble-upload.jks`.
   Without it, release builds are signed with the debug key and Play refuses them.
3. Raise `version:` in `frontend/pubspec.yaml` (`1.0.0+1`: the number after `+` is the versionCode and must grow
   each upload).
4. `flutter build appbundle --release --dart-define=ENV=prod --obfuscate --split-debug-info=build/symbols`
   (`task build:apk`). Keep `build/symbols` for crash stack traces. Turn on Play App Signing.
- Application id `com.acrenoble.app`; min/target SDK from Flutter (target follows the Play requirement of the
  Flutter release in use).
- Permissions: `INTERNET`; `CAMERA` (optional hardware feature, asked only when the user opens the lot QR
  scanner); `POST_NOTIFICATIONS` (merged from the push plugin, asked when push is turned on). No location, contacts, storage or
  phone permissions.

## Data safety (Play) / privacy label (App Store)
Source of truth: `docs/compliance/DATA_CATALOG.md`. Answers as of M11:
| Question | Answer |
|---|---|
| Collected data types | Name, user IDs (username), email or phone of the account if set, app activity (tasks, records), files the user uploads (photos, documents), app interactions needed for the service. Workers without login: name, phone (optional, encrypted), wages and attendance, entered by the farm |
| Location | **Not collected** (no location permission; EXIF/GPS stripped from uploads; the farm's typed village only maps to an ≈11 km weather point) |
| Financial info | Business records only (wages, advances, sales, purchases). No card, bank or UPI numbers |
| Health, contacts, messages, browsing | Not collected |
| Shared with third parties | No selling, no ads, no analytics SDKs. Processors: hosting (India VPS), Cloudflare (CDN), R2 (files), email/SMS provider for sign-in codes, Firebase Cloud Messaging (push token, when push is on), Anthropic (only the "Ask your farm" question, when the org turned it on; not stored) |
| Encrypted in transit | Yes (TLS everywhere) |
| Users can ask for deletion | Yes: in the app — Settings → Delete account (any user; 30-day grace), Settings → Delete farm (owner: the whole farm and every member account, typed farm code, 30-day grace, cancellable); an owner also removes members. Web link for Play: `https://<host>/privacy.html#delete` |
| Children | Not for children: every account is confirmed 18+ by the owner who creates it |
| Ads | None |

## Privacy policy page
Rendered by the API at `https://<host>/privacy.html` (Caddy sends `/privacy*` and `/terms*` to it; template
`backend/internal/legal/templates/privacy.html`; `PRIVACY_URL` in `frontend/env/prod.env`). Self-contained, no scripts
or trackers; Lighthouse 100 on every category. The operator details (legal name and address, contact emails, host and
email/SMS providers, Grievance Officer, and for the terms prices, liability cap and court city) are filled in by a
super admin under **Admin panel → Legal pages**; a blank one shows on the page as a yellow **FILL-IN**, and the tab
says how many are left — publish only when it says "All 12 details filled". Its
section **#delete** ("Delete your account or farm", incl. a way without the app) is the web deletion link Play asks
for: `https://<host>/privacy.html#delete`. It mirrors DATA_CATALOG/COMPLIANCE: change them together.
**Terms**: `backend/internal/legal/templates/terms.html` at `https://<host>/terms.html` (`TERMS_URL`): accounts and owner duties,
acceptable use, data ownership/export, processing for the farm (DPA terms), plans with the 14-day grace then
read-only, "not advice" (PHI/REI checks, AI answers), sensors/pumps safety, liability cap, ending the service (30-day
deletion), Indian law. Lighthouse 100 ×4. Its details come from Admin → Legal pages too (legal name, address,
contact, prices/payment, liability amount, court city) — and have a lawyer read it. Bump `TERMS_VERSION` when it changes.

## Listing
- Category: Business (Play) / Business or Productivity (App Store). Content rating questionnaire: no user-to-user
  content, no gambling, no violence → lowest rating.
- Languages: English and Hindi (`lib/l10n/app_en.arb`, `app_hi.arb`; staff-only admin panel is English).
- Screenshots: sign in as `demo.reviewer` on a phone and a 7"/10" tablet (Today, farm map, task, harvest lot,
  insights). Privacy policy and terms URLs: `frontend/env/prod.env` (`PRIVACY_URL`, `TERMS_URL`).

## Not possible from this repo
- iOS build and App Store upload: needs a Mac (Xcode) or a macOS CI runner and an Apple developer account.
- The upload key, Play Console account, Firebase project and the real DEMO_PASSWORD belong to the owner.
