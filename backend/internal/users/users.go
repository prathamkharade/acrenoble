// Package users: profile + every data-subject right the GDPR requires
// (access/portability Art.15/20, rectification Art.16, erasure Art.17,
// consent withdrawal Art.7(3)) and session management.
package users

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/audit"
	"app/internal/platform/httpx"
	"app/internal/platform/jobs"
	"app/internal/platform/kit"
)

// Purposes a user may toggle. Add yours (e.g. "personalisation") and show them in the app's privacy screen.
var togglePurposes = map[string]bool{"marketing": true, "analytics": true, "crash_reports": true}

type Module struct{ d *kit.Deps }

func Register(r fiber.Router, d *kit.Deps) {
	m := &Module{d}
	g := r // mounted at /v1/me by server.go
	g.Get("/", m.me)
	g.Patch("/", m.update)
	g.Get("/consents", m.consents)
	g.Put("/consents", m.setConsent)
	g.Get("/export", limiter.New(limiter.Config{
		Max: 3, Expiration: time.Hour,
		KeyGenerator: func(c fiber.Ctx) string { return "export:" + httpx.UserID(c).String() },
		LimitReached: func(fiber.Ctx) error { return httpx.ErrRateLimited },
	}), m.export)
	g.Delete("/", m.requestDeletion)
	g.Get("/sessions", m.sessions)
	g.Delete("/sessions", m.logoutAll)
	g.Delete("/sessions/:id", m.revokeSession)
	g.Post("/push-devices", m.addPushDevice)
	g.Delete("/push-devices", m.removePushDevice)
	g.Get("/notifications", m.notifications)
	g.Put("/notifications", m.setNotifications)
}

type profile struct {
	ID            uuid.UUID       `json:"id"`
	Email         *string         `json:"email"`
	EmailVerified bool            `json:"email_verified"`
	Phone         *string         `json:"phone"` // masked
	Name          string          `json:"name"`
	Locale        string          `json:"locale"`
	Role          string          `json:"role"`
	Username      *string         `json:"username"`
	PlatformRole  string          `json:"platform_role"`
	MustChangePw  bool            `json:"must_change_password"`
	OrgID         *uuid.UUID      `json:"org_id"`
	CreatedAt     time.Time       `json:"created_at"`
	Consents      map[string]bool `json:"consents"`
}

func (m *Module) me(c fiber.Ctx) error {
	p, err := m.load(c, httpx.UserID(c))
	if err != nil {
		return err
	}
	return c.JSON(p)
}

func (m *Module) load(ctx context.Context, uid uuid.UUID) (profile, error) {
	var p profile
	var verifiedAt *time.Time
	var phoneEnc []byte
	err := m.d.DB.QueryRow(ctx, `SELECT id, email, email_verified_at, phone_enc, name, locale, role, username,
		platform_role, must_change_password, org_id, created_at
		FROM users WHERE id=$1 AND status='active'`, uid).
		Scan(&p.ID, &p.Email, &verifiedAt, &phoneEnc, &p.Name, &p.Locale, &p.Role, &p.Username, &p.PlatformRole,
			&p.MustChangePw, &p.OrgID, &p.CreatedAt)
	if err == pgx.ErrNoRows {
		return p, httpx.ErrUnauthorized
	}
	if err != nil {
		return p, err
	}
	p.EmailVerified = verifiedAt != nil
	if phoneEnc != nil {
		if pt, err := m.d.Keys.Decrypt(phoneEnc); err == nil {
			masked := kit.MaskPhone(string(pt))
			p.Phone = &masked
		}
	}
	p.Consents, err = m.currentConsents(ctx, uid)
	return p, err
}

func (m *Module) update(c fiber.Ctx) error {
	var req struct {
		Name   *string `json:"name" validate:"omitempty,max=100"`
		Locale *string `json:"locale" validate:"omitempty,min=2,max=10"`
	}
	if err := httpx.Bind(c, &req); err != nil {
		return err
	}
	uid := httpx.UserID(c)
	if _, err := m.d.DB.Exec(c, `UPDATE users SET name=coalesce($2,name), locale=coalesce($3,locale) WHERE id=$1`,
		uid, req.Name, req.Locale); err != nil {
		return err
	}
	return m.me(c)
}

