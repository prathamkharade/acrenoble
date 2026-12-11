# Rules & behaviour

## 1. Permissions (Go registry → `GET /v1/permissions` → role editor toggles)
Code = `<module>.<action>`; actions: view, create, edit, delete, approve, export (only those that make sense).
Modules: structure, plants, crops, observations, activities, tasks_assign, harvest, stock, purchases, parties,
sales, people, attendance, worker_money, expenses, payments, budgets, finance_records, assets, water, energy,
weather, tests, documents, knowledge, waste, ecology, compliance, risks, reports, members, roles, approvals,
settings, sensors, catalog (view/create: search the shared catalogue, add private items). Extra flags: `see_money` (hide every amount/price/cost when off),
`visibility=assigned` (only records assigned to or created by me), scope (farms/blocks/fields).
Role editor UI: modules grouped (Farm, Work, Stock, Money, People, Assets, Records, Admin), each with an
"all on/off" switch plus per-action switches. A preview shows "what this role sees". Owner role cannot be edited.
Enforced server-side only (the UI just hides). Permissions are cached per (role_id, role.version) in memory.

## 2. Approvals (org switch `approval_enabled`; off by default for single-owner orgs)
Kinds: purchase, asset_purchase, payment, expense, worker_advance, chemical_application, sale_discount.
Rule = kind + min_amount + approver (role or `reports_to` chain). Pending items can be saved and edited, but
the money/stock effect is posted only after approval. Owners auto-approve their own. Every decision is logged.
Chemical application approval also checks: product registered/approved status, dose within catalogue range,
PPE confirmed, and no harvest planned inside PHI.

## 3. Required data policy (what is compulsory)
Only identity and links are required (marked `*` in DATA_MODEL). Defaults fill most of them (today's date, me as
assignee, the place currently open, priority normal). Everything else is optional. A completeness meter per
farm/field/batch shows which missing fields block which reports ("Add plot areas → unlocks yield per acre").
Always required for safety/traceability: chemical application → product, qty, target, date, applicator;
harvest → date, target, qty+unit; money → amount, date, person/party.
**Optional modules never block anything.** If no livestock, energy, machinery, sensors etc. are recorded:
the module simply has no rows. Every report, metric, alert and export works from whatever exists and
labels absent parts ("Energy cost not included: no readings recorded") instead of failing or showing zero
as if measured. Owners can switch whole modules off in Settings → "Things we do on this farm" (hides them
from navigation, forms and reports for the whole org). Switching back on loses nothing. No form has a
required field that belongs to another module.

## 4. Update frequency (manual now; sensors replace rows marked S)
| Frequency | Data | Reminder |
|---|---|---|
| Event (when it happens) | activities incl. irrigation, sprays, harvest, purchases, sales, expenses, money given/received, breakdowns, incidents, waste, weather events | — |
| Daily | attendance; task status; harvest in season; rain gauge (S); irrigation water (S, flow meter) | evening nudge if empty |
| 2–3× week in season | scouting observations per block (pest/disease/weed); fruit/flower counts on sample plants | schedule |
| Weekly | crop stage per batch; stock spot-check of chemicals/fuel; pending approvals review | Monday task |
| Monthly | electricity/solar meter readings (S); borewell water level (S); full stock count; plant measurements on a 5–10 % sample; budget vs actual | 1st of month |
| Per season | plant census (dead/missing/replaced); field status; batch close-out with yield; targets | batch start/end |
| Yearly / 2–3 y | soil test per field (yearly for orchards, ≤3 y otherwise); water quality test per source (yearly); insurance/certification renewals; asset valuation | from `next_due` / expiry |
| Continuous (S, later) | soil moisture, weather station, tank levels, cold store temperature, pump energy | thresholds → alerts |

## 5. Metrics & missing-data reasons
Every metric endpoint returns `{value, unit, completeness, missing:[{code, entity, id, label, fix_path}]}`.
Example: yield/acre for Field F2 = null, missing `[{code:"area_missing", entity:"plot", id:…, label:"Area of
Plot P3 not entered", fix_path:"/farm/plot/…/edit"}]`. Partial values show "based on 7 of 9 plots".
Core formulas (per batch/field/plot/plant, season or year; units normalised via `units.to_base`):
- Cost of production = Σ input cost (FIFO) + labour cost + machine cost (fuel + hourly rate or depreciation) +
  water/energy cost + directly allocated expenses + share of overheads (by area, configurable; off by default).
