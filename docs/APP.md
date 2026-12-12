# APP — AcreNoble (farm management system)

Name is configurable: `brand.yaml` is the single source, and `task brand` writes it into env files, web, Android,
iOS and backend (see RULES.md §14). Code never hard-codes the name. Package id `com.acrenoble.app` cannot be
changed after store release, but users never see it.

Detail docs (open only the part a milestone needs): `docs/app/DATA_MODEL.md` (every table, field, PII, index,
filter, offline) · `docs/app/RULES.md` (permissions, approvals, update frequency, metrics, anomalies, sensors,
framework changes, demo, cost guardrails). Source framework: `farm_framework.md` (25 categories → 14 modules).

## Summary
One app (web, Android, iOS) that runs a farm business as one connected system instead of 25 registers.
Everything hangs off two spines: **where** (Farm → Block → Field → Plot → Row → Plant, drawn on a schematic
map and a seat-map plant grid) and **what happened** (one Activity ledger: who did what, where, when, with
which inputs, labour, machine hours, water and energy, and at what cost). Harvest lots, stock, money and
reports are computed from those two spines, so cost per kg, water per kg, traceability to the plant, and
year-on-year comparison need no extra data entry. Our team (platform admins) enrols farm businesses. Each owner
creates their own members and roles from on/off permission toggles, so the same app fits one farmer, two
brothers, a family or a 200-acre company with a reporting chain. India first (INR, acres/local units, Hindi),
with country-driven settings so other countries only need reference data. No GPS or location capture, no bank
details, no photos of people. Data is entered by hand today. A full sensor network (LoRaWAN) plugs into the
same readings model. Every module is optional: a farm that never records livestock, energy or anything else
still gets every report that its existing data supports (RULES.md §3).

## Roles
| Who | How they sign in | Can do |
|---|---|---|
| Platform super_admin / support / catalog_editor | username + password + TOTP (mandatory) | super_admin: everything incl. admin users and plans. support: enrol farms, reset owner passwords, view farm *metadata* only. catalog_editor: lookup lists, shared catalogue, approval queue, merges, countries/units |
| Farm owner(s) (≥1 per org, several allowed for brothers/partners) | username `<orgcode>.<name>` + password; admin issues a temporary password and the owner must change it at first sign-in | everything in the org; cannot be restricted |
| Member (manager, supervisor, worker, accountant, storekeeper, family…) | same; owner (or a member with `members.manage`) creates the account and resets its password | whatever their org role allows: toggles per module × action (view/create/edit/delete/approve/export) + "see money amounts" + scope (all farms / chosen farms, blocks, fields) + record visibility (all / assigned to me) |
| People without login (labourers, contractors, buyers, suppliers) | — | records only; can later be linked to a login |
Role templates seeded per org (editable, deletable): Partner, Manager, Supervisor, Field worker, Accountant,
Storekeeper, Viewer. Members have `reports_to` (approval routing, team views) and cover/backup persons.

## v1 scope (milestones M0–M11) and NON-goals
In: multi-tenant orgs and roles; admin panel (enrolment, plans/limits, lookups, shared catalogue with approval
queue and merge, countries/units); farm structure and schematic map editor; plot plant grid with bulk marking;
crop batches; activities/tasks with assignment, deadline, priority, status and recurrence; scouting
observations; inventory and purchases with approvals; workers, attendance and the worker money ledger; expenses,
budgets, payments; harvest lots, grading, storage, sales and traceability/recall; machinery and maintenance;
water sources, irrigation, energy/solar meters and readings; weather (manual plus OpenWeatherMap forecast);
soil and water tests; documents vault; SOPs/knowledge/lessons; waste; ecology; certifications/inspections;
risks/incidents; cover plans; nightly metrics, YoY comparison, anomaly flags, alerts, "Ask your farm" reports;
global search; offline daily field work; sensor ingest API and simulator; demo account; English and Hindi.
NON-goals v1: livestock/dairy/poultry/grazing (tables reserved, milestone M12), GPS/maps/satellite/drones,
device location permission, in-app payments, bank/UPI/ID numbers, photos of people, SMS/OTP login,
statutory payroll (PF/ESI/TDS), GST/VAT returns filing (the M13 double-entry ledger gives tax ledgers and
exports, not returns), users in more than one org, AI chat, a farmer-to-farmer marketplace,
CCTV (the visitor register is in M13), buying sensor hardware for farmers (we integrate and recommend), live
collaborative editing.

## Entities (summary — full fields in `docs/app/DATA_MODEL.md`)
All org data carries `org_id` and the provenance columns (`created_by/at`, `updated_by/at`, `source` =
measured|estimated|sensor|import|calculated, `device_time`, `version`, soft-delete `deleted_at`). PII column:
T1 = protected plain, T2 = AES-GCM encrypted. Basis: contract with the org. Retention: org lifetime + grace,
unless noted.
| Module | Tables | Personal data | Offline |
|---|---|---|---|
| Platform | countries, regions (state/district, no user location), units, lookup_lists/values, catalog_items, plans | none | read cache |
| Tenancy | orgs, users (+username), memberships, roles, approval_rules, approvals, record_history | users.name/username/email T1, phone T2; org.name T1 (may be a person) | read cache |
| Structure | farms, blocks, fields, plots, plants, features (wells, buildings, tanks…) | none | read + mark plants |
| Crops | crop_batches, batch_areas, stage_logs, observations | none | yes |
| Work | activities (+ lines: inputs, labour, machine, resources), schedules | assignee refs | yes |
| Stock & buying | items, stock_moves, parties, purchases (+lines) | party contact name T1, phone T2 | issue/receive yes |
| People & money | people, attendance, worker_ledger, expenses, payments, budgets, finance_records | people.name T1, phone T2, wage/ledger amounts T1 (financial) | attendance, ledger, expenses yes |
| Harvest & sales | lots, lot_sources, lot_moves, sales (+lines), market_prices | buyer via parties | harvest yes |
| Assets & resources | assets, maintenance_plans, meters, readings (partitioned), devices, weather_daily, soil_tests, water_tests | none | readings yes |
| Knowledge & risk | documents, attachments, knowledge (sop/protocol/manual/training/lesson), training_records, cover_plans, absences, waste_records, ecology_records, certifications, inspections, risks, incidents | incident description T1 (no medical details), absences T1 | waste/ecology/incidents yes |
| Insights | metric_facts (nightly rollups), alerts, search_index | none | last loaded |
| M13 business & site | accounts, journal_entries/lines, fiscal_periods, finance_records, loans, loan_installments, rfqs, quotes, purchase receipts, vendor_reviews, trips, trip_loads, nursery_batches, incident_impacts, utility_bills, market_prices, visits | visits.name T1, phone T2, id-less; trip driver via people | visits, trips, nursery, prices yes |
Every list has search, filters and sorts as listed per table in DATA_MODEL.md, plus one global search box
(plants by code, people, fields, items, lots, documents, tasks).

## Screens & navigation
Farmer tabs (`destinations`): **Today** · **Farm** · **Work** · **Money** · **More**. A "+ Record" button on
every tab opens one quick sheet: activity, harvest, observation, expense, give/receive money, attendance, reading.
- Today: due and overdue tasks for me or my team, open alerts (with reason and fix link), weather, a short
  "since yesterday" summary, and the "Ask your farm" question list (curated questions, each opening a ready report).
- Farm: all-farms cards → farm schematic map (blocks/fields/plots/features, zoom to drill down, breadcrumb) →
  plot seat-map grid (colour by status/health/yield/flag, tap or drag to select, bulk actions) → plant page
  (timeline, yield by season, YoY). The editor works in the same screens behind an "Edit layout" switch.
- Work: tasks (list/board/calendar), activity log, crop batches, harvest lots, schedules.
- Money: worker balances (one-tap Give / Received / Pay wages), expenses, purchases, sales, receivables and
  payables, budgets vs actual, costs per crop/field/unit.
- More: Stock, Assets, Water & energy, Weather, Tests, Documents, Knowledge, Waste & ecology, Compliance, Risks,
  Reports, Members & roles, Approvals inbox, Settings. Items the user's role hides are not shown.
- Admin shell (platform roles only, `/admin`): Farms (enrol, plan, limits, suspend, reset owner password),
  Catalogue (search, edit, approve queue, merge duplicates), Lookup lists, Countries & units, Plans, Admin
  users, Audit log.
Large-farm display rule: always aggregate first (farm → block → field tiles with KPIs and badges) and render
plant-level detail only for the visible plot. Grids switch to a heat-map level of detail when cells are
smaller than 4 px. Nothing relies on colour alone.

## Compliance delta (COMPLIANCE.md rows that apply)
- **India DPDP Act 2023 + Rules 2025** (most duties commence 13 May 2027 — build for them now): notice +
  consent at owner onboarding; for labourers/members the **org is the data fiduciary and we are its processor**
  (DPA clause in terms); breach notice to users and to the Board (detailed within 72 h); keep processing logs
  ≥ 1 year (`AUDIT_RETENTION=400d`, record_history ≥ 1 y); erasure when purpose ends. Members must be 18+
  (the owner confirms when creating an account), so no parental-consent flow is needed.
- **Minimisation (your rules)**: no location permission, EXIF/GPS stripped (kit already), no bank/UPI/ID
  numbers, no photos of people (upload UI warns; image kind allowed only on non-person entities), no
  addresses. Per farm, the owner may type a village/city (optional). It is geocoded once by OpenWeatherMap to a
  shared, rounded weather point (≈11 km grid). Only that point id is stored on the farm. Fallback: district.
  The privacy notice says this.
- **Financial records**: worker ledger, purchases, sales and expenses are business records. On org deletion,
  export is offered first; after the grace period everything is purged (we are a processor, not the books of record).
- **App stores**: in-app account deletion (member: owner deletes; owner: org deletion request with 30-day
  grace); privacy labels from DATA_CATALOG; reviewer demo credentials (M11).
- **Data Act / IoT** (if EU later): sensor readings exportable per org (CSV/JSON export in M8/M10).
- Not applicable v1: special-category/health data (incidents store no medical details), children, payments/PCI,
  AI Act, DSA (no public user content).
- **Hosting decision: India (Mumbai, else Bengaluru) VPS**, 2 vCPU / 4 GB, cheapest provider at purchase time.
  Round-trip latency is about 15–30 ms from Indian cities vs 45–70 ms from Singapore, which matters on rural
  2G/3G where every sync round-trip counts. "Data stored in India" also earns trust and makes us ready for any
  sector localisation rule. The price difference is ~₹500–1,000/month. R2 (APAC hint) for files and backups,
  Cloudflare in front.

## Public repository
Public on GitHub, **all rights reserved** (`LICENSE`, no reuse, no outside PRs). Security is never by obscurity:
secrets only via env, production refuses known sample secrets, no real data or credentials in git, no
default admin account, server-side authorisation tested per milestone, permissive dependencies only.
Full rules: RULES.md §15. Vulnerability reports: `SECURITY.md` (GitHub private reporting).

## Build plan (one milestone per session: implement → check → commit → `/clear`)
| # | Milestone | Runnable check |
|---|---|---|
| M0 | branding (AcreNoble, `brand.yaml` + `task brand`, theme RULES §14, Noto Sans + Devanagari); tenancy core: orgs, username login, memberships, roles + permission registry + scope middleware, platform roles + admin TOTP, provenance + record_history, countries/regions/units/lookups seed (IN), i18n en+hi scaffold; replace `owner_id` rule with `org_id` + `perm.Require`; `app create-admin` CLI; dependency licence check in CI | e2e: admin enrols org → owner forced password change → creates role without `money.view` → member gets 404 on money, other org's ids 404 |
| M1 | Admin panel: farms/plans/limits, lookup lists CRUD + merge, shared catalogue with private→pending→approved flow + merge, country settings applied to formatting | e2e: farmer adds a pesticide → visible only to its org → admin approves → second org sees it; renaming a lookup value shows up in old records |
| M2 | Farm structure: farms/blocks/fields/plots/features API + schematic map editor (auto treemap layout if nothing is drawn) + plot grid generator + plant registry + bulk mark (vacant/blocked/removed/replant) + sync pack | e2e + widget tests; perf test: 50k-plant plot renders and pans at ≥ 50 fps on a mid-range device profile |
| M3 | Crop batches, activities/tasks (assignee, deadline, priority, status, recurrence), observations, offline outbox for them; drop `notes` module | e2e: offline-created activity syncs once, with Idempotency-Key; task overdue appears in Today |
| M4 | Items, stock ledger, parties, purchases, approval engine (purchases, chemical applications, asset buys), input consumption from activities, PHI/REI checks | e2e: purchase over threshold needs approval; spray blocks harvest within PHI with reason |
| M5 | People, attendance, worker ledger (advances, repayments, settle/cross-off), expenses, payments, budgets | e2e: advance 5000 → repay 2000 → balance 3000, history intact; payment approval |
| M6 | Harvest lots (plot/row/plant sources, grades), storage, sales, receivables, trace (lot → plants, inputs, people) and recall view | e2e: sale line → trace returns plots/plants and every chemical application in the PHI window |
| M7 | Assets, maintenance plans, breakdowns; features as water sources; irrigation; meters + readings (manual); weather: manual + OpenWeatherMap (geocode village→district, shared weather points, 2 fetches/day) ; soil/water tests | e2e: maintenance due by hours generates task; reading rollup; weather job uses a stub client in tests |
| M8 | Insights: nightly metric_facts, cost/kg and resource efficiency with missing-data reasons, YoY compare, anomaly flags, alerts + FCM push, "Ask your farm", charts, global search, CSV export | unit tests for formulas/anomaly rules; e2e missing-area reason returned |
| M9 | Documents vault + attachments, knowledge/SOPs/training/lessons, cover plans + absences (auto-reassign), waste, ecology, certifications/inspections, risks/incidents | e2e: absence reassigns tasks to cover person |
| M10 | Sensors (all kinds, RULES §10): sensor-model catalogue with payload decoders, devices, device tokens, `POST /v1/ingest`, ChirpStack/TTN webhook adapter, rollups + raw retention, threshold alerts, device health, simulator CLI for every sensor kind | e2e: simulator posts soil moisture → reading + alert |
| M10b | Automation (later, after sensors run in the field): valve/pump commands via downlink with manual confirm, interlocks (tank empty, dry-run) and an audit trail | e2e with simulator |
| M10c | Backlog: every open TODO (2–31) closed, in batches B1–B9 below (one batch per session) | each batch: its tests + `task test` + `task lint` + Android e2e + screen matrix; B9 = full regression ×3 |
| M11 | Demo org + deterministic 3-season seed (regenerated nightly), reviewer account, store readiness, Hindi pass, perf/cost audit, deploy | `task test`, demo login smoke test, Lighthouse/size budget |
| M12 | Livestock, herd, dairy, poultry, grazing/fodder (framework 13–14), in batches B1–B6 below ("Start M12-B<n>") | each batch: its check + `task test` + `task lint` + Android e2e; B6 = full regression ×3 |
| M13 | Business & site: double-entry ledger, loans + finance records, procurement (RFQ/quotes/PO/GRN/vendor scores), trips + cold chain, nursery batches, weather damage, electricity bills, solar ROI, market prices, visitor register — batches B1–B8 below ("Start M13-B<n>") | each batch: its check + `task test` + `task lint` + Android e2e; B8 = full regression ×3 |

