# Cost engineering

Prices change — re-check before buying. Figures below were checked November 2026.

## Starting stack (≈ €6–12 / month)
| Item | Choice | Cost |
|---|---|---|
| Server | 1 VPS, 2 vCPU / 4 GB, **India region (Mumbai, else Bengaluru)** — decision in `docs/APP.md` (latency on rural 2G/3G, "data stored in India"). Pick the cheapest with ≥ 4 GB RAM at purchase time (e.g. DigitalOcean BLR1, Vultr/Linode/AWS Lightsail Mumbai, OVH Mumbai); ≈ ₹500–1,000/month more than an EU box | ≈ ₹1,000–2,000 |
| CDN/DNS/TLS/WAF | Cloudflare Free | €0 |
| Object storage | Cloudflare R2: 10 GB-month free, then $0.015/GB-month, **no egress fees** | €0–2 |
| Email | Brevo free (300/day) or Resend free (3,000/month) to start; Amazon SES at volume (~$0.10–0.16 per 1,000) | €0 → cents |
| SMS | Only where needed; email/WhatsApp codes first. Restrict countries | per message |
| Backups | R2/B2 bucket, compressed+encrypted dumps | < €1 |
| CI/CD | GitHub Actions (free minutes for public repos; private repos have a monthly allowance) + GHCR | €0 |
| Monitoring | UptimeRobot/Better Stack free uptime checks; `docker stats`; Sentry/GlitchTip free tier if needed | €0 |

The stack is provider-agnostic (any VPS with Docker); prices were not re-checked for India in M11 — compare at
purchase time. R2 with the APAC location hint for files and backups. ARM VPSes need
`linux/arm64` images (one line in `.github/workflows/deploy.yml`).

## Why it stays cheap
- **One binary, one database.** No Redis, Elasticsearch, Kafka, Kubernetes, or managed services to pay for.
- **Go**: ~20–40 MB RAM idle API; thousands of req/s on 2 vCPUs.
- **Files never touch the server**: presigned uploads/downloads; R2 has zero egress (the usual cloud bill killer).
- **Compression everywhere**: media (60–90% smaller), brotli for the web app, WebP thumbnails → less storage *and* less bandwidth.
- **Cloudflare caches** the static Flutter web build at the edge.
- **Builds run in CI**, not on the 4 GB server.
- **Cursor pagination + indexes** keep DB CPU flat as data grows.
- **Retention jobs** delete what you don't need (compliance *and* storage).
- **Background jobs in Postgres** (no queue service).

- **Ask your farm** (optional): Claude API is pay per token; each question is a few requests (tools). Cap it with
  `ASK_DAILY_LIMIT` (per org per day, default 50) and watch `ask_usage` (input/output tokens per org per day).
  Off entirely when `ANTHROPIC_API_KEY` is empty.

## M11 audit (2026-12-08)
- One API + worker process pair, Postgres and Caddy fit in 4 GB; the heaviest single request is the 50k-plant
  grid (generated and packed in one call, M2) and the demo reset (≈ 6 s of in-process API calls once a night).
- Periodic jobs are hourly or slower except `sensors.commands` / `sensors.vendor_poll` (every minute, cheap when
  nothing is due) — no external calls unless a key is set (OWM 2 fetches/day per weather point, FCM, Claude).
- Paid per use, all capped or off by default: SMS (`SMS_PROVIDER`), Claude (`ASK_DAILY_LIMIT`), OWM (free tier
  covers 2 fetches/day per shared ≈ 11 km point).
- Web build size budget: `frontend/tool/size_budget.sh` (run in CI after the web build).

## Storage does not grow with one farm
- Files: capped per farm by its plan (free 200 MB ≈ $0.003/month on R2; R2's free 10 GB covers ~50 full free
  farms). The cap is re-checked against the real uploaded size; abandoned uploads are swept daily (`docs/MEDIA.md`).
- Sensor data: raw readings are kept `RawDays`, then only one row per meter per day (`reading_daily`).
- Housekeeping: finished jobs 7 days, OTPs 1 day, idempotency keys 24 h, old sessions 30 days, audit log
  `AUDIT_RETENTION`. Backups: 14 daily + 8 weekly, zstd-compressed.

## Cost traps to avoid
SMS OTP at scale (use email codes / WhatsApp / passkeys; enable SMS fraud protection), egress from
S3/GCS (use R2), managed databases early (€15–50+/month), serving video originals, logging everything forever,
over-provisioning "for scale" before metrics say so.

## When to spend more (in order)
More RAM on the VPS → separate worker VPS → managed/dedicated Postgres with PITR → multiple API nodes. See
`docs/ARCHITECTURE.md#scaling-ladder`.