// ---- consent ----------------------------------------------------------------

func (m *Module) currentConsents(ctx context.Context, uid uuid.UUID) (map[string]bool, error) {
	rows, err := m.d.DB.Query(ctx, `SELECT DISTINCT ON (purpose) purpose, granted FROM consents
		WHERE user_id=$1 ORDER BY purpose, created_at DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for k := range togglePurposes {
		out[k] = false // default OFF: consent must be opt-in (GDPR Art.4(11), Planet49)
	}
	for rows.Next() {
		var p string
		var g bool
		if err := rows.Scan(&p, &g); err != nil {
			return nil, err
		}
		out[p] = g
	}
	return out, rows.Err()
}

func (m *Module) consents(c fiber.Ctx) error {
	cs, err := m.currentConsents(c, httpx.UserID(c))
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"consents": cs, "policy_version": m.d.Cfg.PrivacyVersion})
}

func (m *Module) setConsent(c fiber.Ctx) error {
	var req struct {
		Purpose string `json:"purpose" validate:"required,max=50"`
		Granted bool   `json:"granted"`
	}
	if err := httpx.Bind(c, &req); err != nil {
		return err
	}
	if !togglePurposes[req.Purpose] {
		return httpx.Err(422, "unknown_purpose", "Unknown consent purpose")
	}
	uid := httpx.UserID(c)
	if _, err := m.d.DB.Exec(c, `INSERT INTO consents(user_id, purpose, granted, policy_version, source)
		VALUES ($1,$2,$3,$4,'settings')`, uid, req.Purpose, req.Granted, m.d.Cfg.PrivacyVersion); err != nil {
		return err
	}
	audit.Log(c, m.d.DB, m.d.Log, uid, audit.ConsentChanged, m.d.IPHash(c), map[string]any{"purpose": req.Purpose, "granted": req.Granted})
	return m.consents(c)
}

// ---- export (Art. 15 + 20: machine-readable copy) ----------------------------

// export builds a JSON document of everything stored about the user. When you
// add a table with user data, add it here AND in docs/compliance/DATA_CATALOG.md.
func (m *Module) export(c fiber.Ctx) error {
	uid := httpx.UserID(c)
	out := map[string]any{"generated_at": time.Now().UTC(), "format_version": 1}

	var phone *string
	var phoneEnc []byte
	user := map[string]any{}
	var email *string
	var name, locale, role string
	var created time.Time
	var verified, terms *time.Time
	var termsV, username *string
	var platformRole string
	var orgID, ageConfirmedBy *uuid.UUID
	if err := m.d.DB.QueryRow(c, `SELECT email, phone_enc, name, locale, role, created_at, email_verified_at, terms_version, terms_accepted_at,
		username, platform_role, org_id, age_confirmed_by
		FROM users WHERE id=$1`, uid).Scan(&email, &phoneEnc, &name, &locale, &role, &created, &verified, &termsV, &terms,
		&username, &platformRole, &orgID, &ageConfirmedBy); err != nil {
		return err
	}
	if phoneEnc != nil {
		if pt, err := m.d.Keys.Decrypt(phoneEnc); err == nil {
			s := string(pt)
			phone = &s
		}
	}
	user["id"], user["email"], user["phone"], user["name"], user["locale"], user["role"] = uid, email, phone, name, locale, role
	user["created_at"], user["email_verified_at"], user["terms_version"], user["terms_accepted_at"] = created, verified, termsV, terms
	user["username"], user["platform_role"], user["org_id"], user["age_confirmed_by"] = username, platformRole, orgID, ageConfirmedBy
	out["user"] = user

	sections := map[string]string{
		"consents":        `SELECT purpose, granted, policy_version, source, created_at FROM consents WHERE user_id=$1 ORDER BY created_at`,
		"sessions":        `SELECT created_at, last_used_at, expires_at, revoked_at, user_agent FROM sessions WHERE user_id=$1 ORDER BY created_at`,
		"security_events": `SELECT action, meta, created_at FROM audit_log WHERE user_id=$1 ORDER BY created_at`,
		"media":           `SELECT id::text AS id, kind, original_name, content_type, size_bytes, created_at FROM media WHERE owner_id=$1 ORDER BY created_at`,
		"membership": `SELECT o.code AS org_code, o.name AS org_name, r.name AS role, m.title, m.reports_to::text AS reports_to, m.scope, m.active, m.created_at
			FROM memberships m JOIN orgs o ON o.id=m.org_id JOIN roles r ON r.id=m.role_id WHERE m.user_id=$1`,
		"record_history": `SELECT entity, entity_id::text AS entity_id, op, diff, at, source FROM record_history WHERE by_user=$1 ORDER BY at`,
		"farm_places":    `SELECT f.name AS farm, f.place_text, f.created_at FROM farms f WHERE f.created_by=$1 AND f.place_text<>'' ORDER BY f.created_at`,
		"approvals": `SELECT a.kind, a.entity_type, a.entity_id::text AS entity_id, a.summary, a.status, a.comment, a.created_at, a.decided_at,
			(a.requested_by=$1) AS requested_by_me, (a.decided_by=$1) AS decided_by_me FROM approvals a WHERE a.requested_by=$1 OR a.decided_by=$1 ORDER BY a.created_at`,
		// People & money (M5): the worker record linked to this login, its money ledger and attendance.
		"worker_record": `SELECT p.id::text AS id, p.name, p.type, (SELECT name FROM farms WHERE id=p.farm_id) AS farm, p.emergency_contact_name, p.wage_type, p.wage_rate, p.joined_on, p.left_on,
			p.accommodation, p.active, p.notes, p.created_at FROM people p WHERE p.user_id=$1 AND p.deleted_at IS NULL`,
		"worker_ledger": `SELECT w.date, w.kind, w.amount, w.effect, w.method, w.ref, w.status, w.notes, w.settled_by IS NOT NULL AS settled,
			w.created_at FROM worker_ledger w JOIN people p ON p.id=w.person_id WHERE p.user_id=$1 ORDER BY w.date, w.created_at`,
		"attendance": `SELECT a.date, a.status, a.hours, a.overtime_h, a.shift FROM attendance a JOIN people p ON p.id=a.person_id
			WHERE p.user_id=$1 AND a.deleted_at IS NULL ORDER BY a.date`,
		// Activity labour lines (M10c-B4): the work this worker did and what it cost or paid.
		"activity_labour": `SELECT a.title, a.done_at, l.hours, l.units, l.amount, l.cost, l.ledger_id IS NOT NULL AS wage_posted, l.created_at
			FROM activity_labour l JOIN people p ON p.id=l.person_id JOIN activities a ON a.id=l.activity_id
			WHERE p.user_id=$1 AND l.deleted_at IS NULL ORDER BY l.created_at`,
		"expenses_paid_by_me": `SELECT e.date, e.amount, e.method, e.status, e.notes FROM expenses e WHERE e.paid_by=$1 AND e.deleted_at IS NULL ORDER BY e.date`,
		"activities_assigned": `SELECT a.id::text AS id, a.title, a.status, a.due_at, a.done_at, a.created_at FROM activities a WHERE a.assignee_id=$1 AND a.deleted_at IS NULL ORDER BY a.created_at`,
		// Knowledge & risk (M9)
		"absences": `SELECT a.from_date, a.to_date, (SELECT code FROM lookup_values WHERE id=a.reason) AS reason, a.notes,
			(SELECT name FROM users WHERE id=a.cover_user_id) AS cover, a.reassigned, a.created_at FROM absences a
			WHERE a.user_id=$1 AND a.deleted_at IS NULL ORDER BY a.from_date`,
		"absences_covered": `SELECT a.from_date, a.to_date, a.reassigned FROM absences a WHERE a.cover_user_id=$1 AND a.deleted_at IS NULL ORDER BY a.from_date`,
		"cover_plans": `SELECT (p.user_id=$1) AS my_plan, ($1 = ANY(p.backups)) AS i_am_backup, p.duties, p.handover_notes, p.created_at
			FROM cover_plans p WHERE (p.user_id=$1 OR $1 = ANY(p.backups)) AND p.deleted_at IS NULL`,
		"training_records": `SELECT k.title, tr.date, tr.trainer, tr.notes FROM training_records tr JOIN people p ON p.id=tr.person_id
			JOIN knowledge k ON k.id=tr.knowledge_id WHERE p.user_id=$1 AND tr.deleted_at IS NULL ORDER BY tr.date`,
		"risks_owned": `SELECT r.description, r.mitigation, r.review_on, r.created_at FROM risks r WHERE r.owner_id=$1 AND r.deleted_at IS NULL`,
		"incidents_reported": `SELECT i.date, i.kind, i.severity, i.description, i.actions, i.created_at FROM incidents i
			WHERE i.created_by=$1 AND i.deleted_at IS NULL ORDER BY i.date`,
		"inspection_findings_recorded": `SELECT f.clause, f.severity, f.description, f.due_date, f.closed, f.created_at FROM inspection_findings f
			WHERE f.created_by=$1 AND f.deleted_at IS NULL ORDER BY f.created_at`,
		"documents_filed": `SELECT d.title, d.notes, d.created_at FROM documents d WHERE d.created_by=$1 AND d.deleted_at IS NULL ORDER BY d.created_at`,
		// Sales (M10c-B5): returns and complaints this member recorded (free text may name people).
		"sale_returns_recorded": `SELECT r.date, r.qty, r.credit, r.restock, r.reason, r.created_at FROM sale_returns r WHERE r.created_by=$1 ORDER BY r.created_at`,
		"sale_complaints_recorded": `SELECT c.date, c.kind, c.details, c.status, c.resolution, c.created_at FROM sale_complaints c
			WHERE c.created_by=$1 AND c.deleted_at IS NULL ORDER BY c.created_at`,
		"sales_transport_recorded": `SELECT s.date, s.vehicle_no, s.freight, s.created_at FROM sales s WHERE s.created_by=$1 AND s.vehicle_no<>'' AND s.deleted_at IS NULL ORDER BY s.date`,
		// Livestock (M12): animal events this member recorded (free-text notes may name people).
		"animal_events_recorded": `SELECT e.date, e.kind, e.result, e.notes, e.created_at FROM animal_events e
			WHERE e.created_by=$1 AND e.deleted_at IS NULL ORDER BY e.date`,
		// Staff: which legal-page details (platform_settings) this user last changed.
		"platform_settings_updated": `SELECT key, updated_at FROM platform_settings WHERE updated_by=$1 ORDER BY key`,
		// M12-B3: production records this member made (notes may name people).
		"production_records_recorded": `SELECT p.date, p.session, p.product, p.qty, p.unit, p.notes, p.created_at FROM production_records p
			WHERE p.created_by=$1 AND p.deleted_at IS NULL ORDER BY p.date`,
		// M12-B4: grazing moves this member recorded (notes may name people).
		"grazing_moves_recorded": `SELECT g.in_on, g.out_on, g.head_count, g.notes, g.created_at FROM grazing_moves g
			WHERE g.created_by=$1 AND g.deleted_at IS NULL ORDER BY g.in_on`,
		// M12-B2: reasons this member gave for selling / culling an animal inside its meat withdrawal.
		"animal_withdrawal_overrides": `SELECT a.tag, a.status, a.exit_on, a.withdrawal_override, a.updated_at FROM animals a
			WHERE a.updated_by=$1 AND a.withdrawal_override<>'' AND a.deleted_at IS NULL ORDER BY a.exit_on`,
		// M13-B1: this person's lines in the books (worker sub-ledger) and the manual journals this member wrote.
		"journal_lines_worker": `SELECT e.date, e.no, e.narration, l.debit, l.credit FROM journal_lines l JOIN journal_entries e ON e.id=l.entry_id
			JOIN people p ON p.id=l.person_id WHERE p.user_id=$1 AND e.status='posted' ORDER BY e.date, e.no`,
		"journals_written": `SELECT e.date, e.no, e.narration, e.status, e.created_at FROM journal_entries e
			WHERE e.created_by=$1 AND e.source_entity='journal' ORDER BY e.date, e.no`,
		// M13-B2: loans and finance records (policy / application numbers) this member recorded.
		"loans_recorded": `SELECT l.start_on, l.kind, l.principal, l.rate_pct, l.method, l.tenure_months, l.status, l.purpose, l.notes, l.created_at
			FROM loans l WHERE l.created_by=$1 AND l.deleted_at IS NULL ORDER BY l.start_on`,
		"finance_records_recorded": `SELECT f.kind, f.title, f.ref_no, f.amount, f.premium, f.start_on, f.end_on, f.due_on, f.status, f.notes, f.created_at
			FROM finance_records f WHERE f.created_by=$1 AND f.deleted_at IS NULL ORDER BY f.created_at`,
		// M13-B3: purchase requests raised, goods received, RFQ notes and vendor review notes written by this member.
		"purchase_requests_raised": `SELECT r.no, r.need_by, r.status, r.notes, r.created_at FROM purchase_requests r
			WHERE r.requested_by=$1 AND r.deleted_at IS NULL ORDER BY r.created_at`,
		"goods_received": `SELECT g.no, g.date, g.notes, g.created_at FROM purchase_receipts g WHERE g.received_by=$1 ORDER BY g.date, g.no`,
		"rfqs_written":   `SELECT q.no, q.title, q.notes, q.created_at FROM rfqs q WHERE q.created_by=$1 AND q.deleted_at IS NULL ORDER BY q.created_at`,
		"vendor_review_notes": `SELECT v.date, v.on_time, v.quality, v.price, v.note, v.updated_at FROM vendor_reviews v
			WHERE v.updated_by=$1 AND v.note <> '' AND v.deleted_at IS NULL ORDER BY v.date`,
		"trips_driven": `SELECT t.code, t.planned_at, t.departed_at, t.arrived_at, t.vehicle_no, t.from_text, t.to_text, t.status
			FROM trips t JOIN people p ON p.id=t.driver_id WHERE p.user_id=$1 AND t.deleted_at IS NULL ORDER BY t.planned_at`,
		"trip_notes": `SELECT t.code, t.notes, t.received_by, t.updated_at FROM trips t WHERE (t.created_by=$1 OR t.updated_by=$1)
			AND (t.notes <> '' OR t.received_by <> '') AND t.deleted_at IS NULL ORDER BY t.planned_at`,
		// M13-B5: nursery batch / log notes and weather damage notes written by this member.
		"nursery_notes": `SELECT n.code, n.notes, n.updated_at FROM nursery_batches n WHERE (n.created_by=$1 OR n.updated_by=$1) AND n.notes <> ''
			AND n.deleted_at IS NULL UNION ALL SELECT n.code, l.notes, l.created_at FROM nursery_logs l JOIN nursery_batches n ON n.id=l.batch_id
			WHERE l.created_by=$1 AND l.notes <> '' AND l.deleted_at IS NULL ORDER BY 3`,
		// M13-B6: electricity bills (consumer no. and notes) recorded by this member.
		"utility_bill_notes": `SELECT b.period_from, b.consumer_no, b.notes, b.updated_at FROM utility_bills b WHERE (b.created_by=$1 OR b.updated_by=$1)
			AND (b.consumer_no <> '' OR b.notes <> '') AND b.deleted_at IS NULL ORDER BY b.period_from`,
		// M13-B7: visits this member logged at the gate (visitor details are kept 1 year, then purged).
		"visit_records": `SELECT v.in_at, v.out_at, v.name, v.organisation, v.vehicle_no, v.material_in, v.material_out, v.notes
			FROM visits v WHERE (v.created_by=$1 OR v.updated_by=$1) AND v.deleted_at IS NULL ORDER BY v.in_at`,
		"impact_notes": `SELECT x.target_type, x.notes, x.updated_at FROM incident_impacts x WHERE (x.created_by=$1 OR x.updated_by=$1) AND x.notes <> ''
			AND x.deleted_at IS NULL ORDER BY x.updated_at`,
		"push_devices":    `SELECT platform, created_at, last_seen_at FROM push_devices WHERE user_id=$1 ORDER BY created_at`,
		"notify_prefs":    `SELECT notify_prefs FROM users WHERE id=$1`,
		"alerts_assigned": `SELECT al.rule, al.title, al.status, al.opened_at, al.resolved_at FROM alerts al WHERE al.assignee_id=$1 ORDER BY al.opened_at`,
	}
	for key, q := range sections {
		rows, err := m.d.DB.Query(c, q, uid)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, pgx.RowToMap)
		if err != nil {
			return err
		}
		out[key] = list
	}
	audit.Log(c, m.d.DB, m.d.Log, uid, audit.DataExported, m.d.IPHash(c), nil)
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentDisposition, fmt.Sprintf(`attachment; filename="my-data-%s.json"`, time.Now().Format("2006-01-02")))
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(b)
}

// ---- erasure (Art. 17) ------------------------------------------------------

func (m *Module) requestDeletion(c fiber.Ctx) error {
	var req struct {
		Confirm string `json:"confirm" validate:"required,eq=DELETE"`
	}
	if err := httpx.Bind(c, &req); err != nil {
		return err
	}
	uid := httpx.UserID(c)
	purgeAt := time.Now().Add(m.d.Cfg.DeletionGrace)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	var email *string
	if err := tx.QueryRow(c, `UPDATE users SET status='deleted', deleted_at=now() WHERE id=$1 RETURNING email`, uid).Scan(&email); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, uid); err != nil {
		return err
	}
	if err := jobs.Enqueue(c, tx, kit.JobUserPurge, map[string]string{"user_id": uid.String()}, jobs.At(purgeAt)); err != nil {
		return err
	}
	if email != nil {
		if err := kit.EnqueueEmail(c, tx, *email, "account_deleted", map[string]any{"PurgeDate": purgeAt.Format("2 January 2006")}); err != nil {
			return err
		}
	}
	audit.Log(c, tx, m.d.Log, uid, audit.DeletionRequested, m.d.IPHash(c), nil)
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(202).JSON(fiber.Map{"status": "scheduled", "purge_at": purgeAt})
}

// PurgeJob permanently erases a user after the grace period. Objects in
// storage are removed first; DB rows go via ON DELETE CASCADE.
func PurgeJob(d *kit.Deps) jobs.Handler {
	return func(ctx context.Context, payload json.RawMessage) error {
		var p struct {
			UserID uuid.UUID `json:"user_id"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return jobs.Permanent{Err: err}
		}
		return Purge(ctx, d, p.UserID, false)
	}
}