### M10c backlog plan (decided 2026-12-07; "Start M10c-B<n>")
Decisions (user, 2026-12-07): **FCM push** built fully, tested against a fake FCM server, off until a service
account is configured (`FCM_SERVICE_ACCOUNT` env + prod guard). **Ask your farm** = Claude API, server-side, opt-in per
org, model only calls read-only org-scoped query tools (no raw SQL), consent notice + COMPLIANCE.md row, off when
`ANTHROPIC_API_KEY` empty. **Plan expiry** = 14-day grace with banner, then writes → 402 `plan_expired` (reads, export,
data deletion still work; admins extend). **Self-signup** (`/auth/register`, OTP signup) removed.
- **B1 platform & security**: remove self-signup (4); plan expiry (10) + plan limits area/plants/storage (10);
  record_history monthly partitions (7); per-org ingest limit shared across API instances (30); write-scope checks on
  place tables, assets/meters/lab tests scope, attachment target visibility (27, 29); existing orgs' roles get new
  codes (11, 29 compliance); maintenance "today" in org zone (27); `skills` re-pointed by merges (25); licence check
  run (8); IN districts bulk seed from an openly licensed source (2).
- **B2 people & access UI**: members/roles screens, tabs/More hidden by `.view`, amounts hidden without see_money
  (5, 16, 20); Settings unit picker, area in the org unit (14); worker edit form, skills/job picker, "Pay wages" (25);
  absences without `members.view` (29).
- **B3 notifications**: device tokens + FCM push job + daily digest (28); pushes for sensor alerts, interlock stops,
  cover person (29, 30, 31); interlock stop opens an alert (31).
- **B4 activity lines, costs & rules**: multi-place records (17); activity inputs picker in "+ Record", labour/machine/
  energy/fuel lines + `activity_labour` → wage_earned (17, 21, 25, 27, 28); cost of production with labour/machine/
  energy + overheads share; metric_facts season/month; remaining alert rules (yield anomaly, input overuse, PHI/REI,
  attendance by 6 pm, worker balance, expiries, solar < 70 % median) + threshold editor (28, 30); lot → batch by date (28).
- **B5 stock, money, harvest**: stock moves offline via Outbox, transfer between stores, inputs returned when a done
  activity is deleted, unit conversion (21); purchase/party/approval-rule/manual move/payments/budgets/payables screens
  (21, 25); payments mix purchase + sale allocations, editable (25, 26); sales: multi-line form, discount/invoice,
  cancel, receivables, recall, split/move, lot merge, harvest stock moves, transport, returns, complaints, QR labels,
  plant source picker, offline sales (26); asset_purchase creates the asset (27).
- **B6 farm & work**: crop-batch, stage-log, schedule screens; task board/calendar, task edit; observation photos
  (17); offline-created tasks in Today (18); map add/remove vertex + free polygon drawing (14); bulk select by variety,
  colour by yield / last activity (15); plant page with timeline, yield by season, YoY (14, 28); tasks created after an
  absence starts go to the cover (29); weather events → incident suggestions; structured inspection findings (29).
- **B7 records, assets, sensors screens**: documents upload, certifications, inspections, risks, ecology, training,
  cover plans (29); asset detail/edit, maintenance plan editor, breakdown list, meter create, irrigation form, lab tests,
  water sources, depreciation/valuation (27); device edit/rotate/disable/delete, ingest keys, alert-bound editor,
  interlock editor, command history, sensor + insights charts, YoY (28, 30, 31); admin screens for countries/units/
  regions/plans + catalogue item edit (12); readings + reading_daily in `/v1/export` (Data Act) and late manual
  readings rolled up (30).
- **B8 integrations & AI**: Ask your farm (decision above); vendor-cloud pollers (configurable HTTP/JSON adapter for
  solar inverters + pump starters, with commands for starters) (30, 31); per-device downlink key; timed stop-interlock
  evaluation (31); OWM: plan check + live call when a key is supplied (27).
- **B9 battle test**: Android e2e extended to every new screen, screen matrix for every new screen/dialog, API e2e for
  every new endpoint, browser e2e in CI, `flutter run --profile` frame timing on the emulator (13), full regression
  ×3. Not possible here (stays open, said plainly): iOS (no macOS), real LoRaWAN/valve/pump hardware, a mid-range
  physical phone, live FCM/OWM/Claude calls without the user's keys.

- **B10 work & records** (decided 2026-12-07 after B9): recall screen (`/v1/recall`); in the app instead of API-only:
  add lines to an existing task, energy/fuel lines in "+ Record", stock-item picker on Record lot, knowledge
  `doc_ids` + inspection `corrective_ids`, catalogue attrs/parent in admin; offline (Outbox) for task/batch/schedule
  edits, asset/breakdown/plan/lab-test writes, purchase receive, payments, record screens; plot picker in irrigation,
  unit picker in the "+ Record" inputs picker, per-batch chart, pack units ("bag of 50 kg") + density conversion.
- **B11 scope, rules & platform**: farm scope for people, attendance, sale complaints; list filters match any place
  of a multi-place record; `/v1/work-sync` carries targets + lines; rules "repeated disease on a plant ≥ 3 seasons" and
  "yield below peers (crop + variety)"; input overuse vs catalogue dose per area; region rename/delete; admin plan
  limits in the org unit; monthly readings partition job; refund linked to its return; revoked refresh → 401 (not
  409); media storage behind an interface with a fake in tests (all media routes really tested); lot label printing
  (`printing`, Apache-2.0) and in-app QR scanner (`mobile_scanner`, BSD-3) — both approved by the user; web push
  (service worker + VAPID, off until `VAPID` keys are set, prod guard); cover-person push for trigger-reassigned
  tasks + absence `reassigned` count; inspection page as a router route; ecology catalogue subject picker; Ask refusal
  fallback. Ends with: every TODO in Progress closed except the "not possible here" list, and full regression ×3.
  Rule (user, 2026-12-07): **no open TODOs before M11** other than hardware, iOS, physical phone, live keys, first CI run.

### M12 plan (decided 2026-12-08; "Start M12-B<n>"; spec in DATA_MODEL "Livestock" + RULES §16)
- **B1 animals & groups**: migration (animal_groups, animals, animal_events base), catalogue species/breeds seed (IN:
  cattle, buffalo, goat, sheep, poultry, pig), `livestock.*` permissions + existing roles get them, module switch,
  feature types shed/coop/pasture, Flutter Animals tab (list, group list, animal page with timeline, add/edit,
  bulk add flock), offline via Outbox, search index, export. Check: API e2e create group → animals → move → sell/death
  exit; scoped member and other org → 404; module off hides it.
- **B2 health & breeding**: events health + breeding, drug labels with milk/meat withdrawal, vaccination/deworming
  schedules, breeding chain with expected birth and birth → offspring. Check: treatment with 3-day milk withdrawal →
  that animal's milk is withheld; birth creates calf with dam.
- **B3 production**: production_records (milk am/pm, eggs, weights), bulk milking screen offline, daily lots →
  sales/trace, animal sale through sales. Check: milking offline syncs once → daily lot → sale; withheld milk not in lot.
- **B4 feed, fodder & grazing**: feed via activity inputs on groups, rations (template activity + schedule), fodder
  crop batches → fodder stock, grazing moves + pasture rest. Check: feed cost per litre with missing-data reason.
- **B5 insights, alerts, sensors, demo**: RULES §16 metrics + alerts, collar/milk-meter/barn sensor models in the
  simulator, demo org gets a small dairy + layer flock, Hindi strings, DATA_CATALOG/COMPLIANCE check. Check: unit
  tests per formula/rule; simulator collar spike → heat alert.
- **B6 battle test**: Android e2e + screen matrix for every new screen, API e2e for every new endpoint, full regression ×3.
Decided (user, 2026-12-08): animals can be kept **animal by animal for every species, poultry included** (like plants
in a plot), at any flock size (no cap); a flock may also be kept as a count. Open questions for the owner (defaults
used until answered): pig/fish in scope (default: pig yes, fish no); milk sold to a dairy co-op via daily slips (default: buyer party +
daily sale, no co-op integration).

### M13 plan (decided 2026-12-11; "Start M13-B<n>"; spec in DATA_MODEL "M13" + RULES §17)
Fit with what exists (checked 2026-12-11): `finance_records` and `market_prices` were in the docs and the permission
registry but **never built** (no migration) — M13 builds them. Purchases already have status `ordered` and parties a
manual `rating`; sales hold `transporter_id`/`vehicle_no` inline; incidents have `kind=weather`; meters have
`electricity`/`solar`/`cold_store`. M13 extends these instead of duplicating them.
- **B1 double-entry ledger core**: chart of accounts (IN template seeded per org, editable, system accounts locked),
  journal entries/lines (balanced, immutable, reversal-only), `internal/ledger.Post` called in the same tx by every
  money write (purchase received/paid, sale confirmed/paid/returned, payment, expense, worker ledger, stock
  damage/adjust at cost, asset buy + depreciation job), manual journals with approval kind `journal`, fiscal periods
  with lock, backfill command for existing orgs (idempotent by source ref), trial balance / P&L / balance sheet /
  account ledger / cash & bank book, CSV + Tally-style export. Check: every existing e2e money flow leaves the trial
  balance at zero difference; backfill twice = same entries; locked period rejects a back-dated write (`period_locked`).
- **B2 loans & finance records**: `finance_records` (insurance/subsidy/scheme/tax, due reminders), `loans` (lender
  party, principal, rate, flat/reducing/EMI, tenure, moratorium) → generated `loan_installments`; disbursement and
  repayment are payments allocated to installments, split principal/interest in the ledger; prepayment re-schedules;
  overdue alert. Check: 1,00,000 at 12% reducing 12 months → schedule sums match; part-payment then prepayment
  re-schedules; interest posts to expense, principal to liability.
- **B3 procurement**: purchase requests → RFQ to several suppliers → quotes (lines, price, tax, delivery days,
  terms) → comparison grid (landed cost per unit, best per line) → award → purchase order (`po_no`, printable PDF,
  expected_on) → partial goods receipts (GRN, qty accepted/rejected) → invoice → payment; vendor reviews per receipt
  (on-time, quality, price, 1–5) auto-filled from delivery date and rejects, party score = weighted rolling average
  (replaces the manual-only rating; manual stays as an override note). Check: 3 quotes → award lowest landed →
  PO → two partial GRNs → late delivery lowers on-time score.
- **B4 trips & cold chain**: `trips` (vehicle asset or hired transporter party, driver person, route from/to,
  planned/departed/arrived, odometer, fuel, freight cost, status) + `trip_loads` (sale lines, lots, purchases, animals,
  inputs between farms) — the sale's transporter/vehicle move onto the trip (back-filled, old columns kept read-only);
  freight posts to the ledger; cold chain: required temp range per lot product (catalogue default), a trip links a
  logger device or takes manual readings (meters target `trip`), excursion = out of range > N minutes → alert + lot
  flag + on the trace/recall view; delivery proof (signed name, photo of goods, condition). Check: simulator logger
  goes 9 °C for 40 min on a 2–8 °C load → excursion alert and lot flagged; trip closes with freight in P&L.
- **B5 nursery & weather damage**: `nursery_batches` (crop/variety, seed lot issued from stock, sown on, trays/cells,
  sown count, germinated, culled, ready, stage logs, cost roll-up) → transplant into crop batches/plots (count moved,
  cost carried as planting material) or sale as seedlings (lot product `seedling`); weather damage: incident kind
  weather gains `event` (frost/hail/heat/cold/flood/drought/wind/cyclone/lightning/heavy_rain), start/end, links to the
  weather_daily days, and `incident_impacts` (field/batch/plot/animal group/asset, area %, qty lost, est. loss) feeding
  yield/cost reasons and insurance claims (finance_records). Check: 500 sown → 430 germinated → 400 transplanted →
  germination/survival % and seedling cost per plant; hail incident on 2 fields shows in their batch loss.
- **B6 energy bills, solar ROI, market prices**: `utility_bills` (meter, provider party, consumer no, period, units
  billed vs metered, fixed + energy + tax, export credit, due, paid via payment) with mismatch flag; solar economics
  from the solar asset cost + install subsidy: savings = self-used kWh × billed tariff + exported kWh × export rate,
  minus O&M → monthly savings, simple payback, ROI %, lifetime kWh (insights, missing-data reasons); `market_prices`
  (product cat:, market/mandi, date, min/max/modal, unit, source manual/import) with CSV import and an optional
  data.gov.in (Agmarknet) fetch job behind a key; sale form shows today's modal price and the gap; weather-damage
  est. loss (B5: latest sale price) takes the market modal price first. Check: 12 bills → payback matches hand
  calc; price import → sale hint; an impact's estimate switches to the modal price.
- **B7 visitor register**: `visits` (farm, name, phone, organisation, purpose lk:, host member/person, vehicle no,
  people count, in/out time, items/material in-out, biosecurity checklist for livestock farms, signed ack of safety
  rules); gate screen with quick check-in/out and "on site now"; offline; retention 1 year then purged by a job
  (DATA_CATALOG). Check: offline check-in syncs once; overstay past closing time → alert; purge job removes old rows.
- **B8 battle test**: Android e2e + screen matrix for every new screen, API e2e for every new endpoint, demo org gets
  a season of ledger/loan/trip/nursery/bill/price/visit data, Hindi strings, full regression ×3.
Defaults (until the owner says otherwise): chart of accounts = Indian small-business template (cash basis off,
accrual on); ledger amounts need `see_money`; new modules: `ledger`, `loans`, `procurement`, `transport`, `nursery`,
`market`, `visitors` (existing roles: owner gets all; accountant gets ledger/loans; storekeeper procurement; field
supervisor transport/nursery/visitors view+create).

## Progress
- Phase 1–2 done; spec approved 2026-12-05 with edits (AcreNoble, OpenWeatherMap with village→district,
  all sensor kinds, optional modules, India hosting). Update `docs/COST.md`/`DEPLOYMENT.md` for India hosting in M11.
- **M0 done (2026-12-05)**: `brand.yaml` + `task brand` (backend/cmd/brand); theme per RULES §14 with bundled Noto
  Sans/Devanagari + contrast test; migration 0002 (countries/regions[IN states]/units/lookups seed, orgs, username
  login, roles, memberships, platform roles + TOTP, record_history partitioned); `perm` registry + Load/Require/
  ScopeSQL; `history.Record`; `/v1/admin/orgs` (enrol, owners, reset), `/v1/org/{access,permissions,roles,members}`,
  `/v1/ref/*`; forced password change; `app create-admin`; Flutter username sign-in, TOTP prompt, change-password
  page, en+hi; licence gate in CI + `task licenses`. e2e `TestTenancyFlow` passes on Postgres 18.
