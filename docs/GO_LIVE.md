# GO LIVE — ZenoAgri on Hostinger KVM 1 + Cloudflare (zenoagri.com)

A step-by-step runbook from "server and domain just bought" to "first farm client using the app".
Do the parts in order. Each one ends with a **Check**. Don't move on until the check passes.
Background: `docs/DEPLOYMENT.md` (short reference), `docs/COST.md`, `docs/SECURITY.md`, `docs/STORE.md`.

**What you end up with**

| Address | What |
|---|---|
| `https://app.zenoagri.com` | Web app + API (`/v1/*`) + `/privacy.html`, `/terms.html` |
| `https://zenoagri.com` | Redirects to the app for now (a marketing page can go here later) |
| `support@zenoagri.com` | Forwarded to your Gmail by Cloudflare Email Routing (free) |
| `no-reply@zenoagri.com` | Sends password and alert emails through Brevo/SES/Resend |

Everything runs on the one KVM 1 server (1 vCPU / 4 GB / 50 GB): Caddy (HTTPS), API, worker, Postgres.
Images are built by GitHub Actions, not on the server. Uploaded files go to Cloudflare R2, and so do the
encrypted nightly backups.

**Keep a password manager open the whole time** (Bitwarden or 1Password). You will create about 15 secrets.
Every one goes there and nowhere else. Never put them in git, WhatsApp or email.

---

## Part 0: Accounts you need (about 30 min)

- [ ] GitHub: repo `prathamkharade/zenoagri` (already exists).
- [ ] Cloudflare: domain already there. You'll use R2 (object storage). It needs a card on file, and the free tier is 10 GB.
- [ ] Transactional email, pick one: **Brevo** (free 300/day, simplest), Amazon SES (cheapest at volume), or Resend.
- [ ] Optional now, needed later: OpenWeatherMap ("One Call by Call" plan), Firebase (push notifications),
      data.gov.in API key (mandi prices), Anthropic API key ("Ask your farm"). Each one is off while its key is empty.

---

## Part 1: Set up the Hostinger VPS (about 20 min)

1. Open hPanel, go to **VPS**, then **Manage**.
   - **OS**: switch to a **plain OS**, *Ubuntu 24.04 LTS* (not a "panel" or "application" template).
   - **Location**: **India (Mumbai)** if you're offered the choice (the decision is in `docs/COST.md`).
     Changing location later means rebuilding the server.
2. On your Windows laptop, create an SSH key if you don't already have `~/.ssh/id_ed25519`:
   ```powershell
   ssh-keygen -t ed25519 -C "zenoagri-admin"
   Get-Content $HOME\.ssh\id_ed25519.pub   # copy this line
   ```
   In hPanel, open **VPS, Settings, SSH keys**, add the public key, and note the server's **IPv4 address**.
3. Log in as root once:
   ```powershell
   ssh root@<VPS_IP>
   ```
4. Run the hardening script. It installs Docker, the firewall (only 22/80/443 open), fail2ban, automatic security
   updates and 2 GB swap. It also creates the `deploy` user (in the `docker` and `sudo` groups) and turns off password and root SSH login:
   ```bash
   curl -fsSL https://raw.githubusercontent.com/prathamkharade/zenoagri/main/infra/scripts/server-setup.sh -o setup.sh
   less setup.sh        # read it
   bash setup.sh
   passwd deploy        # the password `sudo` asks for (save it in the password manager); SSH stays key-only
   timedatectl set-timezone Asia/Kolkata
   hostnamectl set-hostname zenoagri-prod
   ```
5. **Open a second terminal** and test before you close the root session:
   ```powershell
   ssh deploy@<VPS_IP>
   docker ps          # should print an empty table, not "permission denied"
   ```
6. In hPanel there's also a **Firewall** section. Either leave it disabled (ufw already does the job) or allow
   exactly TCP 22, 80, 443 and UDP 443. If both firewalls are on and they disagree, the site won't load.

