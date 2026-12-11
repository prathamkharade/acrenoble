// Package records: knowledge, compliance and risk records (M9, DATA_MODEL.md §Knowledge, compliance, risk).
// Most tables are plain org records described by an entity spec (spec.go) and served by the generic,
// org-scoped CRUD below; absences (task reassignment), documents (files) and attachments add their own logic.
package records

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/platform/secure"
)

type kind int

const (
	kText     kind = iota // trimmed string ≤ max
	kNum                  // number ≥ 0
	kInt                  // integer in [min,max]
	kDate                 // YYYY-MM-DD
	kEnum                 // one of opts
	kLookup               // lookup value of list
	kCatalog              // catalogue item visible to the org (opts = kinds, nil = any)
	kRef                  // live row of table in the org
	kUser                 // active member of the org
	kRefs                 // uuid[] of table rows in the org
	kLookups              // uuid[] of lookup values of list
	kCatalogs             // uuid[] of catalogue items
	kUsers                // uuid[] of active members (order kept)
	kTags                 // text[] (≤ 20 tags of ≤ 40 chars)
	kBool                 // true/false
	kUnit                 // units.code
	kMedia                // media uploaded by the caller
	kTime                 // RFC 3339 timestamp
	kChecks               // small object of named ticks {"key": true} (≤ 20 keys of ≤ 40 chars)
)

// field: JSON key = SQL column. Column names come only from specs, never from requests.
type field struct {
	name     string
	k        kind
	min, max int
	opts     []string
	list     string // lookup list
	table    string // kRef / kRefs table
}

type entity struct {
	path, table, module string
	fields              []field
	required            []string
	createOnly          []string // may not change after create
	todayCol            string   // date defaulted to the org's today on create
	place               bool     // optional farm_id/field_id (farm derived from field), scope-filtered
	sorts, filters      map[string]listquery.Field
	defSort             string
	search              bool   // has a `search` tsvector
	fuzzy               string // trigram column for ?q
	money               []string
	extra               string // jsonb_build_object(...) merged into every row
	assigned            bool   // visibility=assigned → own rows (created_by)
	phone               bool   // optional "phone" stored AES-GCM in phone_enc (RULES §15 T2), plain in responses
	// after runs in the write transaction after create/update (op) and may reject it (rolls back).
	after func(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, op string) error
	// beforeDelete runs in the delete transaction.
	beforeDelete func(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error
}

var noSoftDelete = map[string]bool{"roles": true}

type Module struct{ d *kit.Deps }

// Register mounts every records route.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	for _, e := range entities {
		r := group("/" + e.path)
		r.Get("/", perm.Require(e.module+".view"), m.list(e))
		r.Post("/", perm.Require(e.module+".create"), m.create(e))
		if e.table == "documents" {
			r.Get("/:id/file", perm.Require("documents.view"), m.documentFile)
		}
		r.Get("/:id", perm.Require(e.module+".view"), m.get(e))
		r.Patch("/:id", perm.Require(e.module+".edit"), m.update(e))
		r.Delete("/:id", perm.Require(e.module+".delete"), m.remove(e))
	}
	r := group("/attachments")
	// documents.<action>, or for field records (observation/task photos) that record's own module (attachGate).
	r.Get("/", attachGate("view"), m.listAttachments)
	r.Post("/", attachGate("create"), m.createAttachment)
	r.Delete("/:id", attachGate("delete"), m.deleteAttachment)
}

func validation(f map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: f}
}

func exists(ctx context.Context, q db.Querier, sql string, args ...any) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS(`+sql+`)`, args...).Scan(&ok)
	return ok, err
}

func orgToday(ctx context.Context, q db.Querier, org uuid.UUID) (string, error) {
	var d string
	err := q.QueryRow(ctx, `SELECT to_char((now() AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&d)
	return d, err
}

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