- **M1 done (2026-12-05)**: migration 0003 (plans + `orgs.plan_id` FK, catalog_items, lookup `merged_at`, seeds:
  3 plans, 11 crops, 6 fertilisers, 4 crop-protection products incl. one banned); `internal/catalog` (farmer
  typeahead/add → private/pending, admin approve/reject/merge, per-kind attr schemas); `internal/platform/refs`
  (declared reference columns + `refs.repoint` job for merges); refdata admin (lookup lists/values CRUD + merge,
  countries, regions, units); plans admin + member limit (`plan_limit_reached`); `GET /v1/org` `format` + `PATCH
  /v1/org/settings` overrides; new perm module `catalog`. Flutter: `/admin` panel (farms, catalogue queue,
  lookups, plans), `OrgFormat` formatter. e2e `TestAdminCatalogFlow` + `TestTenancyFlow` pass on Postgres 18.
- **M2 done (2026-12-06)**: migration 0004 (farms/blocks/fields/plots/features/plants + lookups ownership, slope,
  drainage, conservation_practice, blocked_reason, more feature types; `refs.Declare` for all lookup/catalogue columns);
  `internal/structure`: table-driven CRUD for the five structure tables (scope-filtered, history, soft-delete cascade),
  map layout document `GET/PUT /v1/farms/:id/layout` (layout_version → 409 server wins), plot grid generator (one
  set-based INSERT), packed plants with ETag, bulk mark (vacant/blocked/dead/sick/alive/removed/replant/set_variety/
  set_planted; replant chain via prev_plant_id), plant registry search + PATCH, `GET /v1/sync` with tombstones; plan
  limits for area and plants enforced. Flutter: Farm tab (farm cards, create farm), schematic map with treemap
  auto-layout, drill-down + breadcrumb, Edit layout (move shape / drag vertices, grid snap, undo/redo, add
  block/field/plot/feature), plot seat-map grid (CustomPainter with viewport culling, heat-map LOD < 4 px, labels
  ≥ 12 px, shapes besides colour, colour-by status/health/variety/flag + legend, tap / drag-rectangle / row / column /
  filter select, bulk actions through the Outbox). en+hi strings. e2e `TestStructureFlow` passes on Postgres 18
  (50k-plant grid: generate ≈ 4 s, packed read ≈ 0.35 s); Flutter 22/22.
- **M3 done (2026-12-06)**: migration 0005 (drops `notes`; `countries.timezone`; lookups activity_type, planting_method;
  crop_batches, batch_areas, stage_logs, schedules, activities, observations; `plants.crop_batch_id` FK);
  `internal/work` = table-driven CRUD (target place: client sends the most specific id, server derives ancestors; scope +
  `visibility=assigned`; client uuidv7 ids; history; derived crop batch; assignee defaults to me, assigning others needs
  `tasks_assign`; done → done_at), `GET /v1/today` (overdue / due today for me + my reports, org-local day),
  schedules with daily/every-n-days/weekly rules (job `work.schedules` every 15 min, unique per schedule+date),
  `GET /v1/work-sync`. Kit `notes` removed (backend, Flutter, export); add-entity skill now copies `internal/work`.
  Flutter: Today tab (overdue first, tick done through the Outbox, offline copy), Work tab (tasks / observations /
  crop batches lists), "+ Record" sheet (activity or observation, place picker from the structure sync copy, works
  offline with a "waiting to sync" badge). Outbox now re-queues with the same Idempotency-Key and treats
  `already_exists` as applied. en+hi. e2e `TestWorkFlow` passes on Postgres 18 (offline create replayed once with
  Idempotency-Key, overdue task in Today for worker and manager); Flutter 24/24.
