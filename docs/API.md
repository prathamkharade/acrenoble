# API reference (v1)

Base: `/v1`. JSON only. Auth: `Authorization: Bearer <access_token>`.
Mobile clients send `X-Client: mobile` to receive `refresh_token` in bodies; web gets it as an HttpOnly cookie.

## Conventions
- **Errors**: non-2xx → `{"error":{"code":"snake_case","message":"Human text","fields":{"email":"email"}}}`.
  Codes are stable API; messages are not. 422 = validation, 409 = conflict (body also has `current`).
- **Idempotency**: send `Idempotency-Key: <uuid>` on POST/PATCH/PUT/DELETE to make retries safe (24h window).
  Replays return the original response with header `Idempotent-Replay: true`.
- **Lists**: `?q=&filter[field]=v&filter[field][op]=v&sort=-field&limit=20&cursor=…`
  ops: `eq ne in gt gte lt lte` (`in` = comma list). `sort=relevance` when `q` is set.
  Response: `{"items":[…],"next_cursor":"…","has_more":true}`. Only whitelisted fields per endpoint.
- **Rate limits**: 300/min/IP global; 10/min/IP on auth endpoints; export 3/hour/user. 429 → `rate_limited`.
- **Timestamps**: RFC 3339 UTC. **IDs**: UUIDv7.