// one checks a single id reference; reason "" = ok.
func one(ctx context.Context, q db.Querier, c fiber.Ctx, f field, id uuid.UUID) (bool, error) {
	org := httpx.OrgID(c)
	switch f.k {
	case kLookup, kLookups:
		return exists(ctx, q, `SELECT 1 FROM lookup_values WHERE id=$1 AND list_key=$2 AND active AND merged_into IS NULL`, id, f.list)
	case kCatalog, kCatalogs:
		return exists(ctx, q, `SELECT 1 FROM catalog_items WHERE id=$1 AND merged_into IS NULL AND ($3::text[] IS NULL OR kind = ANY($3))
			AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending')))`, id, org, f.opts)
	case kUser, kUsers:
		return exists(ctx, q, `SELECT 1 FROM memberships WHERE user_id=$1 AND org_id=$2 AND active AND deleted_at IS NULL`, id, org)
	case kMedia:
		return exists(ctx, q, `SELECT 1 FROM media WHERE id=$1 AND owner_id=$2 AND status <> 'failed'`, id, httpx.UserID(c))
	}
	live := " AND deleted_at IS NULL"
	if noSoftDelete[f.table] {
		live = ""
	}
	return exists(ctx, q, `SELECT 1 FROM `+f.table+` WHERE id=$1 AND org_id=$2`+live, id, org)
}

// decode turns one JSON value into a bindable value; reason is "" when valid.
func decode(c fiber.Ctx, q db.Querier, f field, raw json.RawMessage) (any, string, error) {
	null := string(raw) == "null"
	switch f.k {
	case kText:
		if null {
			return "", "", nil
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, "invalid", nil
		}
		s = strings.TrimSpace(s)
		if len([]rune(s)) > f.max {
			return nil, "too_long", nil
		}
		return s, "", nil
	case kBool:
		var b bool
		if null || json.Unmarshal(raw, &b) != nil {
			return nil, "invalid", nil
		}
		return b, "", nil
	case kTags:
		var tags []string
		if !null && json.Unmarshal(raw, &tags) != nil {
			return nil, "invalid", nil
		}
		out := []string{}
		for _, t := range tags {
			t = strings.TrimSpace(t)
			if t == "" || slices.Contains(out, t) {
				continue
			}
			if len([]rune(t)) > 40 {
				return nil, "too_long", nil
			}
			out = append(out, t)
		}
		if len(out) > 20 {
			return nil, "too_long", nil
		}
		return out, "", nil
	case kRefs, kLookups, kCatalogs, kUsers:
		var ids []uuid.UUID
		if !null && json.Unmarshal(raw, &ids) != nil {
			return nil, "invalid", nil
		}
		out := []uuid.UUID{}
		for _, id := range ids {
			if slices.Contains(out, id) {
				continue
			}
			ok, err := one(c, q, c, f, id)
			if err != nil {
				return nil, "", err
			}
			if !ok {
				return nil, "invalid", nil
			}
			out = append(out, id)
		}
		if len(out) > 50 {
			return nil, "too_long", nil
		}
		return out, "", nil
	case kChecks:
		var m map[string]bool
		if !null && json.Unmarshal(raw, &m) != nil {
			return nil, "invalid", nil
		}
		if m == nil {
			m = map[string]bool{}
		}
		if len(m) > 20 {
			return nil, "too_long", nil
		}
		for k := range m {
			if k == "" || len(k) > 40 {
				return nil, "invalid", nil
			}
		}
		return m, "", nil
	}
	if null {
		return nil, "", nil
	}
	switch f.k {
	case kNum:
		var x float64
		if json.Unmarshal(raw, &x) != nil || x < 0 || math.IsInf(x, 0) || x > 1e12 {
			return nil, "invalid", nil
		}
		return x, "", nil
	case kInt:
		var n int
		if json.Unmarshal(raw, &n) != nil || n < f.min || n > f.max {
			return nil, "invalid", nil
		}
		return n, "", nil
	case kDate:
		var s string
		if json.Unmarshal(raw, &s) != nil || len(s) != 10 {
			return nil, "invalid", nil
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return nil, "invalid", nil
		}
		return s, "", nil
	case kEnum:
		var s string
		if json.Unmarshal(raw, &s) != nil || !slices.Contains(f.opts, s) {
			return nil, "invalid", nil
		}
		return s, "", nil
	case kTime:
		var t time.Time
		if json.Unmarshal(raw, &t) != nil {
			return nil, "invalid", nil
		}
		return t, "", nil
	case kUnit:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, "invalid", nil
		}
		ok, err := exists(c, q, `SELECT 1 FROM units WHERE code=$1`, s)
		if err != nil || !ok {
			return nil, "invalid", err
		}
		return s, "", nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, "invalid", nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, "invalid", nil
	}
	ok, err := one(c, q, c, f, id)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "invalid", nil
	}
	return id, "", nil
}