- **M4 done (2026-12-06)**: migration 0007 (lookup item_category; items, stock_moves (append-only, signed qty) + view
  item_stock, parties (phone T2), purchases + purchase_lines, approval_rules, approvals, activity_inputs). `internal/approvals`:
  `Request()` inside the module's write tx (org `approval_enabled`, owners auto-approve, highest matching min_amount),
  inbox with `can_decide` (rule user → rule role → requester's reports_to; never your own), decide applies the module's
  `OnDecision` applier in the same tx, rules CRUD (settings.edit). `internal/stock`: items with balance/low/expiring,
  manual moves, FIFO issue cost (`stock.Post`), parties, purchases draft → submit → pending/approved → receive
  (purchase_in at price × tax) → pay → paid, cancel; activity inputs issued when the activity is done, returned when
  reopened/removed. `internal/work/chem.go`: banned product, dose > label max, PPE before done, label PHI/REI copied into
  chem, harvest blocked inside PHI on overlapping places (`phi_active` with product, sprayed date, safe_from), spray refused
  when a harvest is planned inside its PHI, REI blocks other work, `chemical_application` approval holds start/done.
  Amounts hidden without see_money. Flutter: Settings → Stock (items with balance + low-stock badge, add item, purchases
  with submit/receive) and Approvals inbox; en+hi. e2e `TestStockFlow` passes on PG 18 (all Go tests pass); Flutter 29/29.
- **M5 done (2026-12-06)**: migration 0008 (lookups job, skill, expense_category; people (phones T2), attendance
  (unique person+day), worker_ledger (append-only, signed `effect`, status, settled_by, reverses/reversed_by, wage period) +
  view worker_balance, expenses (derived farm_id), payments (purchase allocations), budgets). `internal/money`: people with
  balance (hidden without worker_money.view + see_money; delete refused once money exists), attendance upsert + day roster,
  daily wages from attendance once per range (`wages_overlap`), ledger with settle/settle_all (only at zero) and reversals,
  `worker_advance` / `expense` / `payment` approvals (pending never counts; appliers registered), payments that mark purchases
  paid (and take it back on delete), payables, budgets with actual. Export: worker_record, worker_ledger, attendance,
  expenses_paid_by_me. Flutter: **Money tab replaces Files** (Files moved to Settings): Workers (balance chip with arrow +
  text) → worker page (Give / Received / Pay wages with "settle and cross off", Undo = reversal, settled/reversed/pending
  labels), Attendance roster (choice chips, one save), Expenses (add with category). Ledger, attendance and expenses go
  through the Outbox (work offline). en+hi. Checks: e2e `TestMoneyFlow` (advance 5000 pending → approved → repay 2000 →
  balance 3000, 4 → 7 entries kept, reversal, settle, wages, expense/payment approvals, budget actual, money 404 for a role
  without money modules, other org 404) + all Go tests pass on PG 18; Flutter 281/281 (screen matrix now includes Money,
  Attendance, Expenses, Worker); Android UI e2e M0–M5 passes (~3.3 min: add worker → Give 5000 → Received 2000 → "Owes
  ₹3,000" → attendance saved).
- **M6 done (2026-12-06)**: migration 0009 (lookup grade; lots (auto code, qty_left, status, parent_ids), lot_sources (place +
  ancestors), lot_moves (append-only), sales + sale_lines; payments.allocations take `sale_id` for incoming money). Lives in
  `internal/money` (lots.go, sales.go, trace.go) to share its helpers. Lots: sources default to the harvest activity's place, crop
  batch derived, refused with `phi_active` while a done spray's PHI covers the lot date on any source (org-local day), split
  (child `<code>-n` keeps the sources) / store / process / spoil moves. Sales take quantity off lots at once, `sale_discount`
  approval (rejected/cancelled → quantity back), incoming payments allocated to sales → `paid`, `/v1/receivables`. Trace
  (`/v1/lots/:id/trace`, `/v1/sale-lines/:id/trace`): places/plants, batch, harvest, parents/children, every done spray on an
  overlapping place from batch start with `within_phi`, people with roles, sales (only with sales.view). Recall by lot (+ split
  lots) or by product + date range → lots, in_store, buyers. No new personal-data columns. Flutter: More → **Harvest & sales**
  (lots list with "x of y left", Record harvest through the Outbox (offline), Sales tab with New sale (buyer or walk-in, one lot
  line), lot → trace page with inside-PHI sprays marked by icon + text). en+hi. Checks: e2e `TestHarvestFlow` (sale line → trace
  returns P1 + its 3 plants and only the F1 spray in the batch window, a later P1 spray flagged within_phi; PHI refusal; oversell
  refused; split; recall by lot/product; receivable cleared by allocated payment; discount approval rejected → quantity back;
  field worker 404 on sales, trace without sales; other org 404) + all Go tests on PG 18; Flutter 337/337 (screen matrix adds
  Harvest lots, Sales, Lot trace); go vet, govulncheck, flutter analyze clean.
  Follow-up 2026-12-06: Android UI e2e covers M6 and passes twice in a row (M0–M6, ~3.5 min): second plot + no-PHI spray (API)
  → Record harvest 50 kg (UI) → lot trace lists P2 and the spray, not the other field's spray (UI) → New sale 20 × 30 (UI)
  → lot 30 left, part_sold; sale-line trace = P2 + that spray (API). Screen matrix adds the Record harvest and New sale
  dialogs (6 sizes × text 1.0/1.5 en, 1.3 hi; Flutter 373/373); it found long grade names overflowing the dialog → fixed,
  same fix (isExpanded + ellipsis) on plan, plot-type and stock-category dropdowns. e2e fixes: a UI-created spray is polled
  on the API (outbox race made the run flaky), and any exception now reports the step it failed after.
- **M7 done (2026-12-06)**: migration 0010 (lookups asset_type, test_param, activity_type `maintenance`; units m3, mm;
  assets, maintenance_plans, breakdowns, meters, readings (partitioned, DEFAULT only), activity_resources, weather_points,
  weather_geocodes, weather_daily, lab_tests; activities + asset_id/maintenance_plan_id). `internal/assets`: assets with
  `service_due`; plans due by hours or days (lead window) open one `maintenance` task each, and the task being done,
  cancelled or deleted restarts the interval (generator on writes, machine-hours readings and every 15 min); breakdowns
  (stopped → in_repair + optional repair task); meters gated by kind (water/energy/weather/assets), manual readings
  (offline id), rollup day/week/month in the org's zone (deltas for counters); irrigation = done activity + water line;
  water sources view; soil/water lab tests. `internal/weather`: place+district+state geocoded once (stub-able `Client`,
  OpenWeatherMap impl, `OPENWEATHER_API_KEY` empty = off) to a shared 0.1° point, district centroid fallback, only a hash of
  the query kept; hourly job fetches points in use at most every 11 h (≤ 2/day): today → weather_daily, 8-day forecast
  on the point; manual daily weather wins per date. No new personal-data columns (OWM added to processors). Flutter:
  More → **Machines & water** (Machines: hours, service-due chip, Log hours, Report breakdown; Meters: Add reading via
  Outbox; Weather: last 7 days + forecast, Add today's weather via Outbox). en+hi. Checks: e2e `TestAssetsEnvFlow`
  (245 h ≥ 250 − 10 → one service task, no duplicate from more hours or the job, done → interval restarts at 251 h;
  days plan + manual done; breakdown → in_repair → fixed → active; electricity rollup deltas 12/19 = 31; irrigation
  2 kl = 2000 l; lab test unknown param 422; weather stub: two orgs' "Alibag"/"alibag" share one point, one geocode, one
  fetch, second run fetches nothing, manual rain wins, unknown place → district centroid 18.5/73.2; other org 404; a
  weather-only role 404 on assets and energy meters) + OWM parsing unit test + all Go tests on PG 18; Flutter 445/445
  (matrix adds Machines, Meters, Weather, Add machine dialog); go vet, govulncheck, flutter analyze clean. Also fixed
  `work_test` Today fixture (a hard-coded due time turned "overdue" after 18:00 IST on 2026-12-06).
  Follow-up 2026-12-06: Android UI e2e covers M7 and passed 3 runs in a row (M0–M7, ~4 min): add tractor 240 h (UI) →
  oil-change plan 250 h/lead 5 + hours meter (API) → reading 248 in Meters (UI) opens the service task → "Service due"
  chip → Report breakdown "stopped" (UI) → In repair + repair task → today's rain 7 mm in Weather (UI). It found and we
  fixed: **PHI was checked by timestamp, not day** — a harvest planned today (form default 18:00) passed after a spray
  done today after 18:00; checkPHI now compares org-local days (spray day ≤ harvest day < spray day + PHI), regression
  in TestStockFlow. Two older e2e steps now scroll items into view (activity-type menu and lookup list grew with M7).
  Screen matrix adds machine actions + breakdown, log hours, add reading and add weather dialogs (27 screens × 6 sizes ×
  3 text settings = 486 cases; Flutter 517/517); it found the machine actions sheet overflowing on 320×568 at text ×1.5
  → sheet now scrolls and sizes to content.
- **M8 done (2026-12-06)**: migration 0011 (metric_facts, alerts with one live row per rule+key, `orgs.alert_thresholds`,
  `orgs.insights_run_on`; new permission module `alerts` view/edit, given to Partner/Manager/Supervisor, view to
  Accountant/Viewer). `internal/insights`: pure formulas + anomaly rules (formulas.go: Ratio with missing reasons,
  acres, median/percentile, PlantYieldLow, YieldDrop, InputOveruse, BudgetLevel); batch metrics (harvest kg from root
  lots, area from batch areas → plot → field, cost = issued inputs at FIFO + batch expenses, revenue from sale lines,
  profit, water, cost/kg, price/kg, yield/acre, water/kg), field metrics (share of lot sources, area partial from
  plots), plant yield; YoY N-4…N for field/plant; summary reads only metric_facts; hourly job runs each org once per
  local day (facts + alerts); alert rules stock negative/low/expiry, budget 90/100 %, task overdue, receivable beyond
  credit days, yield drop; alerts inbox (ack/mute/resolve, version-checked, auto-resolve); global search (per-source
  permissions + scope); CSV export (activities, lots, sales, expenses, metric_facts). Flutter: More → Insights (Crops
  with metrics + "why it's missing", Alerts with Seen/Resolve/Mute, search), en+hi. Checks: e2e `TestInsightsFlow`
  (yield/acre null with `area_missing` Field F1 + fix path; field partial 0.5 from plots; cost/kg 12.5, price/kg 15;
  YoY 500→400; viewer sees no money metrics/evidence, cannot export or change alerts; 3 alerts open, ack, no duplicate,
  resolved when min stock cleared; other org 404 / no hits; CSV BOM + rows) + formula/anomaly unit tests; all Go tests
  on PG 18; screen matrix adds Insights, Alerts, Search (30 screens × 18 = 540 cases; Flutter 571/571); go vet, govulncheck, flutter analyze clean.
  Follow-up 2026-12-06: Android UI e2e covers M8 and passed 3 runs in a row (M0–M8, ~4.5 min): batch on a field with no
  area + lot 100 kg + expense 1000 + low-stock item (API) → More → Insights → Update now shows cost/kg 10 and "Area of
  Field East … not entered" (UI) → Alerts: low stock → Seen (UI, API confirms ack) → search "East …" opens the farm (UI).
  It found that the More list keeps its scroll position, so the step scrolls it to the top first. New
  `test/insights_test.dart` (permissions per tab, each reason once, partial note, empty/not-computed/error states, resolve
  removes the alert); Flutter 574/574; `flutter build web --release` builds with Insights as a deferred chunk.
- **M9 done (2026-12-06)**: migration 0012 (documents, attachments, knowledge, training_records, cover_plans, absences,
  waste_records, ecology_records, certifications, inspections, risks, incidents; lookups document_type, absence_reason,
  waste_stream, waste_method, cert_type, activity_type `corrective`; activities FK `sop_id` → knowledge and
  `cover_absence_id`/`covered_user_id`; new permission module `cover` view/create/edit/delete for Partner/Manager, rw for
  Supervisor, view for Viewer). `internal/records`: one spec-driven org CRUD for all M9 tables (spec.go: typed fields,
  lookups/catalogue/refs/members/arrays/units/own-media checks, create-only fields, client ids, version 409, history,
  scope + assigned visibility on place tables, `loss` hidden without see_money). Absences reassign the member's open
  tasks due inside the dates (org-local days) to an explicit cover or the first free backup (own plan, then role plan),
  re-run on edit, give back on delete. Documents vault on kit media (`media.ByID`; media DELETE → 409 `in_use`), file URL
  endpoint, attachments on 21 entity types (no image on people). Alert rule `expiring` (documents, certifications);
  search adds documents + knowledge; export adds absences, cover plans, training, incidents, risks, documents. Flutter:
  More → **Records & cover** (Away: mark someone away → "N tasks moved to X"; SOPs: read + add; Documents with
  expiry; Incidents and Waste recorded through the Outbox), en+hi. Checks: e2e `TestRecordsFlow` (milestone: absence
  days 3–5 moves the 2 open tasks inside it to Sita, skipping Mohan who is away; outside/done tasks stay; one history
  row each; shortening gives one back; delete gives all back; away explicit cover 422; role plan fallback; other org
  404/422; Field worker 404 on absences; expiring alerts for document + expired certificate; burn flagged; viewer
  sees no loss; no person photos) + all Go tests on PG 18; screen matrix adds Records (6 cases × 18; Flutter 682/682);
  go vet and flutter analyze clean. govulncheck not re-run (the installed binary is older than Go 1.27; `go run …@latest`
  was not allowed in this session); no new Go or Dart dependencies.
  Follow-up 2026-12-06: Android UI e2e covers M9 (M0–M9, ~5 min): cover plan Ravi → Sanjay + a task for Ravi due today
  (API) → More → Records & cover → Mark someone away: Ravi (UI) → "1 task moved to Sanjay" and the task is Sanjay's
  (API) → Away list shows "Cover: Sanjay" → report an incident (UI, via Outbox) → deleting the absence gives the task back
  (API). It found: with 25 lookup lists the admin chip block filled a phone screen and hid the values (chips are now one
  sideways-scrolling row; the e2e filters first); the More list is lazy (step scrolls to the row). Device/screen pass:
  new `test/admin_responsive_test.dart` (admin panel, 8 cases × 6 sizes × 2 text scales = 96) found and we fixed the
  farm detail sheet overflowing on phones (up to 1449 px; now scrolls), the owner "Reset password" button taking the
  whole row at 320 px ×1.5 (now an icon with tooltip), the add-value and temporary-password dialogs and the fixed
  360 px merge picker not fitting landscape phones. The matrix now also covers the farm map's edit mode, which pushed
  the Edit switch off the app bar on every phone (edit mode could not be left): undo/redo/Save now sit in a second
  toolbar row. Flutter 796/796 (screen sizes: 2 tests files, ~900 cases), flutter analyze clean, `flutter build web
  --release` builds; Android e2e passed 3 runs in a row before and 3 after these UI fixes. TODO 24's "not covered:
  admin panel and map edit mode" is closed. iOS was not run (no macOS here; same Flutter widgets, CI later).
- **M10 done (2026-12-07)**: migration 0013 (sensor_models seeded with 18 models covering every RULES §10 kind except
  M12 collars; devices with HMAC token hash; ingest_keys; reading_daily; meters gain metric_key/alert_min/alert_max and
  15 new kinds; `orgs.sensors_rolled_on`). `internal/platform/meterkind` is now the one Go list of meter kinds (assets,
  insights, sensors; a test keeps it equal to the CHECK). `internal/sensors`: `/v1/sensor-models`, admin
  `/v1/admin/sensor-models`, `/v1/devices` (one meter per metric, token once, rotate, disable, plan `max_sensors`),
  `/v1/ingest-keys`; ingest `/v1/ingest` (device token, values or raw payloads, batch ≤ 500, retries stored once,
  physical-range check), `/v1/ingest/chirpstack` + `/v1/ingest/ttn` (org ingest key); `sensors/decode` (decoders
  `fixed`, `json`); `sensors.rollup` job (reading_daily, 90-day raw retention, monthly partitions moving rows out of
  DEFAULT, closes TODO 7's readings part); `sensors.alerts` job. Insights: rules reading_out_of_range (manual meters
  too), sensor_silent (6 h), sensor_battery (< 20 %), `/v1/alerts?rule=&severity=` filters. Rollup endpoint reads
  reading_daily past the raw window. Simulator: `go run ./cmd/simulate -token dv_…` (`internal/sensors/sim`; healthy
  values inside alert bounds, `-set key=v` to force one). Flutter: Machines & water → Sensors tab (health, battery, latest
  value + bounds per metric, add sensor → token shown once). Milestone check `TestSensorsFlow`: simulator posts dry soil
  (9.5 % < 15) → 3 readings on the meter + queued job opens reading_out_of_range; wet soil resolves it; every catalogue
  model simulated end to end (5 readings × each metric accepted, none rejected); passed 3 runs in a row. Go: all tests
  incl. e2e pass on PG 18, go vet clean; Flutter 832/832 (36 new screen-size cases), analyze clean. Follow-up 2026-12-07: govulncheck (`go run …@latest`, Go 1.27.4): no vulnerabilities. Android UI e2e now
  covers M10 (M0–M10, ~5.5 min): admin moves the org to a plan with sensors (API) → Machines & water → Sensors → add a
  soil sensor (UI) → token read from the one-time dialog → the "device" posts dry soil with it → the API worker opens
  reading_out_of_range → the sensor sheet shows 9.5 % with "Alert below 15" and Alerts lists it. Fixed: the e2e
  Record button tap could be swallowed by a closing dialog (retry). Screen matrix grew to 9 sizes (+ 568×320,
  1280×800, 1920×1080), which found the admin merge dialog overflowing on a 568×320 phone at 1.5× text (dialog
  now scrolls, list ≥ 200 px). Flutter 1231/1231, analyze clean, web release build OK, Android e2e passed 3 runs
  in a row. iOS not run (no macOS).
- **M10b done (2026-12-07)**: migration 0014 (`sensor_models.commands`; seeded `valve_controller` + `pump_controller`,
  meter kind `actuator`; `interlocks`; `device_commands` audit trail; ingest keys gain ChirpStack/TTN downlink settings,
  token encrypted). `internal/sensors/automation.go`: request → manual confirm (5 min) → queued; block interlocks
  checked at both steps (stale/unknown reading blocks); stop interlocks (tank empty, dry run) queue the safe command
  with no confirm when the actuator reports on; one open command per device (stop always allowed, supersedes);
  on-commands carry 1–720 min the device enforces; delivery by downlink job (ChirpStack v4 REST / TTN v3) or device
  pull (`/v1/ingest/commands` + ack); state uplink acks; sweep expires/fails. New permission module `automation`
  (Owner/Partner/Manager all, Viewer view; Supervisor none). Simulator `-act`. Flutter: sensor sheet → Controls
  (interlock checks, command buttons, minutes + confirm dialogs, last 5 commands), online only. Milestone check
  `TestAutomationFlow` (simulated pump/tank: blocked without tank data → confirm → pump pulls/acks/runs → low tank
  auto-stop → dry-run auto-stop; ChirpStack/TTN fake servers; access) passed 3 runs in a row. Go: all tests pass on
  PG 18, vet + govulncheck clean; Flutter 1258/1258 (27 new screen-size cases), analyze clean. Follow-up: Android UI
  e2e covers M10b (M0–M10b, ~6 min): pump + tank + interlocks (API) → start refused in the UI while the tank is
  unknown → tank full → start 30 min + confirm dialog → simulated pump pulls/acks → low tank auto-stop → the sheet
  shows the audit rows; passed 3 runs in a row (the M10 step now scrolls the longer model dropdown).
- **M10c-B1 done (2026-12-07)**: self-signup removed (register/verify-email routes, OTP no longer creates accounts);
  plan expiry: 14-day grace with an in-app banner, then org writes/ingest → 402 `plan_expired` (reads/export work;
  admin extension lifts it); org storage limit (`plans.storage_mb`) on media uploads (area/plant limits were already
  enforced in M2); `platform/partition` monthly partitions for `record_history` (and readings); per-org ingest limit
  shared across API instances (`ingest_counters`); farm scope for machines/meters/lab tests/irrigation, M9 place
  writes and attachments (+ assigned visibility); migration 0016 adds late modules' codes (catalog, compliance,
  automation) to template-named roles that have none of them; `org_today()`/`org_tz()` replace CURRENT_DATE
  (maintenance, stock, sales returns, plant replant); lookup merges re-point uuid[] columns without duplicates
  (people.skills, knowledge.activity_types/crops); TODO 9's merge proof now on `fields.soil_type`; 782 IN districts
  with forecast centroids (Wikidata CC0, migration 0018); `task licenses` run: Go and pub clean. Closed TODOs 2, 4, 7,
  8, 9, 10, 11 and the matching parts of 25, 27, 29, 30. Checks: Go all tests (new: plan expiry/storage/ingest
  limit, history partitions, districts, scope everywhere, late role codes, skills re-point), vet, govulncheck clean;
  Flutter 1266/1266 (plan banner 8 cases), analyze clean; Android e2e passed.
- **M10c-B2 done (2026-12-07)**: More → People & access: members (search, add with 18+ confirmation → username and
  one-time password shown with copy, role/title/can-sign-in sheet, reset password, remove; owner role offered only to
  owners) and roles (list, editor with see money, visibility and a module × action permission matrix; an action ticks
  view, unticking view clears the module; owner role read-only; delete). Shell tabs hidden by `.view`
  (`visibleTabsProvider`; a hidden tab deep link goes to Today); `seeMoneyProvider` hides balances, wage fields, Pay
  wages and Add expense. Settings → Farm settings (settings.edit): area unit (country's units), date and time format;
  farm/block/field/plot area entry and labels use the org's unit (`orgAreaUnitProvider`). Worker form (add + edit:
  type, phones, job picker, skills chips, wage type/rate, joined on, lives on farm, still working, notes; edit sends
  only changed fields + version). Pay wages: for daily-wage workers first adds wages from attendance (from the day
  after the last calculated period; untick to skip), then the payment dialog opens with the owed amount filled.
  New `GET /v1/org/directory` (active members id/name/title for cover/assign roles): absences no longer need
  `members.view` (Supervisors can mark). Closed TODOs 5, 16, 20 and the matching parts of 14, 25, 29. Checks: Go all
  tests (directory: Supervisor allowed, Field worker 404, other org's members absent), vet clean; Flutter 1494/1494
  (team_test 12 cases; screen matrix +216 cases for members, roles, add-member + password, member sheet, role editor,
  worker edit, Pay wages, Farm settings), analyze clean; Android e2e (M0–M10b) passed.
- **M10c-B3 done (2026-12-07)**: push notifications. `internal/platform/push`: FCM HTTP v1 client (service-account
  JWT grant, cached access token, dead tokens deleted, other failures retried per device), `push.send` job, off until
  `FCM_SERVICE_ACCOUNT` (prod guard + test). Migration 0019: `push_devices`, `users.notify_prefs`,
  `memberships.digest_sent_on`, `alerts.pushed_at`. A newly opened medium/high alert is pushed once to members who see
  it in the inbox (sensor out-of-range/silent now reach phones); an interlock stop opens a high `interlock_stop` alert
  (event alert: never auto-resolved) and pushes it; an absence pushes "N tasks moved to you" to the cover person (no
  names); morning digest from 07:00 org time, once a day (tasks due/overdue, open alerts). `/v1/me/push-devices`,
  `/v1/me/notifications` (alerts / digest / tasks switches), `push` flag in `/v1/app/config`, export + DATA_CATALOG +
  COMPLIANCE (FCM as processor). Flutter: `firebase_messaging` (BSD-3) behind `FIREBASE_*` env (empty = off, Android/
  iOS only), registers after sign-in / forced password change, deletes on sign-out, taps route (alert → Insights,
  cover/digest → Today); More → Notifications page. Closed TODO 28's push + digest, 29's cover notice, 31's alert/push.
  Checks: Go all tests (new TestPushFlow vs a fake FCM; automation e2e asserts the stop alert), vet clean; Flutter
  1526/1526 incl. push_test (5) and screen matrix (Notifications ×27), analyze clean; Android e2e (M0–M10b) passed
  (it caught a Riverpod circular dependency: sign-out now runs hooks registered by dependants, `onBeforeSignOut`).
- **M10c-B4 done (2026-12-07)**: activity lines, costs & rules. Migration 0020: `activity_targets` (+ view
  `activity_places`), `activity_labour`, `activity_machine`, `activity_resources.cost`, `assets.hourly_rate`,
  `worker_ledger.activity_id`, `orgs.cost_settings`, `orgs.alerts_evening_on`. A record carries extra places and
  inputs/labour/machine/energy/fuel/water lines in its own POST (one Outbox write, works offline); later changes via
  `/v1/activity-lines/:id`. Done → labour/machine costs frozen (`internal/platform/costs`, unit-tested), piece-rate
  labour posts `wage_earned` (reversed on reopen/cancel/delete/line removal), `meter_end` moves the hour meter on.
  PHI/REI and lot PHI compare every place of a multi-place spray. Cost of production = inputs + labour + machine +
  energy/fuel/water (own cost or org rate) + batch expenses + overheads share by area (off by default), with
  labour_hours, kWh, fuel, labour h/t, kWh/kg, fuel/acre. metric_facts: season (`2026-kharif`) for batches, month at
  org level (`/v1/insights/months`), batch YoY by farm+crop+season. Alert rules added: plant_yield_low,
  input_overuse, phi_window, rei_active, attendance_missing (evening pass from `attendance_hour`), worker_owed,
  warranty/insurance expiring, test_due, solar_low. `/v1/insights/settings` (thresholds + cost rates) with More →
  Alerts & costs. Lot → batch derivation respects the batch's start/end dates. Flutter "+ Record": More places (same
  farm), Add input / worker / machine. Export + DATA_CATALOG (`activity_labour`). Closed TODO 17's multi-place and
  lines, 21's inputs picker, 25's activity_labour wages, 27's machine/energy lines, 28's rules/costs/periods/
  threshold editor/lot dates, 30's solar rule.
  Checks: Go all tests incl. new TestActivityLinesFlow on PG 18, vet + govulncheck clean; Flutter 1582/1582 incl.
  record_lines_test (2) and screen matrix (Alerts & costs ×27, Record: add worker dialog ×27), analyze clean;
  Android e2e (M0–M10b) regression passed.
- **M10c-B5 done (2026-12-07)**: stock, money, harvest. Migration 0021: `stock_moves.transfer_id/entered_qty/
  entered_unit` + view `item_store_stock`, `lots.item_id`, lot status `merged` + move `merge`, sales transport
  (`transporter_id`, `vehicle_no` pii, `freight`, `freight_by`) and `returned`, `sale_returns`, `sale_complaints`.
  Stock: unit conversion (`stock.Convert`: same kind only — stock moves, activity inputs, purchase lines), transfer
  between stores (two legs, same FIFO cost, refused over the source store's balance), item detail with balance per
  store; manual moves go through the Outbox (offline); deleting an activity returns its issued inputs; receiving an
  asset purchase creates the assets (no stock). Payments mix purchase and sale allocations (net 0…amount) and can be
  edited (PATCH re-posts / re-approves). Harvest: lot ↔ stock item (harvest_in / sale_out / return / damage), lot
  merge (`POST /v1/lots/merge`), sale returns (restock or write off, credit ≤ owed), complaints. Flutter: Stock tabs
  Items / Purchases / Parties (party form), item page + Move stock dialog (issue/return/transfer/adjust/damage/receive,
  unit picker), purchase form (lines, units, tax, machines-or-tools, draft/submit), Approval rules page; Money tabs
  Payments (form with settle-against list), Budgets (dialog), Dues (payables + receivables); Harvest: multi-line sale
  form (discount, invoice, transport; offline via Outbox), sale page (cancel, return, complaints), lot ⋮ menu (split,
  move to store, spoiled, processed, merge, label), plant picker by row when recording a lot on a plot. Export +
  DATA_CATALOG (`sales_transport_recorded`, `sale_returns_recorded`, `sale_complaints_recorded`). Fixed: the
  add-item dialog offered unit `nos`, which does not exist (`pcs`). Closed TODO 21 and 26 except the parts below, 25's
  payments/budgets/payables screens and mixed/editable payments, 27's asset_purchase.
  Checks: Go all tests incl. new TestStockMoneyHarvestB5 on PG 18, vet clean; Flutter 1887/1887 incl. b5_test (8)
  and screen matrix (+11 screens ×27; it caught a purchase-total row and a payment row that broke at 320 dp ×1.5),
  analyze clean; Android e2e (M0–M10b) regression passed (sale now goes through the new form).
- **M10c-B6 done (2026-12-07)**: farm & work. Migration 0022: `inspection_findings` (structured non-compliances,
  `/v1/inspection-findings`, export `inspection_findings_recorded`) and trigger `activities_cover` (a task created or
  re-assigned/re-dated into an absence goes to its cover, whoever writes it). API: `/v1/incident-suggestions`
  (IMD-style heavy rain/gale/heat/frost farm-days without a weather/flood incident), `/v1/insights/plants/:id`
  (timeline + yield by season), `/v1/plots/:id/plant-stats` (yield this year, days since last done task);
  attachments on activities/observations need only that module's view/create/edit (field photos). Flutter: Work tab
  with Tasks (list / board with "Move to" / month calendar), Observations, Crop batches, Schedules; task page (edit,
  delete, work lines with remove, photos), observation page (severity/open/notes, photos), crop batch page + form +
  "Log stage" (offline), schedule form (daily / every N days / weekly on days, first run, until, pause); Today shows
  tasks created offline; plot grid: select by variety, colour by yield / last work, long-press → plant page
  (details, yield by season, year on year, timeline); farm map edit tools: move, add corner, remove corner, draw
  outline; Records → Incidents shows weather suggestions with one-tap Record. Closed TODO 15 and 18, most of 14 and
  17, 28's plant page, 29's cover-after-absence, weather suggestions and findings (API).
  Checks: Go all tests incl. new TestFarmWorkB6 on PG 18, vet + govulncheck clean; Flutter 2192/2192 incl. b6_test
  (6) and screen matrix (+10 screens ×27; it caught a calendar cell, a task-status dropdown and the grid filter
  sheet overflowing at 320 dp / large text), analyze clean; Android e2e (M0–M10b) regression passed.
- **M10c-B7 done (2026-12-07)**: records, assets, sensors screens. No migration. API: asset `depreciation_per_year` +
  `book_value` (straight line, see_money only); a manual reading added/deleted on a frozen day (> 89 days, raw
  sensor rows gone) is folded into/out of `reading_daily`; `/v1/export/readings.csv` and `reading_daily.csv` (Data
  Act; per meter kind's module `.export`, farm scope). Flutter: shared spec-driven `RecordForm`
  (`shared/widgets/record_form.dart`: create sends set fields, edit sends changes/cleared nulls, delete), `EntityApi`
  + `EntityList` (`shared/data/entity_api.dart`), `MiniChart` (bars or line with min–max band, last year outline; no
  chart package). Records: Certifications, Inspections (page with structured findings), Risks, Ecology, Training,
  Cover plans tabs; document upload (media flow) / open / edit. Machines & water: asset page (facts, valuation, edit,
  plans add/edit/mark done, breakdowns), Breakdowns, Water (sources + irrigation log + form), Lab tests (results as
  `N = 120` lines) tabs; Add meter; meter page (day/week/month chart, last year, total, YoY %, readings, edit);
  device page (metrics, alert-bound editor, edit, disable/enable, new token, delete, interlocks editor, command
  history); Ingest keys page. Insights → Months tab. Admin: Countries, Units, Regions tabs, full plan editor,
  catalogue item edit. Meter rows now open the meter page (+ button adds a reading). Fixed: form Save/Cancel row
  overflowed in Hindi at ×1.3 (OverflowBar), long chip names overflowed.
  Checks: Go all tests incl. new TestRecordsAssetsSensorsB7 on PG 18, vet + govulncheck clean; Flutter 2580/2580 incl.
  b7_test (10) and screen matrix (+14 screens ×27); analyze clean; Android e2e (M0–M10b) regression passed (updated
  for the meter + button and the scrollable assets tabs).
- **M10c-B8 done (2026-12-07)**: integrations & AI. Migration 0023 (`vendor_connections`, `devices.connection_id` /
  `downlink_key_id`, `orgs.ask_enabled[_at]`, `ask_usage`, pump starter gets a state metric + start/stop). API: "Ask
  your farm" (`internal/ask`, Claude API via the official Go SDK `anthropic-sdk-go` MIT; model `ASK_MODEL` default
  `claude-opus-5-5`; opt-in per org; tools = whitelisted GETs run in-process with the asker's token; no people lists;
  per-org daily limit; questions not stored); vendor clouds (`/v1/vendor-connections`, poll job, command job, SSRF-safe
  client); per-device downlink key; timed stop interlocks (also stop on a silent meter, once an hour); OWM plan check
  at worker start + key-gated live test; config prod guards for ANTHROPIC/OWM endpoints and VENDOR_ALLOW_PRIVATE.
  Flutter: Ask page (Settings → Ask your farm: notice + turn on/off for admins, chat with history, every answer
  labelled AI), Vendor clouds page (Machines & water → Sensors → cloud icon; values as `metric = path` lines, read
  now), device edit pickers (vendor cloud / downlink key by transport). Not done here: refusal fallbacks (server-side
  `fallbacks` beta) not used — a refusal returns 422 `ask_refused`.
  Checks: Go all tests incl. new TestIntegrationsAIB8 (fake Claude + vendor servers) on PG 18, vet, govulncheck (0
  affecting), go-licenses clean; Flutter 2641/2641 incl. b8_test (7) and screen matrix (+2 screens ×27; it caught the
  Ask empty states overflowing at 320 dp / large text); analyze clean; Android e2e (M0–M10b) regression passed after
  updating helpers for the longer More list (`revealMore`, sign-out row under the bottom bar).
- **M10c-B9 done (2026-12-07)**: battle test. No migration. API: route-coverage meter (`internal/server/
  coverage_test.go`: the full package fails if any route is never called by an API e2e test); 139 of 385 routes had
  no test → new `TestEndpointSweepB9` (list/read/edit/delete of every generic record, other org → 404, sessions,
  logout, password reset, admin catalogue/org/owner/reference/plan/sensor-model edits, media 503 without storage)
  + additions in stock/b5/harvest/automation tests; now 385/385. Bugs found and fixed: `DELETE /v1/plots/:id` was
  always 500 (SQL used a `plot_id` column on plots); Money → Budgets showed "cannot sort by date" (client sort
  `-period_from` now; test/b9_test.dart); `DELETE /v1/me/sessions/:id` answered 204 for someone else's session (now
  404; it never revoked it). Android e2e extended to the B2–B8 screens (team + role editor, notifications, alerts &
  costs, budgets, board + task page edit, crop batch page, risk form, asset/meter/device pages, ingest keys, vendor
  clouds, Ask "not set up"); time limit 15 min (~8 min run). Screen matrix + Settings and Files (2457 cases). On-device
  frame timing (TODO 13, numbers there). CI browser e2e job gets a 30 min limit.
  Checks: full regression ×3 — Go all incl. API e2e on PG 18 3/3, Flutter 2696/2696 3/3, Android e2e 3/3; vet,
  govulncheck (0 affecting), flutter analyze clean.
  Not possible here (stays open): iOS (no macOS); real LoRaWAN/valve/pump hardware; a physical mid-range phone;
  live FCM/OWM/Claude calls (need the user's keys); the CI browser e2e has never run on GitHub (nothing pushed);
  media upload routes only tested as 503 (no object storage in tests; storage is a concrete S3 client).
- **M10c-B10 done (2026-12-07)**: work & records. Migration 0024 (items pack_name/pack_qty/density + inactive
  `pack` unit). API: stock.Convert takes `pack` and weight ↔ volume by density (moves, purchase lines, activity
  inputs, sale lines); `GET /v1/insights/batches/:id/weeks` (weekly harvest kg + direct cost, cost hidden without
  see_money). Flutter: Recall screen (by lot from lot trace, by product + dates from Harvest; route
  `/settings/harvest/recall`, deferred); task page lists inputs and adds input/labour/machine/energy-fuel lines;
  "+ Record" energy/fuel lines and a unit picker for inputs (family, pack "bag (50 kg)", density); record-lot
  stock-item picker; knowledge edit with linked documents, inspection corrective tasks; admin catalogue attrs
  (`key = value` lines) + parent crop; item page "Pack & density"; irrigation plot picker; per-batch weekly chart.
  Offline: `EntityApi.send`/`editEntity(offline: true)` and Outbox for task/batch/schedule/observation edits and
  deletes (edited copy kept, version + 1), task lines, asset/breakdown/plan/plan-done/lab-test/hours, irrigation,
  purchase receive, payments, records screens, knowledge; `Outbox.send` now returns `{}` for a 204 (before, a sent
  DELETE/empty answer read as "queued").
  Checks: Go all incl. new TestWorkRecordsB10 (packs, density, mismatch, lines on an existing task, idempotent
  PATCH/DELETE replay, batch weeks + other org 404) on PG 18, route coverage meter green, vet; Flutter 2759/2759 incl.
  b10_test (9) and Recall in the screen matrix (+54); analyze clean. Android e2e not re-run this batch (B11 ends with
  full regression ×3).
- **M10c-B11 done (2026-12-07)**, incl. lot label printing and the in-app QR scanner (follow-up the same day). Migration 0025
  (people.farm_id; sale_returns.refund + payments.sale_return_id; activities_cover counts and pushes). API: farm scope
  for people / attendance / sale complaints (money/scope.go; out of scope = 404); activity place filters match any
  place (listquery `UUIDArray` over activity_places); /v1/work-sync activities carry `lines` (line changes bump
  updated_at); rules `repeat_disease`, `yield_below_peers`, input_overuse also vs the catalogue label's per-area
  `dose_max` (LabelMaxPerAcre); admin PATCH/DELETE /v1/admin/regions/:id (409 region_in_use); readings monthly
  partitions were already made by `sensors.rollup` (stale TODO); refund linked to its return (refund_locked); refresh
  with a signed-out/revoked session → 401 (409 only for a token rotated by another tab); `storage.Store` interface +
  in-memory fake, every media route tested (incl. DELETE 409 in_use); Ask: a refusal is asked once more on
  `ASK_FALLBACK_MODEL` (default claude-opus-4-8). Flutter: worker farm picker, refund switch + reference in the sale
  return dialog, inspection page as route `/settings/records/inspection/:id` (loads by id), ecology species picker
  (catalogue pollinator/pest), admin region rename/delete, plan area in acres or hectares, farm map area label in the
  org unit, web push (FCM web + `FIREBASE_VAPID_KEY`, `web/firebase-messaging-sw.js`).
  Checks: full regression ×3 — Go all incl. API e2e on PG 18 (new TestMediaStorageB11, TestScopeRefundB11,
  TestRulesB11; route meter green) 3/3, Flutter 2763/2763 3/3, Android e2e 2/3 then 1/1 after fixing a flaky Back
  tap during a route transition (sales step); vet + flutter analyze clean.
- B11 follow-up (user added the packages): `printing` + `pdf` (Apache-2.0) and `mobile_scanner` (BSD-3); `qr` went
  ^4 → ^3 because `pdf` → `barcode` needs qr 3 (`QrCode.fromData`, same drawing). Lot label → Print: a 100 × 70 mm
  PDF (QR + code + crop/date/grade/qty, Noto fonts so Hindi prints) through the system print dialog (print, save
  or share). Harvest → scan icon (`/settings/harvest/scan`): camera QR scan or typed code → exact lot code → lot page.
  Android manifest now declares CAMERA (camera feature optional) and INTERNET (release builds lacked it). On Android
  `mobile_scanner` uses Google ML Kit barcode scanning (closed-source Google SDK under Google's terms, bundled model;
  no data leaves the phone) — the plugin itself is BSD-3. The Android e2e grants CAMERA and types the code (no label
  in front of the emulator camera); the label dialog's Print opens the OS dialog, not driven by the e2e.
  Checks after the follow-up: full regression x3 green (Go, Flutter 2763 tests, Android e2e).
- **M11 done (2026-12-08)**, except the deploy itself (needs the owner's VPS, domain and keys). Migration 0026
  (`orgs.is_demo`, `orgs.deletion_requested_at`). **Demo org** (`internal/demo`): org `demo`, fictional "Sahyadri
  Farm" (Nashik), three seasons of mango + tomato written through the real API in-process (`server.InProcess`;
  fixed seed, dates relative to today; ≈ 100 tasks, 27 lots, sales/payments, purchases, 4 workers + 4 weeks of
  attendance, tractor + meters, open tasks/alerts; since M13-B8 also an owner-capital journal, a crop loan with its EMIs
  (latest overdue) + insurance + solar subsidy, request → RFQ → 3 quotes → PO partly received, a delivered cold-chain
  trip, a nursery batch transplanted into a rabi tomato crop, hail damage, rooftop solar with 12 bills, a month of
  mandi prices, three weeks of visitors with one on site), insights recomputed; rebuilt nightly after 03:00 IST by the
  worker (`DEMO_ENABLED`, `DEMO_PASSWORD` + prod guard) or `app demo-reset`; seed ≈ 6 s. Reviewer accounts
  `demo.reviewer` (owner) / `demo.worker` (field worker): no forced change, password change → 403 `demo_account`;
  code `demo` reserved for admins. **Org purge** (`orgs.Purge`, catalogue-driven, breaks FK cycles) and **farm
  deletion** by the owner (`/v1/org/deletion`, typed code, 30-day grace, cancel; hourly `orgs.purge` job;
  Settings → Delete farm). **Store readiness**: `docs/STORE.md` (reviewer access, data safety answers from
  DATA_CATALOG, listing), Android release signing from `android/key.properties` (was the debug key). **Hindi pass**:
  ARB files complete (1,066 keys each, placeholders match); ≈ 35 hard-coded English strings moved to l10n (23 new keys, the rest reused)
  (bottom tabs were English in Hindi, Notifications/Files pages, theme, list empty/error/offline states, permission
  dialog, page-load error); the staff-only admin panel stays English. **Perf/cost**: `frontend/tool/size_budget.sh`
  in CI (measured gz: main.dart.js 1,215 KB, main.dart.wasm 1,792 KB, largest chunk 291 KB, app code 3,674 KB;
  limits +15 %); COST.md audit + India hosting; DEPLOYMENT.md India region + demo step.
  Checks: Go all incl. API e2e on PG 18 (new TestDemoSeedM11 = demo login smoke test, determinism, clean purge;
  TestOrgDeletionM11) + vet; Flutter 2795/2795 incl. m11_test; analyze clean; size budget green; Android e2e: run 1 failed (401 on an API step, not reproduced), run 2 cut off by an outer timeout, run 3 passed (8.8 min on this machine, was ~2.5).
- M12 planned (2026-12-08): spec in DATA_MODEL "Livestock", RULES §16, batch plan above.
- **M12-B1 done (2026-12-08)**: migration 0027 (`orgs.modules_on`; catalogue kinds species (6, with gestation
  days) + breed (25 Indian breeds); lookups animal_purpose, animal_exit_reason; feature types coop, pasture;
  animal_groups, animals, animal_events; livestock.* granted to existing roles by template name). Generic optional
  module switch (`perm.Optional`, PATCH /v1/org/settings `modules_on`, access `modules_off`; off = codes held by
  nobody, owners included). Livestock tables served by the work CRUD (`internal/work/livestock.go`: farm from
  group/animal, other_farm check, exit date default, events → last weight / move (scope-checked) / death / flock
  head count, group_not_empty), in work-sync, search, CSV export, users.export (`animal_events_recorded`).
  Flutter: Animals tab (branch 5, before Settings, only when on), animals/groups lists (on farm / left), animal page
  (details, record, move, sold/died, edit, history), group page (animals, add, add several with numbered tags,
  group events), switch in Farm settings; writes via Outbox; en+hi (80 keys).
  Checks: Go all incl. API e2e on PG 18 (new TestLivestockB1; TestAdminCatalogFlow fixed to use `filter[...]`, it
  only passed while the catalogue fit one page) + vet + govulncheck; Flutter 2801 incl. m12_b1_test; analyze clean;
  Android e2e green (8.8 min; no livestock steps yet: B6).
- **M12-B1 follow-up (2026-12-08, user: "animal by animal like plant by plant", no open items)**: per-animal for every
  species incl. poultry at any size: `POST /v1/animal-bulk/:group` (add with numbered tags in one INSERT, event or
  status for a selection or the whole group; one history entry per call; no app cap, server guard 1,000,000 per
  request, the app sends parts of 100,000); groups carry `animal_count`. Events: edit/delete recompute the animal
  (latest weighing / latest move / first death; baselines stamped as `_…` measures keys) and the flock count by the
  difference; kind and target immutable. Flutter: group page = paged animal list (long-press to select, Select all,
  bar: record / move / sold-or-died), add several without limit, history tab, tap an event to edit or delete it.
  Bug found by the e2e and fixed: RecordForm treated create forms prefilled with defaults as edits (hid create-only
  fields, dropped untouched defaults) → `showRecordForm(creating: true)`. Matrix found and fixed: selection bar
  clipped on phones, group buttons under the FAB, last history row under the Record button. e2e script clears the
  app's data first (a cut-off run left a stale session).
  Checks: Go all incl. API e2e (TestLivestockB1, TestLivestockEventsAndBulk: 25,000 hens added in 3.7 s and
  vaccinated in 2.8 s, route coverage complete) + vet; Flutter 2966 (m12_b1_test 9, screen matrix +6 livestock
  screens × 9 sizes × 3 text/lang); analyze clean; Android e2e green with 8 livestock steps (10:40).
  Open TODOs: none. Next: **M12-B2**.
- **M12-B2 done (2026-12-08)**: migration 0028 (item label `milk_withdrawal_days` / `meat_withdrawal_days` /
  `repeat_days`; item categories vet_medicine, vaccine, semen, feed, fodder, mineral; animal_events `item_id` FK,
  `expected_on`, `next_due_on`; animals `milk_withheld_until` / `meat_withheld_until` / `expected_birth_on` /
  `withdrawal_override` (pii free_text, DATA_CATALOG + export `animal_withdrawal_overrides`); groups withheld dates).
  `internal/work/livestock_health.go`: withdrawal from measures or the label (animal = later of own and group's), drug
  issued from stock and returned on edit/delete (bulk: one issue, share stamped per event), next dose + `filter[due]`,
  service → expected birth (species gestation), status/expected birth follow the latest pregnancy check / birth /
  dry-off (with baseline on delete), birth creates up to 20 young with dam/sire/breed (delete removes them unless they
  have records), females only for breeding kinds, sale/cull inside the meat withdrawal needs a reason (single + bulk).
  Event rows carry animal_tag / group_name / item_name. Flutter: animal page Health + Breeding (female) actions,
  withheld milk/meat and expected birth on the card, timeline shows medicine/withdrawal/next dose, Due tab (doses due
  14 d, births 30 d), group Health button, dose fields on the record and bulk forms, reason dialog on
  `meat_withdrawal`, item page "Animal medicine label"; en+hi (33 keys).
  Checks: Go all incl. API e2e on PG 18 (new TestLivestockHealthB2: 3-day withdrawal withholds the cow's milk, stock
  issue/return, meat-withdrawal reason, due list, service → pregnant → birth creates the calf with dam and sire,
  bulk dosing of 300 birds, other org → item invalid / event 404; route coverage complete) + vet + govulncheck;
  Flutter 3058 (m12_b2_test 11, screen matrix + 3 livestock screens × 9 sizes × 3 text/lang); analyze clean.
  Matrix found and fixed: a due row with a long medicine name grew taller than a small phone (title capped at 2 lines).
  Android e2e green with 4 new livestock steps (treat → withheld + stock, service → pregnant → calf, sale needs a
  reason, Due tab) (11:12; run 1 failed only because the flock form's Notes moved below the new dose fields: scroll).
  Open TODOs: none. Next: **M12-B3** (production; uses `milk_withheld` to keep withheld milk out of lots).
- **M12-B3 done (2026-12-08)**: migration 0029 (`production_records`; `lots.product` + `animal_group_id` with one daily
  lot per farm/group/date/product; animal_events kind `sale` + `sale_id`; FK `animals.exit_sale_id`; notes pii →
  DATA_CATALOG + export `production_records_recorded`). `internal/work/livestock_production.go`: records through the
  work CRUD (in work-sync, CSV export), withheld from withdrawal events (also re-evaluated when a treatment is recorded
  later: lot drops to what was sold and is flagged `phi_ok=false`), daily lot kept at the saleable total (409
  `lot_sold` when an edit goes under what was sold), `POST /v1/production-bulk` (session upsert: an Outbox replay
  changes nothing), `POST /v1/animal-sale/:group` (chosen / all / count → `animals` lot + confirmed sale; cancel or
  reject puts the animals back via `money.OnSaleReturned`). Money exports `NextLotCode` / `SellLot`.
  Flutter: milking / collection screen (`/livestock/group/:id/session`, deferred; per cow for milk, one group line for
  eggs/manure; prefilled from what was saved; withheld cows marked; one request via the Outbox), group Production
  tab (session, record, sell a count), Sell in the selection bar (needs see-money), production on the animal page with
  record / edit (fat, SNF) / delete; en+hi (29 keys).
  Checks: Go all incl. API e2e on PG 18 (new TestLivestockProductionB3: session sent twice → recorded once, one lot
  without the treated cow's milk, lot → sale, edit under what was sold → 409, later treatment flags the sold lot,
  eggs of a count flock, sell chosen / all / count, cancel puts them back, meat-withdrawal reason, other org; route
  coverage complete) + vet; Flutter 3145 (m12_b3_test 10, screen matrix + 2 screens × 9 sizes × 3 text/lang); analyze
  clean. Android e2e green with 2 new steps (milking session → withheld cow out of the lot → sale; sell a cow from the
  selection). Run 1 failed: the session screen pops itself after saving and the test pushed the group page first, so
  the pop closed the group page (test now waits). Found and fixed on the way: recording an event asked the work list
  for `sort=-start_date`, which animal_events lack (400 behind the scenes since B1).
  Open TODOs: none. Next: **M12-B4** (feed, fodder & grazing).
- **M12-B4 done (2026-12-08)**: migration 0031 (activity types feeding/grazing; `activities.animal_group_id`;
  `schedules.animal_group_id` + `ration`; `crop_batches.fodder_item_id` + 5 fodder crops; `grazing_moves` with notes pii →
  DATA_CATALOG + export `grazing_moves_recorded`). `internal/work/livestock_feed.go`: feed = done activity on a group
  with inputs (type defaults to feeding, farm from the group), ration lines → each generated task's inputs (per head ×
  head count), grazing moves (one open per group, a new one closes the last, pasture/field checks), `GET /v1/pastures`
  (on now / rest days). Fodder batch lots go into the fodder item. `GET /v1/insights/animal-groups/:id`: feed cost,
  milk, eggs, feed cost per litre / per dozen with missing reasons (no_feed, feed_cost_missing, no_milk, no_eggs).
  Grazing moves in work-sync + CSV export. Flutter: group page Feed tab (cost card, give feed, daily ration, move to
  pasture / take off, lists), Animals → Pastures tab, crop batch form fodder item; tab bars scroll on small phones
  (tests scroll tabs into view); en+hi (38 keys).
  Checks: Go all incl. API e2e on PG 18 (new TestLivestockFeedB4) + vet + govulncheck; Flutter 3235 (m12_b4_test 9,
  matrix + 3 screens × 9 sizes × 3 text/lang); analyze clean; Android e2e green with 2 new steps (12:19).
  Open TODOs: none. Next: **M12-B5** (insights, alerts, sensors, demo).
- **Legal pages from the admin panel (2026-12-08, user request)**: the privacy policy and terms moved from
  `frontend/web/` to `backend/internal/legal/templates/` and are rendered by the API at `/privacy.html` and
  `/terms.html` (also without `.html`; Caddy routes them to the API; links and `#delete` unchanged). Migration 0030
  `platform_settings` (key `legal`; Grievance Officer details pii → DATA_CATALOG, export `platform_settings_updated`).
  Admin panel → **Legal pages** (super_admin edits, support reads): 12 details, how many are still blank, open both
  pages; a blank detail shows on the page as the yellow FILL-IN. Checks: Go all (new TestLegalPages: blanks,
  escaping, version conflict, validation, audit keys only, roles) + vet; Flutter admin_legal_test 5, admin matrix
  +18 (Legal pages × 9 sizes × 2 text scales; the multi-line prices field scrolls itself, so the page is dragged
  from its margin).
- **M12-B5 done (2026-12-08)**: migration 0032 (meter kinds activity, rumination, milk_yield, barn_temp, barn_humidity,
  module livestock; device/meter targets animal + animal_group; models livestock_collar, milk_meter, barn_climate; no
  pii). `internal/insights/livestock_formulas.go` (THI, milk drop, activity change, mortality, laying %, FCR,
  conception, calving interval, days in milk; unit-tested), `livestock_metrics.go` (`GET /v1/insights/animals/:id`;
  herd metrics added to the group endpoint), `livestock_alerts.go` (milk_drop, no_heat, birth_due, dose_due,
  flock_mortality, withheld_sale; sensor rules barn_thi, collar_heat, collar_illness; only while the module is on).
  8 new thresholds; PUT settings now keeps threshold keys left out. Ingest re-runs sensor alerts on livestock readings
  (at most one queued job per org). `work.DueSQL` exported. Simulator `-ago`. Demo: five-cow dairy + 300 layers
  showing milk_drop/no_heat/birth_due/dose_due. Flutter: animal numbers card, herd numbers card on the Feed tab,
  "Put a sensor on" (animal page), livestock thresholds section, livestock alerts open the animal/group; en+hi (26 keys).
  DATA_CATALOG/COMPLIANCE checked: device placement on animals noted, no new personal data.
  Checks: Go all incl. API e2e on PG 18 (new TestLivestockInsightsB5: every rule, sim collar spike → heat alert,
  illness, THI, coalesced jobs, thresholds, module off; TestDemoSeedM11 asserts the livestock alerts) + vet; Flutter
  3243 (m12_b5_test 8; matrix scrolls to the new cards; older B1–B3/record_lines tests scroll past the taller page);
  analyze clean; Android e2e green with 2 new steps (collar on a cow in the UI → baseline + spike → collar_heat alert
  opens her page) (12:38; run 1 failed: the hen's history moved below the fold, the step now scrolls).
  Open TODOs: none. Next: **M12-B6** (battle test).
- **M12-B6 done (2026-12-08)**: battle test, no app code changed. Screen matrix: every livestock form and dialog
  without a case got one (16 forms: add animal/group, record, move, exit, sensor dialog, group record/add animal,
  bulk record/move/exit/sell, milk record, sell by count, ration, graze; plus the withdrawal-reason dialog) × 9 sizes
  × 3 text scales. API e2e: every livestock endpoint already called (route coverage check green). Android e2e: new
  step "add a daily ration and take the herd off the pasture" (first try waited for the ration row below the fold of
  the lazy Feed list; now scrolls). Full regression ×3: Go all + vet on PG 18, Flutter 3702 + analyze clean,
  Android e2e green ×3 (13:28, 13:36, 13:35; one extra run was killed by the script's 900 s limit at the new step,
  not a hang: whole runs now take ~15 min incl. build, close to that limit). Open TODOs: none. **M12 complete.**
- **Every user type battle test (2026-12-08, user request)**: Go `TestRoleMatrix` (8 farm roles × every module's
  list/create/edit/delete, CSV exports, approvals, meters per kind: 2 024 checks) and `TestPlatformRoles` (33 admin
  routes × super_admin/support/catalog_editor/farm owner: 132 checks), both green first time and sent through `probe()`
  so they do not count as route coverage; Flutter `permission_codes_test` (all 102 codes the UI checks exist on the
  server). Android e2e: 3 new "roles UI" steps (Field worker: own task only, ticks it done; Viewer: no add buttons;
  Accountant: Money only, server refuses a task). Bugs found and fixed: (1) **lists kept the previous user's rows
  after sign-out** on a shared phone (app-wide providers outlived the session): new `SessionScope` gives each session
  a fresh provider container (session_scope_test); (2) floating buttons' default hero tags clashed when leaving the
  shell (debug assertion; fab_hero_test; `heroTag: null` on all 18). The e2e script's limit is now 20 min (runs ~15).
  Checks: Go all + vet; Flutter 3706 + analyze clean; Android e2e green ×3. Open TODOs: none.
- **M13-B1 done (2026-12-11)**: double-entry ledger. Migration 0033: accounts (IN template seeded on first use,
  system accounts renamable not deletable, `exp:<category>` accounts on first use), journal_entries/lines (immutable,
  balanced, reversal-only, `J<yy>-NNNNN`), fiscal_periods with lock, purchases.received_on/paid_direct. Posting is done
  by deferred DB triggers at commit (`ledger_sync_<table>` → `ledger_post`, one live entry per source: edits reverse
  and re-post) for purchases, sales, sale returns, payments, expenses, worker ledger, stock moves and assets; nightly
  depreciation + `ledger_mismatch` alert (`ledger_drift`); locked period → 409 `period_locked`. `internal/ledger`:
  accounts, manual journals (approval kind `journal`) + reverse, periods, trial balance / P&L / balance sheet /
  account ledger / cash & bank book, CSV + Tally XML export, backfill (`POST /v1/ledger/backfill`, `app
  ledger-backfill`). Module `ledger` (Partner/Manager/Accountant all, Viewer view; amounts need see_money). Flutter:
  Money → Books (Reports, Journal + new journal, Accounts, Periods, export, repair) + account ledger page; en + hi.
  As built vs plan (RULES §17 updated): triggers instead of a Go call per handler (ARCHITECTURE decision 15); purchases
  go to stock at the total incl. tax (stock reconciles with the stock module; input_tax kept for later); one `workers`
  account with a per-person sub-ledger. Journal lines carrying worker money are personal data: column comments,
  `users.export` (journal_lines_worker, journals_written), DATA_CATALOG row.
  Checks: `TestLedgerB1` (every money flow posts balanced entries, reports agree, rebuild + backfill twice = same
  books, locked period refuses back-dated writes, approval, access, drift alert + repair); every API e2e test now
  ends with `checkLedger` (trial balance 0, no drift, for every org) — all green. Go all + vet; govulncheck clean
  after `golang.org/x/net` v0.64.0 + `toolchain go1.27.5` (new stdlib/x/net advisories). Flutter 4035 + analyze
  clean; screen matrix +12 Books screens/dialogs × 9 sizes × 3 text scales (found and fixed: report picker and
  account-type picker overflowing, long amounts eating the row on 320 px at ×1.5, period buttons beside the dates).
  Android e2e green with 3 new Books steps (trial balance balanced, manual journal through the UI, close the year →
  back-dated expense 409 → reopen). The e2e found a pre-existing bug, fixed: a spray's re-entry interval blocked any
  farm-level task, so the herd could not be fed for 24 h after a spray anywhere on the farm; group tasks without a
  field-level place are now not blocked (field work still is; regression in TestLivestockFeedB4; RULES §3).
  Open TODOs: none. Next: **M13-B2** (loans & finance records).
- **M13-B2 done (2026-12-11)**: loans & finance records. Migration 0034: party kinds lender/insurer/government;
  `loans` (terms + cached disbursed/outstanding), derived `loan_installments`, `finance_records`; `ledger_acct` makes a
  `loan:<id>` liability account (23xx) on first use; `ledger_sync_payments` posts loan allocations (in: Cr loan;
  out: Dr loan by principal + Dr interest). `internal/money`: loan_schedule.go (pure: emi/reducing/flat/bullet,
  moratorium, replay: due interest → due principal → next installments; prepayment re-schedules, tenure or emi),
  loans.go (CRUD, /v1/loans/preview, `rebuildLoan` on every loan or payment change incl. approvals/deletes, split written
  back into the allocation), finance.go (CRUD). Module `loans` (Partner/Manager/Accountant all, Viewer view). Alerts
  loan_due/loan_overdue, finance_due/finance_overdue. Export sections `loans_recorded`, `finance_records_recorded`;
  DATA_CATALOG rows. Flutter: Money → Loans & finance (loans list, loan page with schedule, receive / repay /
  prepay, its payments with delete; finance records list + form; new-lender picker); payments of a loan open the loan
  page (generic payment form no longer crashes on a loan allocation); en + hi.
  Checks: unit `TestLoanSchedule*`/`TestLoanReplayPartThenPrepay` (1,00,000 @ 12 % EMI 12 m: principal sums 1,00,000,
  interest 6,618.55); e2e `TestLoansB2` (disbursement, part payment interest-first, prepayment fewer months / smaller
  EMI, delete + term edit rebuild, interest in expense, principal on the loan account, overdue + finance alerts,
  access/tenancy, export, checkLedger) — Go all green + vet + govulncheck; Flutter 4224 + analyze clean; screen
  matrix +7 loans screens × 9 sizes × 3 scales (found and fixed: AmountRow's LayoutBuilder inside a dialog);
  Android e2e green with 3 new loan steps (fixed two FAB-tap-during-tab-animation flakes, incl. the B1 period step).
  Open TODOs: none. Next: **M13-B3** (procurement).
- **M13-B3 done (2026-12-11)**: procurement. Migration 0035: doc_counters + `doc_next_no` (PR/RFQ/PO/GRN<yy>-NNNN),
  purchase_requests(+lines), rfqs(+lines, parties), quotes(+lines), purchases.po_no/quote_id/ordered_on/expected_on,
  purchase_lines.freight, purchase_receipts(+lines), vendor_reviews, `vendor_score()`; `ledger_sync_purchases` posts
  one entry per goods receipt (event `grn:<id>`). `internal/stock/procurement.go` (requests, RFQs, quotes, landed-cost
  comparison, award → purchase + approval → `placeOrder`), `receipts.go` (partial GRN to stock at cost incl. tax +
  freight share, close short, auto review, review edits). Party rows carry `score`. Export sections
  purchase_requests_raised, goods_received, rfqs_written, vendor_review_notes; DATA_CATALOG row. Flutter: Stock gains
  Requests and RFQs tabs; request form, RFQ form, RFQ page (comparison with best per line marked by icon + word,
  quotes, award with reason), PO page (order, goods receipt through the Outbox, close, review edit, printable PO PDF);
  supplier score on the party list; en + hi.
  Checks: `TestProcurementB3` (3 quotes → lowest landed awarded, non-lowest needs a reason → PO with expected date →
  two partial GRNs, ledger per receipt, late delivery on-time 5 → 2, score 0.4/0.4/0.2, approval holds a PO, close
  short, tenancy/access, export, checkLedger) — Go all green + vet + govulncheck; Flutter 4496 + analyze clean;
  screen matrix +10 procurement screens × 9 sizes × 3 scales (found and fixed: request row action eating a small
  phone's row); Android e2e green with 3 new procurement steps (RFQ from a request, typed quote + award, GRN).
  Open TODOs: none. Next: **M13-B4** (trips & cold chain).
- **M13-B4 done (2026-12-11)**: trips & cold chain. Migration 0036: trips (`TRP<yy>-NNNN`, own vehicle or hired
  transporter, driver, from/to, odometer, fuel, freight, range, delivery proof), trip_loads (sale line/lot/purchase/
  animal/stock move), trip_excursions, lots.cold_excursion, meter kind `cargo_temp` + target `trip`, sensor model
  `cold_chain_logger`, crop attrs `store_temp_min/max` (seeded for tomato, grapes, mango, pomegranate, banana, onion),
  `ledger_sync_trips` (freight when delivered), back-fill of old sale transport into delivered trips, module `trips`.
  `internal/money/trips.go` (CRUD, depart/deliver/cancel, loads, typed readings; offline retries harmless),
  `internal/coldchain` (excursion = out of range ≥ N min until back in range; judged in the same tx from trip writes,
  manual readings and sensor ingest; event alert `cold_excursion`, trip + lot flags). Sale transporter/vehicle now
  read-only, sale shows its trips; trace/recall show excursions; lot flag cleared by hand; a logger leaving a trip
  leaves its readings with it; trip photos = attachments. Export `trips_driven`, `trip_notes`; DATA_CATALOG row.
  Flutter: Stock → Trips tab, trip form (also from a sale: "Plan a trip"), trip page (depart / typed reading /
  attach logger / add lot / deliver with proof + photos / cancel), lot trace flag + clear, recall flag; en + hi.
  As built vs plan: freight on a sale stays (buyer-facing charge), only transporter/vehicle moved; photos via
  attachments instead of a photo column.
  Checks: unit `TestFind`/`TestGaps`; e2e `TestTripsB4` (simulated logger 9 °C for 40 min on a 2–8 °C load →
  alert inside the ingest, lot flagged on lot/trace/recall; catalogue range; delivered → freight in P&L and owed to
  the transporter; retries, status rules, see_money, tenancy, permissions, gaps, logger move, export, back-fill,
  checkLedger) — Go all green + vet + govulncheck; Flutter 4661 + analyze clean; screen matrix +6 trip screens × 9
  sizes × 3 scales (no overflow found); Android e2e `E2E_TEST=m13_b4` green (~1 min; found and fixed: trip
  dialogs disposed their text fields during the closing animation). Tests split: shared e2e helpers in
  `integration_test/e2e_support.dart`, one e2e file per batch from B4 on (docs/TESTING.md); the long flow is the
  M0–M13-B3 regression, not re-run per fix (its helper move is analyzer-checked only).
  Open TODOs: none. Next: **M13-B5** (nursery & weather damage).
- **M13-B5 done (2026-12-11)**: nursery & weather damage. Migration 0037: nursery_batches (`NUR<yy>-NNNN`, counts
  and cost as caches) + nursery_logs (germinated/ready observed, culled/transplanted/sold added, inputs issued from
  stock, other costs, stage notes), lots.nursery_batch_id (seedling lots), incidents.event/start_on/end_on,
  incident_impacts (target, area %, qty lost + unit, est. loss typed or from the crop's latest sale price).
  `internal/money/nursery.go` (create with seed issue, logs with client ids, undo returns stock / removes an
  untouched seedling lot, transplant → crop batch planting material, close), `internal/money/impacts.go` (CRUD,
  per-incident view with weather days + claims, per-batch view), `costs.BatchImpactCond` shared with
  `insights.BatchMetrics` (new metrics planting_cost — in cost — weather_loss, weather_loss_kg). Routes under
  crops.* and risks.* (no new permission module). Export `nursery_notes`, `impact_notes`; DATA_CATALOG row.
  Flutter: Work → Nursery tab, nursery batch page (counts, rates, cost per seedling, Record sheet through the
  Outbox, undo, close/reopen), incident page (event + days, weather, claims, damage add/remove; opened from the
  incident list), report-incident asks the weather event, suggestions carry it, crop batch page shows nursery
  planting material and weather damage; en + hi.
  As built vs plan: nursery history is its own nursery_logs (stage_logs belong to crop batches); incident
  start/end are dates; event is a fixed list, not a lookup; est. loss uses the latest sale price until B6 adds
  market prices (B6 plan updated).
  Checks: e2e `TestNurseryB5` (500 sown via 5 × 100 trays with 50 g seed → 430 germinated → 30 culled → 400 ready →
  400 transplanted: 86 % / 93.02 % / ₹0.40 a seedling, planting material + planting_cost on the crop batch; hail
  on two fields → weather_loss 8000 (typed + sales-estimated) and 150 kg, unpriced impact = reason; weather days,
  claim; seedling lot sold + undone; seed back on delete; retries, counts, closed, see_money, tenancy, permissions,
  export) — Go all green + vet + govulncheck; Flutter suite + analyze clean; screen matrix +3 screens (Work:
  nursery, Nursery page, Incident page) and the batch page's damage section × 9 sizes × 3 scales; Android e2e
  `E2E_TEST=m13_b5` (sow → germinate → cull → transplant on the phone; hail damage added on the incident page,
  shown on the crop batch).
  Open TODOs: none. Next: **M13-B6** (energy bills, solar ROI, market prices).
- **M13-B6 done (2026-12-11)**: energy bills, solar ROI, market prices. Migration 0038: utility_bills (electricity
  meter, provider, consumer no., period, units billed, fixed/energy/tax, export kWh/credit, total, paid/status;
  unique per meter + period start), `meter_use()` (a meter's use over dates from readings + daily rollups),
  `ledger_sync_utility_bills` (Dr Electricity / Cr payables or cash), meter kind `grid_export`, market_prices (org rows
  private, api rows shared), impact est_source `market`, module `market` (role grants). `internal/money/bills.go`
  (CRUD, metered units / mismatch / tariff / export rate on read, payment allocations `bill_id`), `internal/market`
  (CRUD, CSV import, sale hint, Agmarknet job + config `AGMARKNET_API_KEY/ENDPOINT` with prod guard),
  `internal/insights/solar.go` (`SolarROI` pure + `GET /v1/insights/solar/:id`), weather-damage estimate = market
  modal price first. Export `utility_bill_notes`; DATA_CATALOG row.
  Flutter: Assets → Bills tab (list with mismatch, bill form, mark paid, delete), meter form gets "machine or plant"
  (target asset) and the grid-export kind, solar savings card on the machine page, Stock → Market prices tab (list,
  price form, CSV paste import), sale form market hint with the gap; en + hi.
  As built vs plan: O&M = breakdown repair costs (expenses cannot target an asset); subsidy = finance_records kind
  subsidy on the asset; ROI uses average monthly savings × 12 × useful life; market_prices key includes variety and
  grade; CSV-imported rows stay private (only the api job writes shared rows); bills are online (no Outbox) like
  finance records; bill payment_id became payment allocations.
  Checks: unit `TestSolarROI`; e2e `TestEnergyMarketB6` (12 bills + 12 months of readings → tariff 8, export rate 3,
  ₹3,500/month, payback 60 months, ROI 400 % = hand calc; 10 % mismatch flag; ledger + checkLedger; payment
  allocation, has_payments, cash bill; CSV import good/bad rows; hint 2500/quintal → 25/kg; impact estimate switches
  to the modal price and back; Agmarknet fake server → shared rows both orgs read, cannot edit; see_money, tenancy,
  permissions, export) — Go all green + vet + govulncheck; Flutter 4828 + analyze clean; screen matrix +3 screens
  (Assets: bills, Stock: market prices, price import) + solar card on Asset page + sale hint × 9 sizes × 3 scales;
  Android e2e `E2E_TEST=m13_b6` (bill typed on the phone, solar payback on the machine page, CSV pasted, sale hint).
  Open TODOs: none. Next: **M13-B7** (visitor register).
- **M13-B7 done (2026-12-12)**: visitor register. Migration 0039: lookup list visit_purpose (8 values), visits (farm,
  name, phone AES-GCM, organisation, purpose, host member/person, vehicle no., people count, in/out time, material
  in/out, checklist jsonb, ack, notes; PII comments, retention 1 year), `visit_overstay()`, module `visitors` (role
  grants). Backend: `visits` is a records spec (generic CRUD gained kTime, kChecks and the encrypted `phone` flag),
  filter on_site, overstay on read; alert `visitor_overstay` (threshold `visitor_close_hour`, default 18, checked hourly
  by insights.Job); job `visitors.purge` hard-deletes visits older than a year with their history. Export
  `visit_records`; DATA_CATALOG row.
  Flutter: More → Visitor register (gate page: On site now / All visits, Check in through the Outbox with a client id,
  one-tap Check out, overstay flag, edit/delete; biosecurity checklist only when livestock is on), Alerts & costs gets
  "Visitors should leave by (hour)"; en + hi.
  As built vs plan: Supervisor gets view+create+edit (check-out is an edit); closing time is one org-level hour (no
  per-farm hours); after-hours arrivals overstay at the next day's closing time; "purged nightly" became an hourly
  job (same result).
  Checks: e2e `TestVisitorsB7` (Outbox replay with the same key → one row, same id without key → 409; phone stored
  encrypted and read plain; validation incl. out before in; on site + search; overstay alert opens then resolves on
  check-out; tenancy, permissions, conflict, export; purge removes a 1-year-old visit and its history) — Go all green
  + vet + govulncheck; Flutter 4884 + analyze clean; screen matrix +2 screens (Gate: on site + check-in form, Gate:
  all visits + visit edit) × 9 sizes × 3 scales; Android e2e `E2E_TEST=m13_b7` (overstay shown, check-in on the
  phone stored once with checklist and ack, both checked out → nobody on site).
  Open TODOs: none. Next: **M13-B8** (battle test).
- **M13-B8 done (2026-12-12)**: battle test, no app code changed. API e2e: route coverage meter green (522 of 522
  routes called). Screen matrix +4 cases (nursery transplant form, damage impact form, trip logger picker, new-lender
  dialog) × 9 sizes × 3 scales. Hindi: all 1,794 keys translated, no hard-coded English in M13 screens. Android e2e
  `E2E_TEST=m13_b8` (P&L, balance sheet, cash book, account ledger, journal reversal, market price typed by hand).
  Demo org gets a season of M13 data (`demo.business`; `TestDemoAdminReset` checks every module, balanced entries and
  one overdue EMI). Full regression ×2 (owner stopped at 2 of the planned 3): Go all + vet + govulncheck, Flutter
  4992 + analyze clean, Android e2e all (flow + m13_b4–b8) green twice (27 min each).
  Open TODOs: none. **M13 complete.**
- Before launch (owner): buy the India VPS, follow DEPLOYMENT.md, set
  `DEMO_ENABLED/DEMO_PASSWORD`, make the Play upload key, fill the Play forms from STORE.md.
- M11 follow-up (2026-12-08): Lighthouse run (results in FRONTEND.md#web-performance): app perf 0 → mobile 58 /
  desktop 72 after giving the splash real text (Flutter's canvas had no LCP); a11y 100. Latin Noto Sans subset
  (≈ 620 → 165 KB per weight), `web/robots.txt`. Privacy policy page `frontend/web/privacy.html` (DPDP Act roles,
  data, processors, retention, rights, deletion without the app at `#delete`, Grievance Officer) — Lighthouse 100 ×4;
  owner fills the FILL-IN placeholders. Terms page `frontend/web/terms.html` (Lighthouse 100 ×4) + Settings →
  Open-source licences. Still open: no deploy (no server or credentials); iOS (no Mac).
- Push not verified live: needs the user's Firebase project (service-account key for the server, client values and
  the web push VAPID public key in `env/*.env`).
- Open TODOs: (31) M10b scope cuts: interlock editor and command history done in M10c-B7 (device page); per-device
  downlink key, vendor-cloud pump starter commands and timed stop interlocks done in M10c-B8. Still open: real
  hardware payloads and real vendor-cloud APIs must be checked against the seeded generic command spec / a
  connection's paths before field use (no vendor is known yet: the adapter is generic, tested against a fake);
  pump starters registered before migration 0023 lack the "Pump running" meter (re-register).
  (30) M10 scope cuts: vendor-cloud pollers done in M10c-B8 (configurable HTTP/JSON adapter, `/v1/vendor-connections`;
  one GET per device per poll, no vendor batch endpoints, no OAuth token refresh: static token header only); solar < 70 % rule built in B4 (a cloudy day = farm weather clouds > 50 % is skipped; no weather = counted). Done in
  M10c-B7: readings + reading_daily in `/v1/export/*.csv` (CSV only, no JSON), meter/sensor charts (day/week/month,
  last year outline), device edit/new token/disable/delete, ingest-key screen, alert-bound editor; manual readings added for days older than 89 days after that day was rolled up are
  folded into reading_daily since M10c-B7 (on delete min/max/first/last of that day stay as they were); Android UI
  e2e covers the device page, ingest keys and vendor clouds since M10c-B9.
  (29) M9 scope cuts: document upload/open/edit, certification, inspection (+ findings), risk, ecology, training and
  cover-plan screens done in M10c-B7 (offline through the Outbox since M10c-B10; inspection page a router route and ecology species picker since M10c-B11; knowledge `doc_ids` and inspection
  `corrective_ids` in the app since M10c-B10); media DELETE 409 tested against the in-memory store since M10c-B11. Done in M10c-B6: tasks created/re-assigned into an absence go to the
  cover (DB trigger; since M10c-B11 it also pushes the cover and bumps `reassigned`); weather →
  incident suggestions (Records → Incidents card); structured findings (`/v1/inspection-findings`, API only until
  the B7 inspection screens — done).
  (28) M8 scope cuts: push + daily digest done in M10c-B3 (live FCM unverified; web push built in M10c-B11); "Ask your farm" done in M10c-B8 (no live Claude call made: needs the
  user's `ANTHROPIC_API_KEY`; online only; no streaming, the answer comes whole; English/Hindi answers follow the org
  language or the question's); charts done in M10c-B7
  (Insights → Months: one figure by month with last year; meter charts; plant page in B6; per-batch weekly harvest + direct cost chart on the batch page since M10c-B10); rules, costs, season/month facts, threshold editor and lot dates done
  in M10c-B4. Both rules and the label dose per area done in M10c-B11 (a dose per litre of spray stays peer-only);
  maintenance due stays a generated task (task_overdue covers it); readings in CSV export since M10c-B7; search_index table replaced by per-source name search.
  (27) M7 scope cuts: asset page (details, edit, delete, valuation), plan editor + mark done, breakdown list/edit,
  meter create/edit, irrigation form + log, lab tests, water sources done in M10c-B7; asset/breakdown/plan/lab-test
  writes, hour logs and irrigation go through the Outbox since M10c-B10; irrigation has a plot picker (M10c-B10);
  machine and energy/fuel lines done in M10c-B4 (energy/fuel in "+ Record" and the task page since M10c-B10); readings monthly partitions are made hourly by `sensors.rollup`; asset_purchase creates the assets on receive (M10c-B5;
  first farm, type tool/other — edit them after); valuation = straight line without salvage value (M10c-B7; no
  revaluation or disposal entry); warranty/insurance expiry alerts done in B4; weather events → incidents (M9); OWM One Call 3.0 needs a paid-by-call subscription (1,000 free/day)
  — the worker logs the key's plan check at start since M10c-B8 (`weather.CheckPlan`); a live test runs with a key
  (`go test -run OWMLive ./internal/weather`) but no live OWM call has been made yet (no key here).
  (26) Mostly done in M10c-B5. The lot label shows a QR code of the lot code (`qr`, BSD-3, pure Dart, drawn by
  `shared/widgets/qr_view.dart`; added with the user's OK). Print and in-app scanner done in the M10c-B11 follow-up. Recall screen (Harvest → recall icon:
  by product + dates; lot trace → recall icon: by lot) and the record-lot stock-item picker done in M10c-B10. A
  return credit cannot exceed what the buyer still owes
  unless `refund` (M10c-B11: an outgoing payment linked to the return); complaints scope-filtered by farm since B11; one grade per lot (regrade = split); plant yield (Σ lot_sources) shows in M8 insights.
  (1) Done in M5: a role without money modules gets 404 on /v1/expenses, payments, budgets, worker-ledger,
  payables (TestMoneyFlow).
  (25) M5 scope cuts (payments/budgets/dues screens and mixed, editable payments done in M10c-B5; payments stay
  online-only); wages: only daily wage is computed
  from attendance (monthly/piece by hand as `wage_earned`); `activity_labour` → wage_earned
  done in M10c-B4 (piece rate / agreed pay; daily and monthly workers stay on attendance); attendance and people scope-filtered by the worker's farm since M10c-B11; `finance_records` table not built (do with M9 documents
  or M8 reminders); worker-balance alert ("owed > N days' wage") and "no attendance by 6 pm" nudge wait for M8 alerts; TestMoneyFlow mints member
  tokens directly (auth limit 10/min/IP); the sign-in flow itself stays covered by TestTenancyFlow.
  (3) Done in M4 (approval engine). M5 done: payment/expense/worker_advance call `approvals.Request` and register appliers.
  (21) Done in M10c-B5 (forms, offline moves, transfer, unit conversion, inputs returned on delete). Still open:
  the item page lists stores that have stock, any farm feature can be a store (no `store` flag on features).
  Done in M10c-B10: purchase receive through the Outbox; one pack per item ("bag of 50 kg", unit `pack`) and
  density (kg/l, weight ↔ volume) in stock.Convert; unit picker in the "+ Record" and task-page inputs.
  (22) Done 2026-12-06: Android UI e2e covers M4 and passes (M0–M4, ~2.3 min): add item (UI), storekeeper purchase over the
  threshold [API] → owner approves in the Approvals inbox (UI) → receive in Stock (UI) → balance 100 → spray with input at FIFO
  + harvest inside PHI refused [API] → Stock shows 90. It found and we fixed: platform admins saw Stock/Approvals menu items
  (pushed Sign out off-screen), Stock lists stale after reopening (provider now auto-dispose).
  (23) Done 2026-12-06: spray UI. "+ Record" → Spray shows product (catalogue crop-protection items, cached offline, banned
  left out) with the label's PHI/REI/max dose, dose, PPE; client checks dose ≤ label max and PPE before "already done".
  Ticking a spray done (Today/Work) asks "PPE worn?" and sends `chem.ppe_confirmed`. Server refusals (PHI, REI, approval)
  show their message and keep the form open. Offline writes the server later refuses now show a 10 s snackbar ("not
  saved: <reason>") instead of vanishing. Android e2e adds: record spray (UI) → tick done with PPE prompt (UI) → harvest
  on the same plot refused with the PHI reason (UI); passes (M0–M4, ~2.6 min).
  (24) Done 2026-12-06: screen sizes. `test/responsive_test.dart` renders Today, Work, Stock, Approvals, Record (spray),
  Sign in, Change password, Farms, Farm map and Plot grid at 320×568, 360×800, 412×915, 800×360, 800×1280, 1366×768 with
  text ×1.0, ×1.5 and Hindi ×1.3 (180 cases). Fixed: "+ Record"/"Add item" buttons covered a row's Mark done on small
  phones with large text (now icon-only below 360 dp of effective width + 96 px list clearance); plot-grid legend and
  colour-by picker overflowed at ×1.5. Not covered there: admin panel (desktop-first) and the map editor's edit mode.
  (5) Done in M10c-B2 (members/roles screens).
  (6) Tests all run locally (2026-12-05): Go incl. API e2e, Flutter 14/14, and the browser e2e
  `frontend/integration_test/e2e_flow_test.dart` passes in headless Chrome (chromedriver in
  C:/Users/khara/dev/chromedriver). UI steps: admin TOTP sign-in, enrol (state picker), forced password change,
  catalogue approve, lookup list pick + add + rename. [API] steps until screens exist: roles/members, farmer
  catalogue add. Debug switches: E2E_STOP_AFTER, E2E_FAIL_AFTER, E2E_HOLD_ON_FAIL. CI job `e2e-web` uses the same
  command but has not run on GitHub yet.
  (12) Done in M10c-B7: admin Countries, Units, Regions (states → districts, add) tabs, full plan editor (every
  limit, unlimited when empty, features, active, new plan), catalogue item edit (name/brand/manufacturer; attrs as
  `key = value` lines and the parent crop since M10c-B10). Admin stays English-only and outside the screen matrix (desktop-first); regions renamed/deleted since M10c-B11.
  (13) M2 check deviation: the "≥ 50 fps on a mid-range device profile" check is a unit benchmark of the grid
  painter's CPU work per pan frame (50k plants, 3 zoom levels, ~1.2 ms/frame on the dev PC vs a 20 ms budget,
  test/farm_test.dart). M10c-B9: on-device profile run `integration_test/perf_grid_test.dart` (50k plants, pan +
  pinch, `flutter drive --profile`, docs/TESTING.md) on the Android 11 emulator: UI thread build p90 2.45 ms, p99
  6.2 ms, 1 of 656 frames over 16 ms; raster p90 30 ms, but the emulator draws with a software GPU (swiftshader),
  so raster says nothing about a phone. Still open: the same run on a physical mid-range phone (none here).
  (14) Area unit done in M10c-B2 (Settings picker; farm screens use the org's unit). Admin plan limits in acres or hectares and the map label in the org unit since M10c-B11; the server's `yield_per_acre` stays per acre (a stored metric). Map shapes: move, vertex drag, add/remove a corner and
  free-hand outline done in M10c-B6 (the outline replaces the selected shape; no new shape from a drawing — add the
  area first). Plant page done in M10c-B6 (long-press a plant on the grid → Open plant page).
  (15) Done in M10c-B6: select by variety, colour by yield this year (fifths by rank) and by last done task
  (`/v1/plots/:id/plant-stats`, loaded when picked; online only). Variety names: first 100 catalogue varieties.
  (16) Done in M10c-B2. Role editor names modules by their API key ("Tasks assign"), not translated.
  (17) M3 scope cuts: multi-place records and activity lines done in M10c-B4, list filters match any place and `/v1/work-sync` carries targets + lines since M10c-B11; `sop_id` for M9. Done in M10c-B6: task page
  (edit title/type/status/priority/due/assignee/notes, delete, line list with remove; adding inputs/labour/machine/
  energy-fuel lines since M10c-B10), board + month calendar views, crop-batch create/edit + stage log (offline),
  schedules list + form, observation page with photos (field workers attach with observations.create; photos need
  the network and a synced record). Task/batch/schedule/observation edits and deletes go through the Outbox since
  M10c-B10 (creates of batches and schedules stay online).
  (18) Done in M10c-B6: tasks created offline show in Today (by due date, "waiting to sync") until the server has them.
  (19) Done 2026-12-06: M0–M3 verified. Go: all API e2e flows pass on PG 18. UI: `e2e_flow_test.dart` now covers M2/M3
  (add farm UI, record task via "+ Record", overdue in Today, tick done, Work list) and passes on the Android emulator
  (API 30, `bash frontend/tool/e2e_android.sh`, ~2.5 min). It found and we fixed: dialogs/sheets in Farm screens
  closing the page instead of themselves (crash on phones), Work list overwritten by a racing first load, Today/Work
  out of sync after "done", Field worker role unable to tick its own tasks (migration 0006). Browser e2e: CI only.
  (20) Done 2026-12-06: `orgAccessProvider`/`canProvider` (lib/core/access) load `/v1/org/access` (cached offline) and hide
  Mark done, + Record (and its options), Add farm, map Edit layout/Add, plot bulk actions when the role lacks the code.
  Done in M10c-B2: whole tabs/More items hidden by `.view`, money amounts and entry by `see_money`.