**Check:** `ssh deploy@<VPS_IP>` works, `ssh root@<VPS_IP>` fails with "Permission denied (publickey)" **without asking for a password**, and `sudo ufw status` shows 22/80/443. On the server, `sudo sshd -T | grep -E "permitrootlogin|passwordauthentication"` must print `no` twice.

---

## Part 2: Cloudflare DNS, SSL and email routing (about 20 min)

In the Cloudflare dashboard, open **zenoagri.com**.

1. **DNS, then Records**:
   | Type | Name | Content | Proxy |
   |---|---|---|---|
   | A | `app` | `<VPS_IP>` | **DNS only (grey cloud) for now**. Switch it to orange in Part 6 |
   | A | `@` | `192.0.2.1` (dummy) | Proxied (orange). Only exists so the redirect below can run |
   | CNAME | `www` | `zenoagri.com` | Proxied |

   Delete any parking or default records the registrar created that point somewhere else.
   Grey cloud first lets Caddy get its Let's Encrypt certificate directly on the first start.
2. **SSL/TLS, Overview**: mode **Full (strict)**. **Edge Certificates**: *Always Use HTTPS* on, *Minimum TLS
   1.2*. Leave HSTS off here, because Caddy already sends it.
3. **Rules, then Redirect Rules**: create one. If hostname is `zenoagri.com` **or** `www.zenoagri.com`, do a dynamic
   redirect `301` to `concat("https://app.zenoagri.com", http.request.uri.path)`.