var (
	farmField  = field{name: "farm_id", k: kRef, table: "farms"}
	fieldField = field{name: "field_id", k: kRef, table: "fields"}
)

// values validates a request body against the spec.
var phoneRe = regexp.MustCompile(`^\+?[0-9 ()-]{6,20}$`)

func (e *entity) values(c fiber.Ctx, q db.Querier, keys *secure.Keyring, body map[string]json.RawMessage, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	if raw, ok := body["phone"]; ok && e.phone {
		var p string
		if string(raw) != "null" && json.Unmarshal(raw, &p) != nil {
			f["phone"] = "invalid"
		}
		switch p = strings.TrimSpace(p); {
		case f["phone"] != "":
		case p == "":
			v["phone_enc"] = nil
		case !phoneRe.MatchString(p):
			f["phone"] = "invalid"
		default:
			enc, err := keys.Encrypt([]byte(p))
			if err != nil {
				return nil, err
			}
			v["phone_enc"] = enc
		}
	}
	fields := e.fields
	if e.place {
		fields = append(slices.Clone(fields), farmField, fieldField)
	}
	for _, fd := range fields {
		raw, ok := body[fd.name]
		if !ok {
			continue
		}
		if !creating && slices.Contains(e.createOnly, fd.name) {
			f[fd.name] = "read_only"
			continue
		}
		x, reason, err := decode(c, q, fd, raw)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			f[fd.name] = reason
			continue
		}
		v[fd.name] = x
	}
	if creating && e.todayCol != "" && v[e.todayCol] == nil {
		d, err := orgToday(c, q, httpx.OrgID(c))
		if err != nil {
			return nil, err
		}
		v[e.todayCol] = d
	}
	for _, r := range e.required {
		x, set := v[r]
		if _, bad := f[r]; bad {
			continue
		}
		if (creating && !set) || (set && (x == nil || x == "")) {
			f[r] = "required"
		}
	}
	if e.place {
		if fid, ok := v["field_id"].(uuid.UUID); ok {
			var farm uuid.UUID
			if err := q.QueryRow(c, `SELECT farm_id FROM fields WHERE id=$1`, fid).Scan(&farm); err != nil {
				return nil, err
			}
			v["farm_id"] = farm
		} else if _, set := v["farm_id"]; set && v["farm_id"] == nil {
			v["field_id"] = nil
		}
		// a scoped member may only place records inside their scope (new rows, or a moved place)
		if a := perm.FromCtx(c); a != nil && !a.IsOwner && a.Scope != nil && len(f) == 0 {
			_, farmSet := v["farm_id"]
			if creating || farmSet {
				ok, err := inScope(c, q, a, v["farm_id"], v["field_id"])
				if err != nil {
					return nil, err
				}
				if !ok {
					f["farm_id"] = "out_of_scope"
				}
			}
		}
	}
	if raw, ok := body["device_time"]; ok {
		var t time.Time
		if json.Unmarshal(raw, &t) == nil {
			v["device_time"] = t
		}
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func (e *entity) sel() string {
	s := `to_jsonb(t) - 'org_id' - 'search'`
	if e.phone {
		s += ` - 'phone_enc' || jsonb_build_object('phone_enc', encode(t.phone_enc, 'base64'))`
	}
	if e.extra != "" {
		s += ` || ` + e.extra
	}
	return s
}

// post hides money keys from roles without see_money and swaps phone_enc for the plain phone.
func (e *entity) post(c fiber.Ctx, keys *secure.Keyring) func(json.RawMessage) (json.RawMessage, error) {
	hide := len(e.money) > 0 && !perm.FromCtx(c).SeeMoney
	if !hide && !e.phone {
		return nil
	}
	return func(j json.RawMessage) (json.RawMessage, error) {
		var row map[string]any
		if err := json.Unmarshal(j, &row); err != nil {
			return nil, err
		}
		if hide {
			for _, k := range e.money {
				delete(row, k)
			}
		}
		if e.phone {
			row["phone"] = nil
			if s, ok := row["phone_enc"].(string); ok && s != "" {
				if b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(s, "\n", "")); err == nil {
					if pt, err := keys.Decrypt(b); err == nil {
						row["phone"] = string(pt)
					}
				}
			}
			delete(row, "phone_enc")
		}
		return json.Marshal(row)
	}
}