// Purge erases one user. force=true skips the "still pending deletion" check.
func Purge(ctx context.Context, d *kit.Deps, uid uuid.UUID, force bool) error {
	var deletedAt *time.Time
	if err := d.DB.QueryRow(ctx, `SELECT deleted_at FROM users WHERE id=$1`, uid).Scan(&deletedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil // already gone
		}
		return err
	}
	if !force && (deletedAt == nil || time.Since(*deletedAt) < d.Cfg.DeletionGrace-time.Minute) {
		return nil // user cancelled by signing in
	}
	if d.Store != nil {
		rows, err := d.DB.Query(ctx, `SELECT storage_key, variants FROM media WHERE owner_id=$1`, uid)
		if err != nil {
			return err
		}
		type v struct {
			Key string `json:"key"`
		}
		var keys []string
		for rows.Next() {
			var k string
			var variants map[string]v
			if err := rows.Scan(&k, &variants); err != nil {
				rows.Close()
				return err
			}
			keys = append(keys, k)
			for _, vv := range variants {
				keys = append(keys, vv.Key)
			}
		}
		rows.Close()
		if err := d.Store.Delete(ctx, keys...); err != nil {
			return err
		}
	}
	if _, err := d.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, uid); err != nil {
		return err
	}
	audit.Log(ctx, d.DB, d.Log, uid, audit.UserPurged, nil, nil)
	return nil
}