4. **Email, then Email Routing**: enable it (Cloudflare adds the MX/TXT records), then create
   `support@zenoagri.com` and `privacy@zenoagri.com` and forward both to your Gmail.
   (Grievance Officer mail under India's DPDP Act should go to a monitored inbox.)
5. **Transactional email** (Brevo example): add the sender domain `zenoagri.com` and paste the DKIM/SPF records it
   shows into Cloudflare DNS (DNS only). Then add DMARC:
   `TXT _dmarc  "v=DMARC1; p=quarantine; rua=mailto:privacy@zenoagri.com"`.
   Keep only **one** SPF TXT record on `@`. If Email Routing already added one, merge the includes:
   `v=spf1 include:_spf.mx.cloudflare.net include:spf.brevo.com ~all`.
   Create an SMTP key in Brevo and save the SMTP user and key in your password manager.

**Check:** `nslookup app.zenoagri.com` returns the VPS IP, and an email to support@zenoagri.com lands in Gmail.

---

## Part 3: Cloudflare R2 for media and backups (about 15 min)

1. **R2**: create two buckets in location hint *Asia-Pacific*: `zenoagri-media` and `zenoagri-backups`.
2. **R2, Manage API tokens**: create two tokens. Save the Access Key ID, Secret and Account ID for each.
   - `zenoagri-app`: *Object Read & Write*, limited to `zenoagri-media`.
   - `zenoagri-backup`: *Object Read & Write*, limited to `zenoagri-backups`.
3. On `zenoagri-media`, open **Settings, then CORS policy**:
   ```json
   [{"AllowedOrigins":["https://app.zenoagri.com"],"AllowedMethods":["GET","PUT","HEAD"],
     "AllowedHeaders":["*"],"MaxAgeSeconds":3600}]
   ```
   (Details are in `docs/MEDIA.md`.)
4. On `zenoagri-backups`, open **Object lifecycle** and add a rule that deletes objects after 60 days.
   This is a safety net alongside the script's own pruning.

---

## Part 4: Code changes before the first release (about 15 min, on your laptop)

Item 1 is done (commit after `8a51201`); `infra/compose.prod.yml` also gives the API 512 MB. Only item 2 is left, and it's optional:

1. `frontend/env/prod.env`:
   ```
   API_BASE_URL_MOBILE=https://app.zenoagri.com
   PRIVACY_URL=https://app.zenoagri.com/privacy.html
   TERMS_URL=https://app.zenoagri.com/terms.html
   SUPPORT_EMAIL=support@zenoagri.com
   ```
2. `infra/Caddyfile`, CSP `connect-src`: add your R2 origin so browsers can upload directly:
   `connect-src 'self' https: https://<ACCOUNT_ID>.r2.cloudflarestorage.com;`
   (`https:` already allows it, so this is optional but documents it.)
3. Run `task test` and `task lint`, then `git commit` and `git push`.

**Check:** the CI workflow is green on GitHub.

---

## Part 5: Secrets and server config (about 30 min)

### 5a. Generate secrets on your laptop
```powershell
cd backend; go run ./cmd/app secrets      # or: task secrets
```
This prints `JWT_SECRET`, `DATA_ENC_KEY` and `DATA_INDEX_KEY`. **Save them in the password manager now.**
If you lose `DATA_ENC_KEY` or `DATA_INDEX_KEY`, every encrypted phone number and every search index is gone
for good. Also generate a Postgres password (`openssl rand -hex 24`, or let the password manager do it).

Backup encryption key (on the laptop, never on the server):
```powershell
winget install FiloSottile.age
age-keygen -o zenoagri-backup-key.txt
```
Store the whole file in the password manager and delete the local copy. Note its `public key: age1...` line.

### 5b. Clone the repo on the server
```bash
ssh deploy@<VPS_IP>
git clone https://github.com/prathamkharade/zenoagri.git ~/app   # public repo, so no deploy key needed
cd ~/app/infra && cp .env.prod.example .env.prod && chmod 600 .env.prod && nano .env.prod
```

### 5c. Fill `infra/.env.prod`
```ini
DOMAIN=app.zenoagri.com
ACME_EMAIL=<your email>
REGISTRY=ghcr.io/prathamkharade/zenoagri
TAG=latest

APP_ENV=production
APP_NAME=ZenoAgri
PUBLIC_URL=https://app.zenoagri.com
CORS_ORIGINS=https://app.zenoagri.com

POSTGRES_PASSWORD=<pg password>
DATABASE_URL=postgres://app:<pg password>@db:5432/app?sslmode=disable
DB_MAX_CONNS=20

JWT_SECRET=<from 5a>
DATA_ENC_KEY=<from 5a>
DATA_INDEX_KEY=<from 5a>

WORKER_CONCURRENCY=1          # KVM 1 has a single vCPU

EMAIL_PROVIDER=smtp
SMTP_HOST=smtp-relay.brevo.com
SMTP_PORT=587
SMTP_TLS=starttls
SMTP_USER=<brevo smtp login>
SMTP_PASS=<brevo smtp key>
SMTP_FROM=ZenoAgri <no-reply@zenoagri.com>

SMS_PROVIDER=none

S3_ENDPOINT=<ACCOUNT_ID>.r2.cloudflarestorage.com
S3_REGION=auto
S3_BUCKET=zenoagri-media
S3_ACCESS_KEY=<zenoagri-app key id>
S3_SECRET_KEY=<zenoagri-app secret>
S3_USE_SSL=true
MEDIA_VIDEO_PRESET=veryfast   # single vCPU: favour speed over size

BACKUP_AGE_RECIPIENT=age1...  # public key from 5a
BACKUP_REMOTE=backup:zenoagri-backups

# leave empty for now, fill in when you sign up (see Part 0)
OPENWEATHER_API_KEY=
AGMARKNET_API_KEY=
FCM_SERVICE_ACCOUNT=
ANTHROPIC_API_KEY=
DEMO_ENABLED=false
DEMO_PASSWORD=
```
Production refuses to start with any `DEV-ONLY` value or with a missing required key. That's deliberate:
read the error message, fix the value and deploy again.

### 5d. rclone for backups
```bash
rclone config      # n → name: backup → storage: s3 → provider: Cloudflare →
                   # access key / secret = zenoagri-backup token → endpoint https://<ACCOUNT_ID>.r2.cloudflarestorage.com
rclone lsd backup:  # should list zenoagri-backups
```

### 5e. GitHub: let Actions deploy
1. On the **server**, create a key that only GitHub Actions uses:
   ```bash
   ssh-keygen -t ed25519 -f ~/.ssh/gh_actions -N "" && cat ~/.ssh/gh_actions.pub >> ~/.ssh/authorized_keys
   cat ~/.ssh/gh_actions     # private key: copy it into the GitHub secret below, then delete the file
   rm ~/.ssh/gh_actions
   ```
2. Repo **Settings, Secrets and variables, Actions**: add `SSH_HOST=<VPS_IP>`, `SSH_USER=deploy` and `SSH_KEY=<private key>`.
3. Repo **Settings, Environments**: create `production` and add yourself as a required reviewer
   (every deploy then waits for your click).

---

## Part 6: First deploy (about 15 min)

```powershell
git tag v0.1.0; git push --tags
```
GitHub **Actions, Deploy** builds `api`, `worker` and `web` (about 10 min the first time), waits for your approval,
then SSHes in and runs `infra/scripts/deploy.sh`, which pulls, migrates and starts everything.

**Make the images pullable later.** The token Actions logs in with expires after the job, so pulls you run by
hand (rollback, restart) would fail. On GitHub, open **your profile, Packages**, then for each of `zenoagri/api`,
`zenoagri/worker` and `zenoagri/web` go to **Package settings, Change visibility, Public**. The repo is public
anyway and the images hold no secrets. If you'd rather keep them private, create a classic PAT with only
`read:packages` and run `docker login ghcr.io` on the server once.

On the server:
```bash
cd ~/app/infra
docker compose --env-file .env.prod -f compose.prod.yml ps        # 4 services "running"/"healthy"
docker compose --env-file .env.prod -f compose.prod.yml logs api | tail -30
curl -s https://app.zenoagri.com/healthz
```
Then in Cloudflare DNS, switch `app` to **Proxied (orange)**. Certificate renewal keeps working through the proxy
(HTTP-01 on port 80).

**Check:** `https://app.zenoagri.com` shows the sign-in page with a padlock, and
`https://zenoagri.com` redirects there. Run the k6 smoke test from your laptop if you have k6:
`k6 run -e BASE_URL=https://app.zenoagri.com infra/k6/smoke.js`.

---

## Part 7: Backups, monitoring, restore test (about 30 min, don't skip)

1. Install the cron job (as `deploy`):
   ```bash
   crontab -e
   15 3 * * * /home/deploy/app/infra/scripts/backup.sh >> /home/deploy/backup.log 2>&1
   ```
   Run it once by hand: `~/app/infra/scripts/backup.sh`, then `rclone ls backup:zenoagri-backups`.
2. **Restore test** (do it now while the database is small, then every quarter). Copy one backup to your laptop,
   decrypt it with the key from your password manager, and load it into your local dev Postgres
   (commands are at the bottom of `infra/scripts/backup.sh`). A backup you've never restored doesn't count.
3. **Uptime monitor**: UptimeRobot or Better Stack (free). Monitor `https://app.zenoagri.com/healthz` every 5 min
   and alert by email and phone.
4. **Hostinger snapshots**: hPanel, VPS, Snapshots. Take one now, and before every risky change.
   It's a second safety net. The R2 backup is the real one.
5. Disk watch: `df -h` and `docker system df` once a month. 50 GB is plenty while media lives in R2.

---

## Part 8: Platform admin and legal pages (about 1 hour, plus a lawyer)

1. **Create your super admin.** The app has no default accounts, so this is the only way:
   ```bash
   cd ~/app/infra
   docker compose --env-file .env.prod -f compose.prod.yml run --rm -T api create-admin pratham super_admin
   # type the password and press Enter. It prints a TOTP secret ONCE.
   ```
   Add the TOTP secret to Google Authenticator or Aegis **and** to the password manager. Then sign in at
   `https://app.zenoagri.com`. Create a second `super_admin` for a co-founder, or a sealed break-glass account,
   so that losing one phone doesn't lock you out.
2. **Admin panel, Legal pages**: fill in all 12 details (legal entity name, registered address, contact emails,
   Grievance Officer name and email, sub-processors: Hostinger, Cloudflare, Brevo, plans and prices,
   liability cap, court city). The panel has to say **"All 12 details filled"**.
3. **Have a lawyer read** `https://app.zenoagri.com/privacy.html` and `/terms.html` before the first real client.
   See the checklist in `docs/compliance/COMPLIANCE.md` (DPDP Act 2023: notice, consent, grievance, breach
   reporting within 72 h).
4. **Admin, Lookups / Countries / Units**: check that India, INR, acres/guntha/bigha and the Hindi labels you need are
   present. **Admin, Plans**: create the plan(s) you'll sell (limits on farms, members and storage).
5. Business basics, if not done yet: a registered entity (sole proprietorship, LLP or Pvt Ltd), a bank account
   for invoices, and GST registration when turnover requires it. Payments are collected outside the app (no
   in-app payments in v1), so use invoice plus UPI or bank transfer.

---

## Part 8b: The apps on every platform

| Platform | How users get it | Where it's built |
|---|---|---|
| **Web** (any browser) | `https://app.zenoagri.com` | Done in Part 6: the `web` image *is* the Flutter web app |
| **Android/iPhone, no store** | Open the web app, then **Add to Home screen** (PWA) | Same as web. Use this for the pilot while the store apps are in review |
| **Android** | Google Play | Your Windows laptop (below) |
| **iPhone** | App Store | Needs a Mac (or a macOS CI service) and a paid Apple account. Do it later |

### Android: Google Play (first time about 2 hours, then 1 to 3 weeks of review and testing)
1. **Play Console account**: https://play.google.com/console, one-time US$25. Choose an **Organization**
   account if you have a registered entity (it needs a D-U-N-S number, free but takes days). A **Personal**
   account must run a closed test with **12 testers for 14 days** before it can publish to Production, so start
   that early or use an Organization account.
2. **Upload key** (once, on the laptop, never in git), then `frontend/android/key.properties`. See
   `docs/STORE.md` "Android release build" steps 1 and 2. Save the `.jks` file and both passwords in the
   password manager. If you lose them, you can still ask Play to reset the upload key, but it takes days.
3. **Push config**: `frontend/env/prod.env` has the Android app's `FIREBASE_*` values (public by design).
4. **Build** (after `task test`): raise `version:` in `frontend/pubspec.yaml`, then
   ```powershell
   cd frontend
   flutter build appbundle --release --dart-define=ENV=prod --obfuscate --split-debug-info=build/symbols
   ```
   The file to upload is `frontend/build/app/outputs/bundle/release/app-release.aab`. Keep `build/symbols`
   (zipped, with the version number) to read crash reports.
5. **Create the app** in Play Console: name "ZenoAgri", app, free, then accept the declarations. Fill in
   **App content**:
   - privacy policy URL `https://app.zenoagri.com/privacy.html`
   - App access: the demo login (`docs/STORE.md` "Reviewer access", needs `DEMO_ENABLED=true`)
   - Data safety: the answers table in `docs/STORE.md`
   - Content rating, Target audience (18+, not for children)
   - Account deletion URL (the in-app Settings deletion, plus the support email)
6. **Store listing**: everything is ready in `docs/store/`. Copy the text from `listing.md`, then upload
   `icon_512.png` (app icon), `feature_graphic_1024x500.png` and the phone screenshots in `screenshots/` (1080×1920,
   demo farm). To retake them after UI changes: `E2E_TEST=store_screenshots bash frontend/tool/e2e_android.sh`.
7. **Testing, then Internal testing**: create a release and upload the `.aab`. Turn on **Play App Signing** when
   asked. Add your own Gmail as a tester, install it from the opt-in link and check sign-in, offline sync and a
   push notification.
8. **Closed testing**, if it's a Personal account: 12 testers for 14 days, e.g. the pilot farm's staff and
   friends. **Production**: create a release, upload or promote the same `.aab`, then send it for review.
   The first review takes a few days.

**Every release after this:** raise `version:` (the number after `+` must always go up), build, upload to
Internal testing, check, then promote to Production. If an old version must stop working, raise `APP_MIN_VERSION`
in `.env.prod` once most phones have updated.

### iPhone: App Store (later)
The repo has no `frontend/ios` folder yet. You need:
- a Mac with Xcode, or a macOS build service such as Codemagic
- an Apple Developer account (US$99 a year)

Then, on that Mac:
1. Run `flutter create --platforms=ios .` in `frontend`.
2. Set the bundle id `com.zenoagri.app`.
3. Add an iOS app in Firebase and upload an APNs key there (for push).
4. Archive in Xcode, upload to App Store Connect, and test with TestFlight.
5. Fill in the privacy label from the same `docs/STORE.md` table, then send it for review.

Until then, iPhone users use the web app from the home screen.

**Check:** the pilot farm's phones have the app, from Play internal testing or as the home-screen web app, and
can sign in.

---

## Part 9: The first client, from first call to "they use it daily"

### Before you meet them
- Pick a **pilot**: one farm, a motivated owner, ideally a crop you understand. Offer it free or cheap for
  60–90 days in exchange for weekly feedback. Agree on this in writing (a WhatsApp confirmation is fine).
- Turn on the **demo org** so you can show the app without touching real data: set `DEMO_ENABLED=true`
  and `DEMO_PASSWORD=<12+ chars>` in `.env.prod`, then run `infra/scripts/deploy.sh`.
  Sign in as `demo.reviewer` on a phone and rehearse the 10-minute tour: map, today's tasks,
  record an activity offline, harvest lot, cost per kg report.

### Meeting 1: discovery (1 hour, at the farm if possible)
Write down:
- Legal or business name, owner name(s), and whether partners or brothers are co-owners. Each owner gets a login.
- Farms, blocks, fields and plots, with rough acreage (sketch them; you'll draw the schematic map from this).
- Crops and seasons now running, and which registers they keep today (notebook, Excel, WhatsApp).
- People: who manages, who supervises, who records work, who handles money.
  Map each one to a role template (Partner, Manager, Supervisor, Field worker, Accountant, Storekeeper, Viewer).
- Phones: Android version, connectivity at the fields (the offline mode matters here), language (English or Hindi).
- The top 3 questions they want answered (e.g. "what did this plot cost me per kg?", "which worker is owed what?").

### Paperwork
- Pilot agreement or order form referencing the Terms at `/terms.html`.
- The owner accepts Terms and Privacy at first sign-in (the app records consent and the version).
- A **data processing note**: they're the data fiduciary for their workers' data, you're the processor.
  The template is in the legal pages, and your lawyer should confirm it.

### Enrolment (you, in the Admin panel, about 15 min)
1. **Admin, Enrol farm**: org name, a short **org code** (e.g. `patilfarms`; usernames become
   `patilfarms.ravi`, so keep it short and lowercase, because it can't be changed casually), country India, plan.
2. Create the owner login(s). The panel issues a **temporary password**, and the owner must change it at first sign-in.
   Give it to them in person or by phone call, not in a group chat.

### Onboarding session (2–3 hours, at the farm, with the owner)
1. Install: Android, from the Play Store once it's published (see `docs/STORE.md`). Until then, use the web app
   `app.zenoagri.com`, which they can **"Add to Home screen"** as a PWA. Owner signs in and changes the password.
2. **Together, build the structure**: farms, then blocks, fields and plots on the schematic map, then the plant grid
   for orchards. This is the "where" spine. Get it right first, because everything hangs off it.
3. Owner creates **members** with the right role templates and scope (e.g. a supervisor limited to Block A).
   Have each member sign in on their own phone in front of you.
4. Enter **opening data only**: current crop batches, current stock of inputs, list of workers, opening
   balances if they want money tracking. Don't migrate years of history; start from today.
5. Record **one real activity each** (spraying, irrigation, attendance) so every user has done it once,
   including once with mobile data switched off to show offline sync.
6. Agree on the **daily habit**: who records what, when (e.g. supervisor logs activities and attendance every
   evening), and who reviews weekly.

### First 30 days
- **Day 1–7**: call every 2–3 days. Check in the Admin panel (metadata only) that records are arriving.
  Fix confusion immediately.
- **Week 2**: show the owner their first report (cost per plot, worker ledger). This is the moment they see value.
- **Week 4**: review meeting. What's annoying, what's missing, what they'd pay for. Log every request as a GitHub
  issue. Fix bugs fast and push features through the normal milestone flow.
- Ask for a **testimonial and a referral** to one neighbouring farm once they're happy.

### Support routine
- `support@zenoagri.com` and one WhatsApp number. Never ask clients for their password. Support staff can reset
  an owner's password and view farm metadata only (that's how the roles are designed).
- Password reset for members: the owner (or a member with `members.manage`) does it in the app.
- Account or data deletion requests: in-app (Settings) or `app purge-user` (see `docs/compliance/COMPLIANCE.md`).

---

## Part 10: Every release after this

```powershell
# on main, after task test + task lint pass
git tag v0.2.0; git push --tags          # then approve the deploy in GitHub Actions
```
- Rollback: `ssh deploy@<VPS_IP>`, then `cd ~/app && TAG=<previous sha> infra/scripts/deploy.sh`.
  Migrations are forward-only, so write them so the previous release still runs.
- Before a risky release, take a Hostinger snapshot and run `infra/scripts/backup.sh` by hand.
- Force mobile users to update: raise `APP_MIN_VERSION` in `.env.prod` and redeploy.

## When to upgrade the server
**Measured capacity** (2026-12-13, `infra/k6/capacity.js` on a 1-core, production-mode replica with the demo farm,
realistic screen mix incl. 10 % writes):

| Load (screens/s) | Typical screen | 95 % of screens under | State |
|---|---|---|---|
| up to 38 | 5 ms | 75 ms | comfortable |
| 46 | 6 ms | 180 ms (1 % over 1 s) | the knee: plan the upgrade here |
| 54 | 30–430 ms | 1.5–4 s | saturated, queues grow until requests time out |

Postgres is the bottleneck (it uses about 90 % of the one core at saturation, the API about 10 %). Memory is not:
the whole stack used about 0.6 GB of 4 GB. A Hostinger vCPU is shared and probably slower than the laptop core
used here, so budget about **25 screens/s** until you've re-run the test on the real server:
`docker run --rm -i --network host -e BASE_URL=https://app.zenoagri.com -e DEMO_PASSWORD=… -e PEAK=64 -e STEP=40 grafana/k6 run - < infra/k6/capacity.js`
(run it off-hours, with the demo org on; it adds "load test" activities to the demo farm, so run `app demo-reset` after).

In people: someone actively using the app opens a screen every 15–30 s, so 25 screens/s is about **500 people
tapping at the same moment**. With roughly 5 app users per farm and about 2 of them active together at the evening
peak, that's on the order of **200 farms** before KVM 1 feels slow. Things that eat into this: video
compression on the worker (it shares the one core), nightly report jobs, backups, and very large farms with years of
history.

Move to **KVM 2** (2 vCPU / 8 GB, an in-place upgrade in hPanel) when Postgres shows above 70 % CPU in
`docker stats` during the evening peak, or uptime-monitor response times creep above 300 ms.

## Quick troubleshooting
| Symptom | Look at |
|---|---|
| Site doesn't load / Cloudflare 52x error | `docker compose … ps`, `logs caddy`, hPanel firewall, SSL mode = Full (strict) |
| Certificate error on first start | `app` record must be **grey** until Caddy has its certificate (`logs caddy`) |
| API won't start after a config change | `logs api`, which names the bad or missing env var |
| Emails not arriving | Brevo logs, SPF (only one record), DKIM, `logs worker` |
| Upload fails | R2 CORS origin, `S3_*` values, browser console |
| Disk full | `docker system prune`, `du -sh /var/lib/docker` |