// cond is the read filter: org, live, visibility=assigned and farm scope. args[0] is the org.
func (e *entity) cond(c fiber.Ctx) (string, []any) {
	cond, args := "t.org_id = $1 AND t.deleted_at IS NULL", []any{httpx.OrgID(c)}
	a := perm.FromCtx(c)
	if e.assigned && !a.IsOwner && a.Visibility == "assigned" {
		args = append(args, a.UserID)
		cond += " AND t.created_by = $" + itoa(len(args))
	}
	if e.place {
		if s, sargs := perm.ScopeSQL(a, perm.ScopeCols{Farm: "t.farm_id", Field: "t.field_id"}, len(args)+1); s != "" {
			cond += " AND " + s
			args = append(args, sargs...)
		}
	}
	return cond, args
}

func itoa(n int) string { return strconv.Itoa(n) }

func (m *Module) fetch(c fiber.Ctx, q db.Querier, e *entity, id uuid.UUID) (json.RawMessage, error) {
	cond, args := e.cond(c)
	args = append(args, id)
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT (`+e.sel()+`) FROM `+e.table+` t WHERE `+cond+` AND t.id = $`+itoa(len(args)), args...).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if p := e.post(c, m.d.Keys); p != nil {
		return p(j)
	}
	return j, nil
}

func send(c fiber.Ctx, status int, j json.RawMessage) error {
	c.Status(status).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

func (m *Module) list(e *entity) fiber.Handler {
	spec := listquery.Spec{Filters: e.filters, Sorts: e.sorts, DefaultSort: e.defSort, IDColumn: "t.id"}
	if e.search {
		spec.SearchColumn, spec.FuzzyColumn = "t.search", e.fuzzy
	}
	if e.place {
		spec.Filters = mergeFilters(spec.Filters, map[string]listquery.Field{"farm_id": {Column: "t.farm_id", Type: listquery.UUID},
			"field_id": {Column: "t.field_id", Type: listquery.UUID}})
	}
	return func(c fiber.Ctx) error {
		q, err := listquery.Parse(c.Query, spec)
		if err != nil {
			return httpx.Err(400, "invalid_query", err.Error())
		}
		cond, args := e.cond(c)
		sql, qargs := q.SQL("SELECT ("+e.sel()+"), "+q.SortColumn()+", t.id FROM "+e.table+" t", cond, args...)
		rows, err := m.d.DB.Query(c, sql, qargs...)
		if err != nil {
			return err
		}
		type row struct {
			J    json.RawMessage
			Sort any
			ID   uuid.UUID
		}
		items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.J, &x.Sort, &x.ID)
		})
		if err != nil {
			return err
		}
		p := listquery.MakePage(q, items, func(x row) (any, string) { return x.Sort, x.ID.String() })
		out := listquery.Page[json.RawMessage]{Items: make([]json.RawMessage, len(p.Items)), NextCursor: p.NextCursor, HasMore: p.HasMore}
		post := e.post(c, m.d.Keys)
		for i, x := range p.Items {
			if post != nil {
				if x.J, err = post(x.J); err != nil {
					return err
				}
			}
			out.Items[i] = x.J
		}
		return c.JSON(out)
	}
}

func mergeFilters(a, b map[string]listquery.Field) map[string]listquery.Field {
	out := map[string]listquery.Field{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func (m *Module) get(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		j, err := m.fetch(c, m.d.DB, e, id)
		if err != nil {
			return err
		}
		return send(c, 200, j)
	}
}

// dbErr maps constraint violations to client errors.
func dbErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case strings.Contains(err.Error(), "SQLSTATE 23505"):
		return httpx.Err(409, "already_exists", "This record already exists")
	case strings.Contains(err.Error(), "SQLSTATE 23514"):
		return httpx.Err(422, "validation_failed", "Check the highlighted fields")
	}
	return err
}

func (m *Module) create(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(c.Body(), &body); err != nil || body == nil {
			return httpx.Err(400, "bad_request", "Malformed request body")
		}
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)
		v, err := e.values(c, tx, m.d.Keys, body, true)
		if err != nil {
			return err
		}
		org, by := httpx.OrgID(c), httpx.UserID(c)
		cols, args := []string{"org_id", "created_by", "updated_by"}, []any{org, by, by}
		if raw, ok := body["id"]; ok && string(raw) != "null" {
			var id uuid.UUID
			if json.Unmarshal(raw, &id) != nil {
				return validation(map[string]string{"id": "invalid"})
			}
			cols, args = append(cols, "id"), append(args, id)
		}
		keys := sortedKeys(v)
		for _, k := range keys {
			cols, args = append(cols, k), append(args, v[k])
		}
		phs := make([]string, len(args))
		for i := range args {
			phs[i] = "$" + itoa(i+1)
		}
		var id uuid.UUID
		if err := tx.QueryRow(c, `INSERT INTO `+e.table+`(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING id`, args...).Scan(&id); err != nil {
			return dbErr(err)
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "create", By: by, Diff: v}); err != nil {
			return err
		}
		if e.after != nil {
			if err := e.after(c, tx, id, "create"); err != nil {
				return err
			}
		}
		j, err := m.fetch(c, tx, e, id)
		if err != nil {
			return err
		}
		if err := tx.Commit(c); err != nil {
			return err
		}
		return send(c, 201, j)
	}
}

func sortedKeys(v map[string]any) []string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// inScope: the field (or, without a field, the farm) is inside the member's scope. No place = org-wide = not
// inside any scope.
func inScope(c fiber.Ctx, q db.Querier, a *perm.Access, farm, field any) (bool, error) {
	var sql string
	var id any
	var cols perm.ScopeCols
	switch {
	case field != nil:
		sql, id, cols = `SELECT EXISTS(SELECT 1 FROM fields t WHERE t.id=$1 AND `, field, perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.id"}
	case farm != nil:
		sql, id, cols = `SELECT EXISTS(SELECT 1 FROM farms t WHERE t.id=$1 AND `, farm, perm.ScopeCols{Farm: "t.id"}
	default:
		return false, nil
	}
	sc, sargs := perm.ScopeSQL(a, cols, 2)
	var ok bool
	err := q.QueryRow(c, sql+sc+`)`, append([]any{id}, sargs...)...).Scan(&ok)
	return ok, err
}

// lock loads a visible live row's version for update (404 otherwise).
func (m *Module) lock(c fiber.Ctx, tx pgx.Tx, e *entity, id uuid.UUID) (int, error) {
	cond, args := e.cond(c)
	args = append(args, id)
	var ver int
	err := tx.QueryRow(c, `SELECT t.version FROM `+e.table+` t WHERE `+cond+` AND t.id = $`+itoa(len(args))+` FOR UPDATE`, args...).Scan(&ver)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, httpx.ErrNotFound
	}
	return ver, err
}

func (m *Module) update(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(c.Body(), &body); err != nil || body == nil {
			return httpx.Err(400, "bad_request", "Malformed request body")
		}
		var version int
		if json.Unmarshal(body["version"], &version) != nil || version < 1 {
			return validation(map[string]string{"version": "required"})
		}
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)
		cur, err := m.lock(c, tx, e, id)
		if err != nil {
			return err
		}
		if cur != version {
			j, err := m.fetch(c, tx, e, id)
			if err != nil {
				return err
			}
			return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": j})
		}
		v, err := e.values(c, tx, m.d.Keys, body, false)
		if err != nil {
			return err
		}
		org, by := httpx.OrgID(c), httpx.UserID(c)
		sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
		for _, k := range sortedKeys(v) {
			args = append(args, v[k])
			sets = append(sets, k+" = $"+itoa(len(args)))
		}
		if _, err := tx.Exec(c, `UPDATE `+e.table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
			return dbErr(err)
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "update", By: by, Diff: v}); err != nil {
			return err
		}
		if e.after != nil {
			if err := e.after(c, tx, id, "update"); err != nil {
				return err
			}
		}
		j, err := m.fetch(c, tx, e, id)
		if err != nil {
			return err
		}
		if err := tx.Commit(c); err != nil {
			return err
		}
		return send(c, 200, j)
	}
}

func (m *Module) remove(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)
		if _, err := m.lock(c, tx, e, id); err != nil {
			return err
		}
		if e.beforeDelete != nil {
			if err := e.beforeDelete(c, tx, id); err != nil {
				return err
			}
		}
		org, by := httpx.OrgID(c), httpx.UserID(c)
		if _, err := tx.Exec(c, `UPDATE `+e.table+` SET deleted_at=now(), updated_by=$3, version=version+1 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
			return err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "delete", By: by}); err != nil {
			return err
		}
		if err := tx.Commit(c); err != nil {
			return err
		}
		return c.SendStatus(204)
	}
}