## Endpoints
| Method | Path | Auth | Notes |
|---|---|---|---|
| GET | /healthz, /readyz | – | liveness / DB readiness |
| GET | /v1/app/config | – | min_version, latest_version, maintenance, sms_login, policy versions, features |
| POST | /v1/auth/register | – | {email,password≥10,name?,locale?,accept_terms:true,marketing_consent?} → 202, emails code |
| POST | /v1/auth/verify-email | – | {email,code} → tokens |
| POST | /v1/auth/login | – | {username\|email,password,totp_code?} → tokens · 401 invalid_credentials · 401 totp_required (platform admins) · 403 totp_not_enrolled · 403 email_not_verified · 429 account_locked |
| POST | /v1/auth/password/change | ✓ | {current_password,new_password≥10} → 204; clears must_change_password, signs out other devices · 422 password_unchanged |
| POST | /v1/auth/otp/request | – | {channel:email\|sms, destination} → 202 (always; no enumeration) |
| POST | /v1/auth/otp/verify | – | {channel,destination,code} → tokens (creates account if SIGNUP_VIA_OTP) |
| POST | /v1/auth/password/forgot | – | {email} → 202 |
| POST | /v1/auth/password/reset | – | {email,code,new_password} → 204, revokes all sessions |
| POST | /v1/auth/refresh | cookie/body | rotates refresh token · 409 refresh_race (retry once) · 401 session_expired |
| POST | /v1/auth/logout | ✓ | revokes current session |
| GET/PATCH | /v1/me | ✓ | profile (phone masked) / {name?,locale?} |
| GET/PUT | /v1/me/consents | ✓ | current map / {purpose,granted} (appends to ledger) |
| GET | /v1/me/export | ✓ | JSON download of all personal data (GDPR Art. 15/20) |
| DELETE | /v1/me | ✓ | {confirm:"DELETE"} → 202 {purge_at}; sign-in during grace cancels |
| GET/DELETE | /v1/me/sessions[/:id] | ✓ | list / revoke all / revoke one |
| GET | /v1/ref/countries · /regions?country=&level=&parent= · /units?country= · /lookups · /lookups/:key | ✓ | reference data with ETag (304 on If-None-Match); `Cache-Control: private, no-cache` so clients revalidate every time and admin edits show at once |
| GET/POST | /v1/admin/orgs | super_admin, support | list (q, filters: status, country_code, plan_id, plan_expires_at · sorts: created_at, name) / enrol {code,name,country_code,region_id,district_id?,language?,plan_id? (default free),owner:{name,login},age_confirmed:true} → 201 {org, owner:{id,username,temporary_password}} · 409 org_code_taken |
| GET/PATCH | /v1/admin/orgs/:id | super_admin, support | metadata / {name?,approval_enabled?,version}; plan_id?, plan_expires_at?, clear_plan_expiry?, status? are super_admin only (403) |
| GET/POST/PATCH | /v1/admin/plans · /:id | super_admin, support (GET) · super_admin (writes) | {code,name,max_members?,max_area_m2?,max_plants?,storage_mb?,max_sensors?,features[],active?}; PATCH needs `version`, `unlimited:[field…]` clears a limit; code immutable |
| GET/POST | /v1/admin/catalog | super_admin, catalog_editor | list (q, filters: kind, status, reg_status, parent_id, origin_org_id · sorts: name, created_at) / create (approved) |
| GET/PATCH | /v1/admin/catalog/:id | super_admin, catalog_editor | PATCH {name?,brand?,manufacturer?,parent_id?,attrs?,reg_status?,version}; kind fixed; 409 invalid_state when merged |
| POST | /v1/admin/catalog/:id/approve · /reject {note?} · /merge {into} | super_admin, catalog_editor | merge: target approved + same kind (422 merge_target_not_approved / merge_kind_mismatch); references re-pointed by job `refs.repoint` |
| POST | /v1/admin/lookups {key,names} · /lookups/:key/values {code,labels,sort?,active?,attrs?} | super_admin, catalog_editor | 409 lookup_key_taken / lookup_code_taken; bumps list `version` (client ETag) |
| PATCH/POST | /v1/admin/lookup-values/:id {labels?,sort?,active?,attrs?} · /:id/merge {into} | super_admin, catalog_editor | code is immutable; merge → `merged_into`, inactive, references re-pointed by job |
| POST/PATCH | /v1/admin/countries · /:code · /v1/admin/regions · /v1/admin/units · /units/:code | super_admin, catalog_editor | country formatting (currency, symbol, locale, date/time format, week start, units, tax name); regions (state/district + forecast centroid); units: names/active editable, kind/to_base immutable |
| GET | /v1/catalog/kinds · /v1/catalog · /v1/catalog/:id | catalog.view | typeahead: approved + own org's private/pending; banned never offered; other orgs' origin hidden |
| POST | /v1/catalog {kind,name,brand?,manufacturer?,parent_id?,attrs?,submit?} · /v1/catalog/:id/submit | catalog.create | 201 usable at once by the org, `pending` for review (`submit:false` → `private`); attrs validated per kind (422 `attrs.<key>`: unknown/number/…); farmers cannot set reg_status |
| GET | /v1/admin/orgs/:id/owners | super_admin, support | owners of the org |
| POST | /v1/admin/orgs/:id/owners/:uid/reset-password | super_admin, support | → {temporary_password} |
| GET | /v1/org · /v1/org/access · /v1/org/permissions | member | org settings + `format` (country defaults ⊕ overrides: currency, currency_symbol, locale, date_format, time_format, week_start, area/weight/volume unit, tax_name) + `plan` {name,max_members,members,expires_at} · caller's effective rights · registry for the role editor |
| PATCH | /v1/org/settings | settings.edit | {language?,approval_enabled?,overrides?{currency,currency_symbol,date_format,time_format,week_start,area_unit},version}; overrides replaces the object |
| GET/POST | /v1/org/roles | roles.view / roles.create | list / {name,permissions[],see_money?,visibility?} · 422 unknown_permission · 409 role_name_taken |
| GET/PATCH/DELETE | /v1/org/roles/:id | roles.view/edit/delete | PATCH needs `version` · 403 owner_role_locked · 409 role_in_use |
| GET/POST | /v1/org/members | members.view / members.create | list (q, filters: role_id, active, reports_to · sorts: name, created_at) / {name,login,role_id,title?,reports_to?,scope?,age_confirmed:true} → 201 {member,temporary_password} · 409 username_taken · 422 plan_limit_reached |
| GET/PATCH/DELETE | /v1/org/members/:id | members.view/edit/delete | PATCH {role_id?,title?,reports_to?,scope?,clear_scope?,active?,name?,version} · 403 owner_only / cannot_change_self · 409 last_owner |
| POST | /v1/org/members/:id/reset-password | members.edit | → {temporary_password}; signs the member out |
| GET/POST | /v1/farms · /v1/blocks · /v1/fields · /v1/plots · /v1/features | structure.view / structure.create | list (q on name/code; sorts: name, created_at, sort*; filters: farm_id, block_id, field_id, status, soil_type, type per table) / create with parent id (`farm_id`, `block_id`, `field_id`; features: `farm_id` + optional block/field/plot) and optional client `id` (uuidv7, offline). Areas in m² (`total_area_m2`, `cultivated_area_m2`, `area_m2`); `shape` = [[x,y],…] canvas units (1 point = point feature); lookups by id (422 `invalid` if from another list). Unknown keys → 422 `unknown`. Fields default `status`=active. Scoped members cannot create farms (403) |
| GET/POST/GET/PATCH/DELETE | /v1/crop-batches · /batch-areas · /stage-logs · /schedules · /activities · /observations [/:id] | crops.* (batches, areas, stage logs) · activities.* (activities, schedules) · observations.* | Target place: send the most specific of `plant_id`/`plot_id`/`field_id`/`block_id`/`farm_id`; the server fills the ancestors (422 `invalid` outside the org or write scope; fixed after create → 422 `immutable`). Batches target a farm; areas need a field/plot + `batch_id`; stage logs need `batch_id` (place optional). Optional client `id` (uuidv7) + `device_time`; same id twice → 409 `already_exists`. Defaults: dates = org's local today, `assignee_id` = me, priority normal, activity status todo; status → done sets `done_at`; `crop_batch_id` derived from the field/plot's active batch. Assigning someone else needs `tasks_assign.create/edit` (403). `visibility=assigned` roles see activities/schedules assigned to or created by them, observations/stage logs they created. Lists: activities filters status (in), type, assignee_id, priority, due_at, done_at, crop_batch_id, schedule_id, place ids + `?overdue=true` · sorts due_at (undated last), priority, updated_at, created_at · q; observations filters kind, subject_id, severity, date, open, crop_batch_id, place; batches filters farm_id, field_id, crop_id, variety_id, season, year, status. Schedules: `rrule` {freq: daily / every_n_days / weekly, interval?, weekdays?[1–7]}, `next_run`, `until_date`; occurrences up to tomorrow are created as activities (unique per schedule + date) on save and by job `work.schedules` every 15 min |
| GET | /v1/today | activities.view | {date (org local), overdue[], due_today[] (open tasks due by end of today for me, my reports, or unassigned ones I created; each with `overdue`), open_observations} |
| GET | /v1/work-sync?since= | activities.view | work offline pack: changed rows + tombstones of the six work tables the member can view; first pull = open tasks + last 60 days |
| POST | /v1/schedules-run | activities.create | generate due schedule occurrences for the org now → 204 |
| GET/PATCH/DELETE | /v1/{farms,blocks,fields,plots,features}/:id | structure.view/edit/delete | PATCH needs `version` → 409 {error,current}; parent is immutable; DELETE soft-deletes the row and everything under it (tombstones for sync). Farm area over the plan → 422 `plan_limit_reached` |
| GET/PUT | /v1/farms/:id/layout | structure.view / structure.edit | map editor document {farm, blocks, fields, plots, features}; PUT {layout_version, canvas?{w,h,grid}, items[{kind,id,shape,colour?}]} → new document; stale layout_version → 409 {error,current} (server wins) |
| POST | /v1/plots/:id/grid | plants.create | {rows,per_row,row_lengths?[],stagger?,numbering?(ltr/snake),row_spacing?,plant_spacing?,variety_id?,planted_on?} → 201; codes `<block>-<field>-<plot>-Rrr-ppp`; 409 grid_exists; ≤ 200k cells; 422 plan_limit_reached (plants) |
| GET | /v1/plots/:id/plants | plants.view | packed arrays {plot_id, plants_version, layout, ids, row, pos, kind(0 tree/1 vacant/2 blocked), status(0 alive/1 sick/2 dead), health(-1/0–4), variety(idx), varieties, flagged}; ETag → 304 |
| POST | /v1/plots/:id/plants/bulk | plants.edit | {ids[], action: vacant/blocked/dead/removed/alive/sick/replant/set_variety/set_planted, blocked_reason?, variety_id?, planted_on?, device_time?} → {changed, plants_version}; removed/replant end the plant and add a new row at the same position (`prev_plant_id`) |
| GET/PATCH | /v1/plants · /v1/plants/:id | plants.view / plants.edit | registry search (q on code; filters: plot_id, field_id, farm_id, status, kind, variety_id, health, row_no, flags; removed only with filter[status]=removed) · GET → {plant, previous[]} · PATCH {status?,health?,variety_id?,rootstock_id?,planted_on?,flags?,notes?,version} (409 plant_removed for history rows) |
| GET | /v1/sync?since= | structure.view | offline pack: changed farms/blocks/fields/plots/features since RFC 3339 time incl. tombstones (`deleted_at`), scope-filtered; `next_since` overlaps 5 s. Plants: refetch plots whose `plants_version` changed |
| GET | /v1/media | ✓ | list (filters: kind, status) |
| POST | /v1/media/uploads | ✓ | {filename,content_type,size,visibility?} → {id,upload_url,method,headers} |
| POST | /v1/media/:id/complete | ✓ | after PUT to upload_url → 202 processing |
| GET/DELETE | /v1/media/:id | ✓ | metadata + short-lived `url` and `variants` (thumb/md/poster…) |

Token response: `{"access_token","expires_at","refresh_token"?, "user":{"id","email","username","name","role","platform_role","must_change_password","org_id"}}`.
`role` = `super_admin|support|catalog_editor` for platform admins, `member` for farm members.
Org routes answer 403 `no_org` / `password_change_required` / `org_suspended` / `membership_inactive` before
any permission check; a missing `<module>.view` answers 404, other missing actions 403 `permission_denied`.