// Retention enforces storage limitation (GDPR Art.5(1)(e)). Runs hourly.
func Retention(d *kit.Deps) func(context.Context) error {
	return func(ctx context.Context) error {
		stmts := []string{
			`DELETE FROM otp_codes WHERE created_at < now() - interval '1 day'`,
			`DELETE FROM sessions WHERE (revoked_at IS NOT NULL OR expires_at < now()) AND last_used_at < now() - interval '30 days'`,
			`DELETE FROM idempotency_keys WHERE created_at < now() - interval '24 hours'`,
		}
		for _, s := range stmts {
			if _, err := d.DB.Exec(ctx, s); err != nil {
				return err
			}
		}
		if _, err := d.DB.Exec(ctx, `DELETE FROM audit_log WHERE created_at < now() - $1::interval`,
			fmt.Sprintf("%d seconds", int(d.Cfg.AuditRetention.Seconds()))); err != nil {
			return err
		}
		// Safety net in case a purge job was lost.
		rows, err := d.DB.Query(ctx, `SELECT id FROM users WHERE deleted_at < now() - $1::interval LIMIT 100`,
			fmt.Sprintf("%d seconds", int(d.Cfg.DeletionGrace.Seconds())))
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := Purge(ctx, d, id, true); err != nil {
				return err
			}
		}
		return nil
	}
}