- Cost per kg = cost ÷ harvested kg · Revenue per kg/plant/acre from sale lines through lots.
- Water per kg, kWh per kg, fuel per acre, labour hours per tonne, N/P/K kg per acre (catalogue nutrient % × qty).
- Survival % = alive ÷ planted; plant yield = Σ lot_sources at plant level.
- YoY: the same entity, same season, years N…N-4, side by side; plants keep their position history
  (replacement chain), so comparisons stay correct after replanting.

## 6. Anomaly flags & alerts (nightly job + on write where cheap; thresholds editable per org)
- Plant yield ≥ 40 % below its own 3-season average (needs ≥ 2 seasons), or below the plot's 10th percentile.
- Plot/field yield per plant or per acre ≥ 25 % below last year or below peers of the same crop and variety.
- Input use per acre > 150 % of the batch median or the catalogue maximum dose; repeated disease on the same plant (≥ 3 seasons).
- Harvest scheduled inside the PHI window after a spray; re-entry before REI. A task on an animal group placed only
  at farm level (feeding, milking, vaccinating in the shed) is not in the sprayed field and is not blocked by its REI
  (since M13-B1); the same task with a field, block, plot or plant on that place is.
- Stock below minimum, expiry within 30 days, negative stock; budget > 90 % / > 100 %.
- Task overdue; no attendance recorded by 6 pm; worker balance owed > N days' wage.
- Maintenance due (hours/days); warranty/insurance/certificate/document expiry within 30 days; soil/water test due.
- Readings out of range (soil moisture, cold store temperature, tank level); sensor silent > 6 h; solar
  generation < 70 % of the 7-day median on clear days.
- Outstanding customer payment beyond credit days.
Each alert links to the evidence (chart) and suggests an action (create task). Delivery: in-app always,
FCM push for high severity, daily digest. No SMS.

## 7. Farm map & plot grid (bookmyshow-style)
- Schematic, not geographic: each farm has its own canvas (no coordinates). Shapes are polygons snapped to a
  grid. If nothing is drawn, blocks → fields → plots auto-layout as a treemap sized by area. Distant lands =
  separate farms in the same org.
- Editor: add/move/resize/vertex-edit shapes, place feature icons (well, borewell, building, tank, gate…),
  undo/redo. Saves as one versioned layout document per farm (conflict → server wins, user is told).
- Plot grid: create with `rows × plants per row` (+ spacing, stagger, numbering start/direction). Irregular
  shapes: per-row length, or paint cells as vacant/blocked (path, building, well, rock, outside boundary).
  Select by tap, drag-rectangle, whole row/column, or filter ("all sick", "variety X"). Bulk actions: mark
  vacant/blocked/dead/removed, replant (new plant at the same position, history linked), set variety/
  planted date, record observation, create activity or harvest for the selection.
- Rendering: one CustomPainter per plot with viewport culling. Labels hidden below 12 px per cell. Heat-map
  level of detail below 4 px. Colour-by switch (status, health, yield vs average, variety, last activity, flag)
  always has a legend, and the colours are backed by shapes/icons. Large plots are not loaded until opened.

## 8. Offline & sync
Offline: Today, tasks, activities, observations, harvest lots, attendance, worker ledger, expenses, readings,
plant marking, and reading any farm/plot opened before. Client-generated uuidv7 ids allow references
between offline records. `GET /v1/sync?since=` returns changed reference rows + tombstones per org (scope-filtered).
Plants come as packed per-plot arrays with an ETag. Writes go through `Outbox` (Idempotency-Key). The ledger
tables (activities, worker_ledger, stock_moves, readings) are append-mostly, so conflicts are rare. Edits use `version` → 409.

## 9. Shared catalogue & lookups
Lookups: admins add, rename, reorder, deactivate or merge values. Records store ids, so renames show
everywhere. A merge re-points references in a background job. Catalogue: a farmer types → typeahead over
approved + own-org private items → picks one, and its attrs prefill the form (price, supplier stay per org on
`items`). "Add new" creates a private item usable at once and queued `pending` for admins. Admins edit,
approve, reject or merge duplicates (references re-pointed). Attr schemas per kind are defined in code and
validated. Seeds: crops/varieties for top Indian crops, common fertilisers (FCO grades), pesticides
from the CIB&RC registered and banned lists (status flag: banned/restricted blocks selection), common machines.

