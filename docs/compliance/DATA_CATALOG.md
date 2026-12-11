# Data catalog — what to collect, why, how to store it

Rule zero: **don't collect it unless a v1 feature needs it.** Every field below must map to a purpose and a
lawful basis; if you can't name both, drop the field. Keep this file in sync with column comments
(`task db:pii-report`).

## Storage tiers (pick per field)
| Tier | How | Use for |
|---|---|---|
| T0 plain | normal column | non-personal data, user-chosen display names, content the user publishes |
| T1 protected | plain column + access control + disk encryption + excluded from logs | email, name, address, order history |
| T2 encrypted | `secure.Keyring.Encrypt` (AES-256-GCM) + `Index()` blind index if lookups needed | phone, national IDs, date of birth, precise location history, bank IBAN, tokens from third parties |
| T3 special | T2 + DPIA + explicit consent/legal basis + per-access audit + shortest retention | health, biometrics, religion, sexuality, ethnicity, political views, trade-union, genetic, criminal records, children's data |
| Never store | — | card numbers/CVV (use payment provider tokens), raw passwords (argon2id only), OTPs (HMAC only), government ID images unless legally required (use a KYC provider) |
| Pseudonymise | HMAC/truncate | IP addresses, device IDs, analytics identifiers |

## Platform data (already in the kit)
| Data | Table.column | Tier | Basis | Retention |
|---|---|---|---|---|
| Email | users.email | T1 | contract | account + grace |
| Phone | users.phone_enc/phone_hash | T2 | contract | account + grace |
| Name | users.name | T1 | contract | account + grace |
| Password hash | users.password_hash | argon2id | contract | account |
| Terms/privacy acceptance, consents | users.terms_*, consents | T1 | legal obligation (proof) | account (+ legal hold if disputed) |
| Sessions (UA, IP hash) | sessions | T1/pseudo | legitimate interest: security | session + 30 d |
| Security events | audit_log (ip_hash) | pseudo | legitimate interest: security | AUDIT_RETENTION (1 y) |
| OTP | otp_codes | hashed | contract | 1 d |
| Uploaded files | media + object storage | T1 (T3 if health docs) | contract | until deleted / account |
| Task / observation free text (UI asks not to name people) | activities.notes, observations.notes | T1 | contract (org is fiduciary, we process) | org lifetime + grace |
| Livestock free text (UI asks not to name people) | animal_groups.notes, animals.notes, animal_events.notes, production_records.notes, grazing_moves.notes | T1 | contract (org is fiduciary, we process) | org lifetime + grace; events the member recorded exported under `animal_events_recorded`, production records under `production_records_recorded`, grazing moves under `grazing_moves_recorded`. Tags (ear tag / Pashu Aadhaar) identify animals, not people |
| Grievance Officer name, email, postal address (published by law on the privacy page) | platform_settings.value (key `legal`) | T1 | legal_obligation | until replaced by a super admin; who last changed it: `users.export` `platform_settings_updated`; audit log keeps the keys changed, never the values |
| Vet on an animal event (reference to a party, may be a person) | animal_events.party_id | T1 | contract | org lifetime + grace; the party row itself is catalogued above |
| Reason for selling/culling an animal inside its meat withdrawal (free text, may name a person) | animals.withdrawal_override | T1 | legal obligation (food safety record) | org lifetime + grace; also in the animal history; exported under `animal_withdrawal_overrides` |
| Task assignee (reference to a member) | activities.assignee_id, schedules.assignee_id | T1 | contract | org lifetime + grace; exported under `activities_assigned` |
| Party (supplier/buyer…) name, contact person | parties.name, parties.contact_name | T1 | contract (org is fiduciary, we process) | org lifetime + grace |
| Party phone | parties.phone_enc | T2 | contract (org is fiduciary, we process) | org lifetime + grace; never in record_history |
| Party free text (UI asks not to name people) | parties.notes | T1 | contract | org lifetime + grace |
| Worker (no login) name, type, job, skills, joined/left dates, accommodation flag | people.name, type, job, skills, joined_on, left_on, accommodation | T1 | contract (org is fiduciary, we process) | org lifetime + grace; exported under `worker_record` when linked to a login |
| Worker phone, emergency contact name and phone (third party) | people.phone_enc, emergency_contact_name, emergency_phone_enc | T2 (name T1) | contract (org is fiduciary) | org lifetime + grace; never in record_history |
| Worker wage rate (financial) | people.wage_rate | T1 | contract | org lifetime + grace; hidden without see_money |
| Worker free text (UI: no health, ID or bank details) | people.notes | T1 | contract | org lifetime + grace |
| Worker's farm (workplace) | people.farm_id | T1 | contract | org lifetime + grace; exported under `worker_record` (`farm`) |
| Attendance (present/half/absent/leave/off, hours; no leave reason) | attendance | T1 | contract (employment record) | org lifetime + grace; exported under `attendance` |
| Worker money ledger (advances, wages, repayments; method only, no account numbers) | worker_ledger.amount, effect, method, notes | T1 (financial) | contract (business record) | org lifetime + grace; never deleted (reversing entries); exported under `worker_ledger` |
| Books: worker sub-ledger lines and manual journal text (M13-B1; lines are posted from worker_ledger, never typed) | journal_lines.person_id (+ debit, credit), journal_lines.memo, journal_entries.narration | T1 (financial), free text | contract (business record) | org lifetime + grace; immutable (corrections are reversals); exported under `journal_lines_worker`, `journals_written` |
| Loans (M13-B2; amounts and terms of the farm's borrowing — personal when the farm is one person; no account numbers) | loans.principal, rate_pct, purpose, notes; loan_installments (derived) | T1 (financial), free text | contract (business record) | org lifetime + grace; exported under `loans_recorded` |
| Trips (M13-B4; vehicle runs and delivery proof) | trips.vehicle_no, driver_id, received_by, from_text, to_text, notes | identifier (vehicle registration), T1 (link to a person, a name), free text | contract (business record) | org lifetime + grace; exported under `trips_driven` (the user's person is the driver) and `trip_notes` (written by the user) |
| Visitor register (M13-B7; people who came to the farm — no ID numbers or photos) | visits.name, phone_enc, organisation, vehicle_no, material_in, material_out, notes | T1 (name, affiliation), T2 contact (AES-GCM, optional), identifier (vehicle registration), free text | legitimate interest (site safety, biosecurity, emergencies) | 1 year after check-in, then hard-deleted with its history by job `visitors.purge`; exported under `visit_records` (visits the user logged) |
| Electricity bills (M13-B6) | utility_bills.consumer_no, utility_bills.notes | identifier (consumer / account no.), free text | contract (business record) | org lifetime + grace; exported under `utility_bill_notes` (bills the user recorded) |
| Nursery & weather damage (M13-B5) | nursery_batches.notes, nursery_logs.notes, incident_impacts.notes | free text (T1, may name people) | contract (business record) | org lifetime + grace; exported under `nursery_notes` and `impact_notes` (written by the user) |
| Procurement (M13-B3; purchase requests, RFQs, goods receipts, supplier reviews) | purchase_requests.requested_by, notes; rfqs.notes; purchase_receipts.received_by, notes; vendor_reviews.note | T1 (link to a user), free text | contract (business record) | org lifetime + grace; exported under `purchase_requests_raised`, `goods_received`, `rfqs_written`, `vendor_review_notes` |
| Finance records (M13-B2; insurance, subsidies, schemes, tax dues) | finance_records.ref_no (policy / application no.), amount, premium, notes | T2 (identifier), T1 (financial), free text | contract (business record) | org lifetime + grace; exported under `finance_records_recorded` |
| Activity labour lines (who did which work: hours, piece units, agreed pay, frozen cost; piece-rate pay posts `wage_earned` with `worker_ledger.activity_id`) | activity_labour.person_id, hours, units, amount, cost | T1 (employment, financial) | contract (business record) | org lifetime + grace; exported under `activity_labour` |
| Expenses (who paid, amount) | expenses.paid_by, amount, notes | T1 | contract (business record) | org lifetime + grace; exported under `expenses_paid_by_me` |
| Sale transport (vehicle registration may identify a sole-trader driver; no driver name/phone kept) | sales.vehicle_no | T1 | contract (business record) | org lifetime + grace; exported under `sales_transport_recorded` |
| Sale returns and buyer complaints free text (UI asks not to name people) | sale_returns.reason, sale_complaints.details, sale_complaints.resolution | T1 | contract | org lifetime + grace; exported under `sale_returns_recorded`, `sale_complaints_recorded` |
| Alerts (generated title may contain a party or task name; who it is assigned to) | alerts.title, alerts.assignee_id | T1 | contract | org lifetime + grace; exported under `alerts_assigned` |
| Push devices (FCM registration token, platform) | push_devices.token, platform | T1 | contract | until sign-out, FCM says unregistered, or 270 days unused; account deletion cascades; exported under `push_devices` (no token) |
| Notification choices (alerts / morning summary / tasks moved to me) | users.notify_prefs | T1 | contract | account lifetime; exported under `notify_prefs` |
| Absences (who is away, dates, coarse reason; no medical details) and who covered | absences.user_id, from_date, to_date, reason, notes, cover_user_id; activities.covered_user_id | T1 | contract (work organisation) | org lifetime + grace; exported under `absences`, `absences_covered` |
| Cover plans (backups, duties, handover notes) | cover_plans.user_id, backups, duties, handover_notes | T1 | contract | org lifetime + grace; exported under `cover_plans` |
| Training records (who was trained on what, trainer name) | training_records.person_id, trainer | T1 | contract | org lifetime + grace; exported under `training_records` |
| Incidents (free-text description/actions may name people; no medical details, UI says so) | incidents.description, actions, created_by | T1 | contract + legitimate interest (safety log) | org lifetime + grace; exported under `incidents_reported` |
| Inspection findings (free-text description may name people) | inspection_findings.description, created_by | T1 | contract + legal obligation (certification audit) | org lifetime + grace; exported under `inspection_findings_recorded` |
| Risk owner | risks.owner_id | T1 | contract | org lifetime + grace; exported under `risks_owned` |
| Documents vault and attachments (titles/notes/captions free text; files are media of the uploader) | documents.title, notes; attachments.caption; knowledge.body | T1 | contract | org lifetime + grace; a file stays while a live document/attachment uses it; purged with the uploader's account (document keeps its row, file 410); exported under `documents_filed`, `media` |
| Approval requests and decisions (who asked, who decided, comment) | approvals.requested_by, decided_by, comment | T1 | contract + legal obligation (processing log) | org lifetime + grace; exported under `approvals` |
| Username (`<orgcode>.<login>`) | users.username | T1 | contract | account + grace |
| Org membership (org, role, title, reports_to, scope) | users.org_id, memberships | T1 | contract with the org | org lifetime + grace |
| Admin TOTP secret | users.totp_secret_enc | T2 | contract | account |
| Adult confirmation (who confirmed) | users.age_confirmed_by | pseudo | contract / legal obligation (DPDP: no children's data) | account |
| Farm business name (may be a person's name) | orgs.name | T1 | contract | org lifetime + grace |
| Farm place (village/city typed by the owner, optional; weather only, no GPS/address) | farms.place_text | T1 | consent by entry (field is optional, deletable) | org lifetime + grace; cleared when emptied. Sent once to OpenWeatherMap geocoding (no ids); we keep only a sha256 of the query (`weather_geocodes`) and a shared rounded point |
| Sensor devices, readings, rollups (radio id/devEUI, model, placement on a field/feature/asset or, since M12-B5, an animal/animal group (collars: activity and rumination, no GPS); battery, signal; values) | devices, meters, readings, reading_daily, ingest_keys, interlocks, device_commands (who requested/confirmed = user id, like created_by) | not personal data (no GPS/location, no person; who added a device is in record_history) | contract | devices: until deleted; raw sensor readings 90 d, daily rollups org lifetime + grace |
| "Ask your farm" questions and answers (free text; may name people if the asker types them) | not stored (request only; `ask_usage` keeps daily counts and token totals per org, no text, no user) | T1 in transit | contract (org admin opted in after the notice) | none: sent to Anthropic for the answer, then dropped; the screen keeps the chat until it is closed |
| Vendor-cloud connections (API address, encrypted token, JSON paths) | vendor_connections | not personal data | contract | until deleted (token wiped on delete) |
| Change history (who changed what) | record_history.diff, by_user | T1 / pseudo | contract + legal obligation (DPDP ≥ 1 y) | 3 y |

## By stakeholder (who you hold data about)
| Stakeholder | Typical data | Notes |
|---|---|---|
| End users | account, profile, content, usage | core of this catalog |
| Admins/staff | account, role, admin audit trail | MFA mandatory; log every admin read of T2/T3 data |
| Business customers (B2B) | company, VAT ID, billing contact, invoices | invoices must be kept 6–10 y (tax law) → retention overrides erasure; restrict, don't delete |
| Vendors/sellers (marketplaces) | legal name, address, trade register, payout account | DSA trader traceability; payout data via payment provider |
| Third parties mentioned in content | names/photos in uploads | user is responsible; provide report/removal flow |
| Minors | age band, guardian contact | high-privacy defaults, no profiling, parental consent per country |
| Website visitors (not users) | server logs | keep 7–14 d, no analytics without consent |

## By app type — extra fields and how to treat them
| App type | Extra data you'll be tempted to collect | Keep / tier / basis | Watch out |
|---|---|---|---|
| E-commerce | addresses, orders, payment refs, wishlists | T1, contract; tax records 10 y | card data → provider only; price/VAT display, withdrawal right, review authenticity |
| Marketplace | seller KYC, payouts, ratings, messages | KYC via provider (store reference only), T2 for IBAN | DSA trader checks, notice-and-action, ranking transparency |
| Social / community | profile, posts, follows, DMs, location tags | T1; DMs T1+E2E if promised | moderation duties (DSA), minors, deletion of content on erasure |
| SaaS / B2B tool | org, members, billing, workspace content | T1, contract; you're often the *processor* → sign DPA with customers | sub-processor list, data residency options |
| Health / fitness | conditions, metrics, medications, cycle data | **T3**, explicit consent, DPIA | no ad SDKs, export/erasure must cover backups' expiry, HIPAA if US covered entity |
| Fintech / wallets | KYC, transactions, credit data | T2/T3; legal obligation (AML) retention 5–10 y | erasure limited by AML; DORA/PSD2 if regulated |
| Education | student records, grades, minors | T1/T3 for minors; contract with school (often processor) | AI scoring = AI Act high-risk |
| Booking / travel | dates, guests, passport (only if legally required) | passport T2 short retention | don't store passport scans unless required |
| Dating | orientation, photos, location | **T3** (sexual orientation) + precise location T2 | DPIA, safety features, age ≥18 checks |
| Delivery / mobility | live location, routes, driver docs | location T2, minimise frequency/precision, short retention | worker data = employment law |
| Real estate / services | ID docs, income proof | via provider/encrypted short retention | – |
| HR / hiring | CVs, interviews, assessments | T1/T3, legitimate interest/contract, delete after 6 months unless consent | AI screening = AI Act high-risk |
| IoT / smart devices | sensor data, device IDs | T1/T2, Data Act user access rights | CRA security, firmware updates |
| AI features | prompts, outputs, feedback | T1, purpose-limited; opt-in before using for training | AI Act transparency; don't send T3 data to third-party models without basis + DPA |

## Adding a field — checklist
1. Purpose + lawful basis + retention written here.
2. Tier chosen; T2/T3 use `secure.Keyring`.
3. Column comment `pii=… basis=… retention=…` in the migration.
4. Included in `/v1/me/export`; deleted by cascade or explicit purge.
5. Retention job updated if shorter than account lifetime.
6. Privacy policy + store labels updated.