// ---- sessions ---------------------------------------------------------------

func (m *Module) sessions(c fiber.Ctx) error {
	rows, err := m.d.DB.Query(c, `SELECT id, user_agent, created_at, last_used_at FROM sessions
		WHERE user_id=$1 AND revoked_at IS NULL AND expires_at > now() ORDER BY last_used_at DESC`, httpx.UserID(c))
	if err != nil {
		return err
	}
	type s struct {
		ID        uuid.UUID `json:"id"`
		UserAgent string    `json:"user_agent"`
		CreatedAt time.Time `json:"created_at"`
		LastUsed  time.Time `json:"last_used_at"`
		Current   bool      `json:"current"`
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (s, error) {
		var x s
		err := r.Scan(&x.ID, &x.UserAgent, &x.CreatedAt, &x.LastUsed)
		return x, err
	})
	if err != nil {
		return err
	}
	// The access token carries the session it was minted with; rotations create new
	// session rows, so "current" is best-effort (most recent row).
	if len(list) > 0 {
		list[0].Current = true
	}
	return c.JSON(fiber.Map{"items": list})
}

func (m *Module) logoutAll(c fiber.Ctx) error {
	uid := httpx.UserID(c)
	if _, err := m.d.DB.Exec(c, `UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, uid); err != nil {
		return err
	}
	audit.Log(c, m.d.DB, m.d.Log, uid, audit.LoggedOutEverywhere, m.d.IPHash(c), nil)
	return c.SendStatus(204)
}

func (m *Module) revokeSession(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	tag, err := m.d.DB.Exec(c, `UPDATE sessions SET revoked_at=coalesce(revoked_at, now()) WHERE id=$1 AND user_id=$2`, id, httpx.UserID(c))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound // someone else's session (or none): 404, as for any other org's id
	}
	return c.SendStatus(204)
}