## 10. Sensors (built so manual and sensor data share `meters`/`readings`)
| Sensor | Where | Changes |
|---|---|---|
| Soil moisture + temperature (+EC), 2 depths | 1 per irrigation zone/major plot | irrigate on need, not calendar; water per kg |
| Weather station (rain, temp, RH, wind, solar; + leaf wetness in orchards) | 1 per farm | disease-risk alerts, spray windows, ET0 |
| Pulse water-flow meter | each pump/main line | real irrigation volumes, leak detection |
| Borewell level (pressure) / tank level (ultrasonic) | wells, tanks | groundwater trend, dry-run protection |
| Energy meter (Modbus) / smart pump starter | pumps, cold store | kWh per kg, outages, remote pump |
| Cold store temp/RH | stores | spoilage alerts |
| Solar inverter cloud API | solar | generation, faults |
| Soil pH / NPK probe | sample plots | nutrient trends (cheap probes are trend-only; lab tests stay the reference) |
| Leaf wetness + PAR/solar radiation | orchard canopy | fungal-disease risk models, photosynthesis/ET |
| Dendrometer / fruit-size band | sample trees | water stress, fruit growth curve |
| Smart pheromone/sticky trap counter | per block | pest counts → early pest alerts (insect images only) |
| Drip line pressure + inline water EC/pH | after filters, line ends | clogging/leak, fertigation quality |
| Diesel tank level, machine hour meter (hours only, no GPS) | tanks, tractors | fuel per acre, theft, service by hours |
| Polyhouse/nursery temp, RH, CO2 | protected cultivation | climate control |
| Chemical/fuel store door + smoke sensor | stores | security, fire |
| (M12) livestock activity collars (no GPS), milk meters, barn temp/RH | sheds | heat, illness, yield |
Recommended transport: LoRaWAN IN865 (long range, battery). Use one 8-channel gateway with 4G backhaul per
farm site, and a self-hosted ChirpStack (on our VPS: light) or TTN. Wired/Modbus devices go through a
LoRaWAN or 4G bridge. Vendor clouds (solar, pump starters) through server-side API pollers.
Our side (M10): `sensor_models` catalogue (admin adds new models + decoder), `devices` with per-device token
(HMAC hash), `POST /v1/ingest` (batched JSON), ChirpStack/TTN webhook adapters, per-org rate limits, rollups,
90-day raw retention, device health (silent/battery) alerts, simulator CLI for every model. GPS trackers
are excluded by the no-location rule. Before buying, verify the band (WPC) and get current vendor quotes.
Built in M10 (see API.md): every row above except M12 collars is a seeded model (the M12 row came in M12-B5:
livestock_collar, milk_meter, barn_climate); a new model = admin form (spec +
`fixed`/`json` decoder) or, for a new payload format, a decoder in `internal/sensors/decode`. Vendor-cloud pollers
(solar, pump starters) are not built yet: those models take pushed JSON values.
Built in M10b (automation): models with `commands` are actuators (seeded: LoRaWAN valve and pump controllers).
Safety rules: every user command is requested, then confirmed in a second step within 5 min; block interlocks are
checked at both steps and an unknown/stale reading blocks (fail safe); on-commands carry a duration (1–720 min) the
device enforces itself; stop interlocks (tank empty, dry run = power ≈ 0 while on) queue the stop with no confirm;
stop/close is never blocked; one open command per device; nothing is queued offline; every command, refusal and
automatic stop stays in `device_commands`. Delivery: ChirpStack/TTN downlink API (org ingest key) or device pull.

## 11. Framework changes (research outcome)
Added: crop batch/season concept; unified activity ledger with cost lines; data provenance; approvals;
worker money ledger; harvest lots + traceability/recall; PHI/REI safety checks; cover/handover; waste;
ecology; SOPs/lessons; completeness meter; government schemes/subsidies/insurance (PM-KISAN, PMFBY,
PMKSY micro-irrigation subsidy, Soil Health Card) in finance_records/documents; local land units; mandi
prices (Agmarknet); banned/restricted pesticide flags; QR lot labels.
Merged (no duplicate registers): plant activity + pest treatment + fertilizer + irrigation + machine usage +
labour allocation → activities; water sources + buildings + borewells + fencing → features; all inventory
sections → items with categories; land documents + certificates + invoices → documents; reports (cat. 25) are
generated, not entered; technology (cat. 24) is infrastructure, not a register.
Removed: all GPS/coordinates/satellite/drone items; employee photographs, addresses, bank details; visitor
register and CCTV (v1). Deferred: livestock, grazing, dairy, poultry (M12); carbon accounting.

## 12. Demo account (M11)
Org `demo`, owner `demo.owner` + `demo.manager` + `demo.worker` (different roles). One 12-acre mango + guava
orchard (2 blocks, 6 fields, ~2,400 plants with planted gaps, sick trees and anomalies) plus a 20-acre
vegetable/field-crop farm at a distant site; 3 seasons of activities, harvests, sales, worker ledger,
readings from the simulator. Seeded deterministically; a nightly job resets it. Credentials are in the store
review notes, not in the repo. Admin can reset on demand.

