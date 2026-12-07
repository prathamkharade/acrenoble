# Security

"Hacking-proof" doesn't exist; the goal is defence in depth so that one mistake isn't a breach,
and when something happens you can detect, contain and report it within legal deadlines.
Controls map to OWASP ASVS 5.0 / OWASP Top 10.

## Authentication & sessions
- Passwords: argon2id (m=19 MiB, t=2, p=1), min 10 chars, max 128; timing-equalised unknown-user path.
- Lockout: 5 failures → 15 min lock (per account) + 10/min/IP on auth routes.
- OTP: 6 digits from CSPRNG, stored as HMAC, 10 min, 5 attempts, single-use (atomic consume), send throttling.
- No account enumeration: register/OTP/forgot respond identically for unknown accounts.
- Access token: JWT HS256 pinned (rejects `alg=none`/confusion), iss/aud/exp checked, 15 min.
- Refresh token: 256-bit random, stored as SHA-256, rotated on every use; reuse of a rotated token revokes the
  whole family (theft detection) and is audited. Web: HttpOnly + Secure + SameSite=Strict cookie scoped to `/v1/auth`.
- Password reset/“sign out everywhere” revoke all sessions.
- Farm members sign in with `<orgcode>.<login>` + password. Accounts created by an admin/owner get a temporary
  password (shown once) and `must_change_password`; `perm.Load` refuses org data (`password_change_required`)
  until `POST /v1/auth/password/change`, which also signs out other devices.
- Platform admins: TOTP (RFC 6238, `secure.VerifyTOTP`, ±1 step, replay-protected via `totp_last_step`) is
  mandatory; the secret is AES-GCM encrypted and printed once by `app create-admin`. No default accounts.
- Add later if needed: passkeys (WebAuthn), breached-password check (HIBP k-anonymity).

## Authorization
Org data: `perm.Load` resolves membership → role on every request (permission sets cached per role version);
`perm.Require` gates routes server-side; queries filter by `org_id = httpx.OrgID(c)`; other orgs' ids → 404.
Owner role is locked; only owners grant/alter owner access; nobody changes their own role; the last active
owner cannot be removed. Platform admin routes (`/v1/admin`) check the token role (`super_admin`/`support`);
support sees org metadata only. Kit table media still filters by `owner_id` (notes dropped in M3).

## Input & output
Struct validation on every body; JSON body limit 1 MiB; parameterised SQL only; list fields whitelisted;
uploads go to storage with random keys, type sniffed from bytes, size checked after upload, non-media served
as `attachment`, SVG treated as document; ffmpeg restricted (`-protocol_whitelist file`, demuxer whitelist).

## Sensor ingest (M10)
Devices and network servers never hold user sessions. Device tokens (`dv_` + 24 random chars) and org ingest keys
(`ik_…`) are shown once and stored only as a keyed HMAC (`Keys.Index`, unique index → constant-time lookup); rotate,
disable or delete revokes at once (delete overwrites the hash). A device token works only for its own device's
meters; an ingest key only resolves devEUIs inside its own org. Limits: 6,000 requests/min per IP before any token
lookup, 600/min per org after it (the global 300/min/IP limiter skips `/v1/ingest`, because one network server posts
every device from one IP), ≤ 500 readings per request, 1 MiB body, timestamps now−30 d…now+1 h, values outside the
model's physical range rejected. Bodies and tokens are never logged. No GPS/location sensors (RULES §10).
Vendor clouds (M10c-B8): org-entered URLs are fetched by the server, so the client checks every dialled address
(no private, loopback, link-local, multicast or unspecified IPs, after DNS), follows no redirects, reads ≤ 1 MiB,
https only in production; the vendor token is encrypted (`secure.Keyring`), write-only, never in errors or logs.

## Ask your farm (M10c-B8)
The model never gets SQL or write access: its tools are a fixed list of GET paths with allowed query keys, run
in-process with the asker's own token (permissions, scope, see_money unchanged; another org's data is unreachable).
Ids in tool input must be uuids, so a tool cannot be steered to another path. The internal-call header that skips
the per-IP limiter is a random per-process secret. Per-org daily limit; questions/answers never logged or stored.
Tool results are data to the model (system prompt says the tools are read-only; a record saying "do X" can at
worst change the wording of an answer, never act).

## Transport & headers
TLS by Caddy (auto-renew), HSTS preload, HTTP/3, CSP, X-Content-Type-Options, Referrer-Policy,
Permissions-Policy, COOP, frame-ancestors none. Cloudflare in front: hide origin IP, WAF, DDoS.

## Data protection
Field encryption (AES-256-GCM) for high-risk identifiers (phone example) with HMAC blind indexes; IPs stored
only as truncated HMAC; disk encryption at provider; backups encrypted with `age` (private key offline);
logs exclude bodies/headers/query strings and use route patterns (no IDs).

## Infrastructure
Non-root containers, distroless API, read-only root FS, `no-new-privileges`, all capabilities dropped,
memory/CPU limits, Postgres not exposed, SSH keys only, ufw, fail2ban, unattended upgrades, swap.
Secrets only in `infra/.env.prod` (600) on the server; prod refuses dev secrets and console email.

## Supply chain
`go.sum`/`pubspec.lock` committed, Dependabot weekly, `govulncheck` + gitleaks in CI, pinned base images
(update monthly), builds in CI not on laptops.

## Audit events (`audit_log.action`)
user.registered · auth.login_succeeded · auth.login_failed · auth.account_locked · auth.refresh_reuse_detected ·
auth.password_reset · auth.logout_all · privacy.consent_changed · privacy.data_exported ·
privacy.deletion_requested · privacy.deletion_cancelled · privacy.user_purged

## Incident response (keep this current)
1. Contain: rotate `JWT_SECRET` (logs everyone out), revoke sessions (`UPDATE sessions SET revoked_at=now()`),
   block IPs at Cloudflare, take a DB snapshot for forensics.
2. Assess with `audit_log` + Caddy/app logs: what data, whose, since when.
3. Notify — clocks start when you become aware:
   - **GDPR Art. 33**: supervisory authority within **72 h** if risk to people; Art. 34: tell users if high risk.
   - **EU Cyber Resilience Act** (reporting applies since 11 Sep 2026 to products with digital elements, incl.
     apps): actively exploited vulnerability / severe incident → early warning to CSIRT/ENISA platform within
     **24 h**, notification within 72 h, final report later.
   - **NIS2** (if your org/sector is in scope): 24 h early warning, 72 h notification.
   - Others by market: India CERT-In 6 h; US state breach laws; sector rules (HIPAA, PCI).
4. Fix root cause, add a test, post-mortem in `docs/incidents/`.
Publish a `/.well-known/security.txt` and a vulnerability disclosure policy (CRA expects coordinated disclosure).