## 13. Cost guardrails
Dashboards read only `metric_facts` (nightly rollups, incremental by changed entities). Readings are
partitioned with rollups and 90-day raw retention. Weather: OpenWeatherMap One Call (1,000 calls/day free,
then roughly $0.0012–0.0015 per call: verify on openweathermap.org/price, and check commercial terms
before launch). Points are shared and rounded to 0.1°, so nearby villages share one. 2 fetches/day (05:30 and
17:30 IST) only for points whose farms were active in the last 7 days. That gives ~500 points inside the free
tier, and a daily call cap in config stops runaway bills. The farmer app never calls OWM directly (the key stays
server-side). Geocoding: once when the owner saves the place (village/city + district + state + IN). If there
is no match, the district is used, and the matched name is shown for confirmation. Catalogue/lookups are cached by clients with ETag. Delta sync, not full lists. Photos are WebP ≤ 1600 px,
documents gzip, per-plan storage quota. Plant grids are packed arrays. Search is a single GIN index table.
Push via FCM (free). No SMS. Per-org rate limits on ingest. record_history is partitioned and pruned after 3 y.

## 14. Brand, colours, readability
`brand.yaml` (name, short name, tagline, package id, seed colours) is the single source. `task brand` rewrites
`frontend/env/*.env` (APP_NAME), `web/index.html` + `manifest.json`, Android `android:label`, iOS
`CFBundleDisplayName`, `backend/.env.example` APP_NAME. Flutter reads the name from env only.
Palette (green = growth/trust is the agri norm. Field research on farmer apps points to contrast, large text
and few taps as the real readability issues, so we optimise for sunlight):
| Token | Light | Use |
|---|---|---|
| primary (leaf green) | #1E6B3A | buttons, FAB, selected nav: white text 6.5:1 |
| secondary (harvest saffron) | #E07B00 | brand accent, highlights, charts: dark text only (5.7:1) |
| tertiary (soil brown) | #6D4C2F | earth/land elements, map blocks |
| surface / background | #FBF8F2 / #FFFFFF | warm paper, less glare than pure white panels |
| on-surface text | #1C1B17 | body text 16:1 |
| status (all ≥ 4.5:1 on white) | ok #2E7D32 · warn #965A00 · danger #B3261E · info #1565C0 | always paired with icon + label |
Light theme default (better outdoors), dark theme available. Body text 16 sp minimum, key numbers 20–28 sp
with tabular figures, 48 dp touch targets (56 dp for primary field actions). Font: Noto Sans + Noto Sans
Devanagari, bundled. Contrast is checked in a widget test (AA minimum, AAA for body text). Before M11, run a
short outdoor test with 3–5 farmers.

## 15. Public repository (all rights reserved, see LICENSE)
The code is public, so security must never depend on it being secret.
- **Secrets**: only env vars (server) and GitHub `production` environment secrets (deploy). Every new secret
  (OWM_API_KEY, FCM service account, CHIRPSTACK_API_KEY / webhook secret, DEMO_PASSWORD, device-token
  pepper…) goes into `backend/.env.example` as empty or `DEV-ONLY…`, and into `config.validate()`'s
  production guard with a test in `config_test.go`. Client env files are public by design. gitleaks runs in CI.
- **No real data in git**: seeds, fixtures and demo data are synthetic (invented names, no real farms).
  Demo/reviewer credentials, dumps, exports, DPIA and the incident register live outside the repo (`private/`
  and `exports/` are gitignored). No server IPs, hostnames of internal services, or admin usernames in docs.
- **No default accounts**: the first super_admin is created with `app create-admin` (password from stdin),
  never by a migration or seed.
- **Authorisation is the security boundary**: every rule is enforced server-side. Every milestone's e2e adds
  cross-org (another org's id → 404) and permission-denied (toggle off → 403/404) cases for its endpoints.
  Admin routes need TOTP. Login, ingest and geocoding are rate-limited. Ids are uuidv7, never sequential.
- **Dependencies** (because the app is closed-source and shipped through app stores, *not* because the repo is
  public): code linked or bundled into our binaries/app must be permissive (MIT, BSD, Apache-2.0, ISC, Zlib,
  MPL-2.0, OFL for fonts). No GPL/AGPL/SSPL/BSL libraries inside our code. Separate programs we only run
  (Postgres, Caddy, ChirpStack, CI tools, any GPL server tool in its own container) are fine under any
  open licence. Add a licence check to CI in M0 (`go-licenses` for Go, a pubspec licence scan for Flutter).
- **Attribution** (Settings → About → Licences, plus the weather card): OpenWeather data (CC BY-SA 4.0),
  data.gov.in/Agmarknet (GODL-India), CIB&RC lists (public government data), Noto fonts (OFL, registered via
  `LicenseRegistry`).
- **GitHub settings** (do once the remote exists): secret scanning + push protection, private vulnerability
  reporting, Dependabot alerts, branch protection on `main` (CI required, no force-push), "require approval
  for workflow runs from outside collaborators", `production` environment limited to `v*` tags with a
  required reviewer. GHCR images contain no secrets (all config at runtime). They may be public.
- Outside pull requests are not accepted (LICENSE). Issues may be disabled or limited to bug reports.

## 16. Livestock (M12, planned 2026-12-08)
- Module `livestock` (view/create/edit/delete/export) behind Settings → "Things we do on this farm" (off by
  default; nothing else changes when it is off). Scope by farm like the rest (animals/groups carry `farm_id`).
  Built in B1 as a generic switch: `orgs.modules_on` + `perm.Optional`; while off nobody holds the module's codes.
  Seeded roles: Partner/Manager all, Supervisor view/create/edit, Field worker view/create, Accountant view/export,
  Viewer view (migration 0027 grants them to existing orgs' roles of those names).
- Two ways to keep animals: **per animal** (any species, poultry included, like plants in a plot: tag required) or
  **per group count** (`head_count` changed by birth/purchase/death/sale events). Both can mix. Per animal works at
  any flock size: add any number with numbered tags in one request, select animals (or the whole group) and record /
  move / mark sold or dead for all of them at once (`/v1/animal-bulk`); no limit in the app (decided 2026-12-08).
- Events are the history: editing or deleting a weighing, move or death recomputes the animal from its remaining
  events, and a flock's count from the difference; kind and animal/group are fixed once recorded.
- **Withdrawal periods** (safety, like PHI): a treatment/vaccination with a drug whose label has milk/meat
  withdrawal days sets `withdrawal_*_until`. Milk/eggs recorded for that animal/group inside it are `withheld`
  and are not added to a saleable lot; selling an animal for meat inside it needs a reason (logged).
  Built in B2: days from the event's measures, else the item's label; 0 days = none; until = date + days (the product
  of that date onwards to `until` inclusive is withheld); the animal's effective date is the later of its own and its
  group's; selling/culling with exit_on ≤ that date needs `withdrawal_override` (422 `meat_withdrawal`, also in bulk).
  The medicine is issued from stock (qty per animal).
- Doses repeat: `next_due_on` (default date + item `repeat_days`); the due list is the latest dose per animal/group,
  kind and item with a next date (Animals → Due: next 14 days, overdue first; births expected in 30 days).
- Breeding: heat → service (AI or bull) → pregnancy check → expected birth (species gestation from the catalogue:
  cattle 283 d, buffalo 310 d, goat/sheep 150 d) → birth creates the offspring with dam/sire filled in.
  Built in B2: services/checks/births/dry-offs only for females; status follows the latest pregnancy check / birth /
  dry-off (a dry cow keeps her expected birth); deleting a birth removes its young unless they have own records.
- Production: one row per target per day/session/product; the daily total of saleable milk/eggs goes to a lot
  `L<yymmdd>-NNN` (product, group) automatically, so sales/receivables/trace work unchanged.
  Built in B3: units per product (milk l/kg, eggs pcs, meat/wool kg, manure kg/quintal/t); withheld = milk/eggs dated
  inside an event's withdrawal (event date ≤ day ≤ until) of the animal, its group, or (group rows) any animal of the
  group; the daily lot is keyed farm + group + date + product and holds Σ(qty − rejected) of the rows not withheld.
  Editing/deleting a row below what the lot already sold is refused (409 `lot_sold`); a treatment recorded afterwards
  is never refused: the lot drops to what was sold and is flagged `phi_ok=false` (sold during a withdrawal).
  The milking screen sends one request per session, upserted per row, so an Outbox replay records nothing twice.
  Eggs and manure are entered per group even when birds are kept one by one.
- Selling animals (B3): chosen animals, the whole group, or a number of a count flock become one confirmed sale on a
  lot of product `animals` (qty = heads); meat-withdrawal rule as above; cancelling/rejecting the sale brings them back.
  Needs livestock.edit and see-money.
- Feed, fodder & grazing (B4): feed given is a done activity on the group with input lines, issued from stock at FIFO
  cost like crop inputs (home-grown fodder: a harvest_in layer without cost takes the item's price). A daily ration is
  a schedule on the group; per-head lines are multiplied by the group's head count when each day's task is made
  (later changes to the group do not change tasks already made). A fodder crop batch names its fodder item; its lots
  go into that stock. Grazing: one open move per group; a new open move ends the previous one on its in_on; rest days
  of a pasture = today − the last day a group left it.
  Feed cost per litre = Σ issued cost of feed lines on done group activities in the period ÷ litres of milk recorded
  for the group (all milk, withheld included: the animals ate the feed); per dozen eggs the same over eggs ÷ 12.
  Missing reasons: no_feed, feed_cost_missing (a line not issued, or no price), no_milk / no_eggs.
- Metrics (RULES §5 style, with missing-data reasons): milk per animal per day, lactation yield, days in milk,
  calving interval, conception rate; eggs per hen-day, feed conversion ratio, mortality %; feed cost per litre /
  per dozen / per kg live weight; pasture rest days.
- Alerts: milk ≥ 25 % below the animal's 7-day average; no heat seen ≥ 60 d after birth; expected birth in 7 d;
  vaccination/deworming due (schedules); flock mortality > 1 %/day; withheld product scheduled for sale; barn
  temperature/THI over limit (sensor); collar activity spike (heat) or drop (illness).
- Sensors (RULES §10 row M12): collars (activity/rumination, no GPS), milk meters, barn temp/RH as seeded
  `sensor_models`, readings attached to animal/group targets.
- Built in B5 (migration 0032; formulas `internal/insights/livestock_formulas.go`, unit-tested; metrics
  `livestock_metrics.go`; rules `livestock_alerts.go`; API.md has every definition):
  - Metrics. Animal: milk per day (litres ÷ days with milk), lactation yield and days in milk (last birth → dry-off
    after it, or today), calving interval (mean days between births), conception rate (services followed by a
    "pregnant" check or a birth before the next service). Group: milk per animal-day (÷ cow-days with a record), laying %
    (eggs ÷ birds now × days), mortality % (deaths ÷ heads now + those deaths), weight gain (each animal's last
    weighing in the period − the one before; group sample weighings × heads), FCR (feed kg ÷ gain; feed only in g, kg,
    quintal, t), feed cost per kg gained, conception rate. Milk kg ÷ 1.03 = litres. Pasture rest days: B4.
  - Alerts (thresholds editable, defaults): milk_drop 25 % (session by session against the 7 days before, ≥ 3 days),
    no_heat 60 d, birth_due 7 d, dose_due 3 d (one alert per group, not per hen), flock_mortality 1 %/day (flocks and
    batches), withheld_sale (a lot flagged phi_ok=false still in store or sold in the last 14 days: tell the buyer),
    barn_thi 72 (NRC THI; high from 79), collar_heat +80 % / collar_illness −40 % (mean of the last 2 h against the
    earlier readings of 7 days, ≥ 12 of them). Livestock rules run only while the module is on; the sensor ones also
    run seconds after a livestock reading (ingest enqueues `sensors.alerts`; at most one queued per org).
  - Sensors: models `livestock_collar` (activity index, rumination min/h), `milk_meter` (litres per milking),
    `barn_climate` (temp, RH); meter kinds activity, rumination, milk_yield, barn_temp, barn_humidity (module
    livestock); a device may sit on an animal or a group (Animal page → Put a sensor on). Milk-meter readings stay
    readings (milk for lots is still entered per session). Simulator `-ago` backfills a baseline.
  - Demo org: livestock on, a dairy of five cows (a month of milking sold daily, weekly feed, breeding history) and a
    layer flock of 300 (eggs, mortality, sample weighings, RD vaccine), built to show milk_drop, no_heat, birth_due,
    dose_due.


## 17. Business & site (M13, planned 2026-12-11)
- **Ledger is derived, never typed twice** (built M13-B1): every money write is posted in its own transaction by
  deferred triggers (`ledger_sync_<table>` → `ledger_post`, BACKEND.md "Ledger"); one live entry per source (entity,
  id, event), so retries and the backfill are idempotent. Edits to a source
  post a reversal + new entry. Users only type manual journals (approval kind `journal`). Totals shown elsewhere
  (cash book, receivables, budgets) must reconcile with the ledger; a nightly check raises `ledger_mismatch`.
- Accrual basis (as built): purchase received → Dr stock (Dr fixed assets for an asset purchase) / Cr payables at the
  purchase total **incl. tax** (the stock module values stock at cost incl. tax, so issues credit stock at the same
  cost and the stock account reconciles; `input_tax` stays for GST-registered farms later); paid on the purchase →
  Dr payables / Cr cash. Sale confirmed/paid → Dr receivables / Cr sales at subtotal − discount; freight paid by the
  farm → Dr freight / Cr the transporter's payables (cash when none); a return → Dr sales returns / Cr receivables at
  its credit; a cancelled sale reverses its entries and its returns'. Payment → cash (method cash or none) or bank
  (bank/upi/cheque); allocations to purchases hit payables, to sales receivables; the unallocated rest goes to
  receivables for a buyer or a refund, payables for everyone else. Expense → its category account (`exp:<id>`, cost
  target kept) / Cr cash, bank or payables (method credit). Worker money → one `workers` account with a per-person
  sub-ledger, moved by `effect`: the other side is wages (earned, bonus), cash/bank (paid, advance, loan,
  repayment) or worker adjustments (deduction, adjustment). Stock at move cost: issue Dr inputs used / Cr stock
  (return the reverse), damage/adjust-out → stock loss, adjust-in → stock gain, a manual purchase_in → opening
  balances; produce (lots, sales) and transfers are not valued. An asset entered with a cost outside a purchase →
  Dr fixed assets / Cr opening balances. Depreciation: straight line `cost / (useful_life_y × 12)` per completed
  month from the purchase month, capped at cost, stopped when sold/scrapped, posted by the nightly insights job;
  locked months are left alone; deleting the asset reverses it. Pending/rejected records post nothing.
- Periods: a posting (or a reversal) dated in a locked fiscal period is refused (409 `period_locked`); periods do not
  overlap; reports read posted entries; the balance sheet shows profit not yet closed as equity.
- **Loans** (built M13-B2): methods emi (standard annuity on the reducing balance), reducing (equal principal +
  interest on the balance), flat (interest on the starting balance every month), bullet (interest monthly, principal
  at the end); moratorium months are interest-only; each line is rounded to 2 decimals, the last installment absorbing
  the rounding; installment n falls due n months after the start (clamped to month end). The schedule is derived:
  regenerated from the terms and every posted repayment replayed oldest first. A repayment pays the interest of the
  installments already due (oldest first), then their principal, then the next installments in order; a prepayment
  clears what is due and takes the rest off the principal (a `prepayment` line), regenerating the future installments
  — by default the same installment amount, fewer months (option `emi`: same months, smaller installment); partly
  paid future installments keep what was paid. Disbursements are payments in from the lender up to the principal.
  Interest is expensed when paid (cash basis for interest; no accrual of unpaid interest). Alerts: `loan_overdue`
  the day after a due date, `loan_due` 7 days before.
- **Finance records** (built M13-B2): insurance, subsidy, scheme, tax and other records with dates and amounts, no
  postings (money goes through payments); `finance_due` 7 days before due_on / end_on while applied/active/claimed,
  `finance_overdue` once passed (an end date only for 30 days).
- **Procurement** (built M13-B3): lowest landed cost = (price + tax + freight share) per item unit; the quote's
  freight is shared by line value incl. tax (equally when every line is 0). Best = lowest landed per unit per line
  (ties: all marked); awarding a line where the quote is not the best needs a reason. An award (whole quote, or some
  lines) makes a purchase that goes through the `purchase` approval; approved → ordered at once with a PO number and
  expected date = today + the quote's delivery days. Goods are received in parts: accepted = received − rejected,
  never above what is still open; accepted goods go to stock and payables at price × (1 + tax) + freight per unit,
  per receipt; rejected goods cost nothing. Every line fully accepted, or the order closed short → received, total =
  accepted value. A purchase with receipts cannot be cancelled or received in one go. Each receipt writes a review:
  on time 5/4/3/2/1 for ≤ 0 / ≤ 2 / ≤ 5 / ≤ 10 / more days late (no expected date → not rated), quality the same
  steps for 0 / ≤ 2 / ≤ 5 / ≤ 10 / more % rejected, price for awarded ÷ best landed ≤ 1 / 1.05 / 1.10 / 1.20 / more
  (no quote → not rated); people can correct a review. Vendor score = 0.4 on-time + 0.4 quality + 0.2 price over
  the last 12 months (parts not rated drop out and the weights re-normalise; needs ≥ 2 reviews, else "not enough
  data"); the manual party rating stays as a separate note.
- **Trips** (built M13-B4): planned → en_route (depart) → delivered (deliver: received by, condition good/damaged/
  partial/rejected, photos as trip attachments) or cancelled; deliver without depart sets both times. Own vehicle
  (asset) or hired transporter (party), never both. Loads: sale lines, lots, purchases, animals, stock moves (once
  each per trip); only while planned/en_route. Freight paid by the farm (default) posts when delivered: Dr freight
  (target the trip's farm) / Cr payables of the transporter, or cash for an own vehicle; cancel/delete reverses.
  A sale's transporter/vehicle are read-only since B4 (old ones back-filled into one delivered trip per sale, no
  freight: the sale keeps posting its own); freight on the sale itself stays (who pays the buyer-facing charge).
  Create, depart, deliver and typed readings accept offline retries (client id / already in that state).
- **Cold chain**: range per product (catalogue attrs `store_temp_min/max` of the lots' crops, narrowest overlap;
  overridable per trip, cleared → catalogue again); readings are cargo_temp meters on the trip (a logger device placed
  on it, or typed); excursion = a run of readings outside the range from its first reading to the first reading back
  in range (or the last one, "ongoing") lasting ≥ N min (`cold_excursion_minutes`, default 30, 5–720); judged in the
  same transaction as every reading, range or load change; one high alert `cold_excursion` per excursion (an event
  alert: people close it); the trip and every lot it carries get `cold_excursion` (the lot keeps it until cleared by
  hand). Typed readings more than 60 min apart show as "gaps". A logger moved to another trip leaves its old meters
  and readings with the old trip. Excursions show on the lot (trace), recall and sale views.
- **Nursery** (built M13-B5): germinated and ready are counts observed (the latest log wins); culled, transplanted
  and sold add up. Germination % = germinated / sown; survival % = (transplanted + sold + ready still in the
  nursery) / germinated, ready still in the nursery = max(ready − transplanted − sold, 0); cost = seed and inputs
  issued from stock (FIFO, already in the ledger as inputs used) + other costs typed (not posted: pay them as
  expenses); cost per seedling = cost / (transplanted + sold). Plants alive = (germinated, else sown) − culled;
  culled, ready and moved plants never exceed what was raised (422 `too_many`). A transplant carries cost / plants
  alive at that moment per plant into the crop batch (same crop only) as planting material, counted in its cost
  (`planting_cost`). Seedlings sold become a lot (pcs) sold through the normal sale flow. Undoing a log returns its
  stock and removes an untouched seedling lot. A closed batch takes only stage and cost notes.
- **Weather damage** (built M13-B5): an impact needs a target and either area % or qty lost (a unit with the qty);
  est. loss is typed, or else qty lost × the crop's latest sale price (confirmed/paid sales of that crop from a
  year before to 30 days after the incident; same unit kind) — since B6 the market modal price comes first; no price →
  empty, a missing-data reason on the batch's `weather_loss`. A batch's impacts = on the batch, or on its fields and
  plots while the incident's days overlap its season. The incident page shows the weather days it covered and the
  insurance claims citing it (finance_records.incident_id).
- **Energy** (built M13-B6): bill mismatch when |billed − metered| > 5 % of metered (metered = the meter's readings over
  the period: last reading on/before the end − last before the start; no reading → no flag). A bill posts Dr
  Electricity / Cr payables of the power company (no company → paid in cash). Solar savings per month = self-used kWh
  (solar meters on the plant − grid_export meters on it; no export meter → all counted as self-used, with a reason) ×
  effective tariff (energy charge / units billed over the farm's bills of the last 12 months) + exported kWh × export
  rate (export credit / export kWh) − O&M (the plant's breakdown repair costs that month); payback months = net cost
  (cost − subsidies not applied/rejected/expired) / average monthly savings; ROI % = (average monthly savings × 12 ×
  useful life − net cost) / net cost. Missing tariff, readings, cost or life → missing-data reason, not zero.
- **Market prices** (built M13-B6): rows typed or imported from CSV are the org's own (private); the Agmarknet job
  (data.gov.in key, once a day, the states orgs are in, commodities matched to shared catalogue crops by name or
  attrs.agmarknet, ₹/quintal) writes shared rows every org reads but cannot change. The sale form hints the latest
  modal price ≤ 7 days old for the lot's crop, per the lot's unit, and the gap to the typed price. Weather-damage
  estimates use the modal price (latest in the 30 days up to the incident's last day) before the latest sale price.
- **Visitors** (built M13-B7): no ID numbers or photos of people; phone optional (encrypted); visits checked in
  more than 1 year ago are hard-deleted with their history (hourly job); livestock farms show the biosecurity checklist
  (footbath, clean clothes, no animal contact in 48 h) besides the safety briefing; "on site now" list for
  emergencies; overstay = still checked in after the org's closing hour (`visitor_close_hour`, default 18:00, Alerts
  & costs) of the day they came (after-hours arrivals: the next day's) → alert `visitor_overstay`, checked hourly.
