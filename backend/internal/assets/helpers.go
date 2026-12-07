package assets

// Shared helpers: same request/response contract as internal/money and internal/stock.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

func validation(fields map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
}

func idParam(c fiber.Ctx, key string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(key))
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

func bad() error { return httpx.Err(400, "bad_request", "Malformed request body") }

// opt is an optional JSON field: absent (Set=false), null (Null=true) or a value.
type opt[T any] struct {
	Set, Null bool
	V         T
}

func (o *opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.V)
}

func (o opt[T]) val() any {
	if o.Null {
		return nil
	}
	return o.V
}

func exists(ctx context.Context, q db.Querier, sql string, args ...any) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS(`+sql+`)`, args...).Scan(&ok)
	return ok, err
}

func itoa(n int) string { return strconv.Itoa(n) }

func orgToday(ctx context.Context, q db.Querier, org uuid.UUID) (string, error) {
	var d string
	err := q.QueryRow(ctx, `SELECT to_char((now() AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&d)
	return d, err
}

func validDate(s string) bool { _, err := time.Parse("2006-01-02", s); return err == nil }

// dateField validates a required date; when creating without one it defaults to the org's today.
func dateField(c fiber.Ctx, q db.Querier, o opt[string], creating bool, key string, f map[string]string, v map[string]any) error {
	switch {
	case o.Set && (o.Null || !validDate(o.V)):
		f[key] = "invalid"
	case o.Set:
		v[key] = o.V
	case creating:
		d, err := orgToday(c, q, httpx.OrgID(c))
		if err != nil {
			return err
		}
		v[key] = d
	}
	return nil
}

// deviceTime stores when an offline write was made on the device (RFC 3339; ignored if malformed).
func deviceTime(o opt[string], v map[string]any) {
	if !o.Set || o.Null {
		return
	}
	if t, err := time.Parse(time.RFC3339, o.V); err == nil {
		v["device_time"] = t
	}
}

// optDate validates a nullable date.
func optDate(o opt[string], key string, f map[string]string, v map[string]any) {
	if !o.Set {
		return
	}
	if !o.Null && !validDate(o.V) {
		f[key] = "invalid"
	}
	v[key] = o.val()
}

// text validates a trimmed optional text field.
func text(o opt[string], key string, max int, f map[string]string, v map[string]any) {
	if !o.Set {
		return
	}
	s := strings.TrimSpace(o.V)
	if len([]rune(s)) > max {
		f[key] = "too_long"
	}
	v[key] = s
}

func sendJSON(c fiber.Ctx, status int, j json.RawMessage) error {
	c.Status(status).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

// strip removes keys from a JSON object (amounts for roles without see_money).
func strip(j json.RawMessage, keys ...string) (json.RawMessage, error) {
	var row map[string]any
	if err := json.Unmarshal(j, &row); err != nil {
		return nil, err
	}
	for _, k := range keys {
		delete(row, k)
	}
	return json.Marshal(row)
}

// moneyPost returns a post-processor hiding keys when the caller lacks see_money.
func moneyPost(c fiber.Ctx, keys ...string) func(json.RawMessage) (json.RawMessage, error) {
	if perm.FromCtx(c).SeeMoney {
		return nil
	}
	return func(j json.RawMessage) (json.RawMessage, error) { return strip(j, keys...) }
}

// farmOf is each table's farm expression for member scope (TODO 27): machines, meters and lab tests belong to a
// farm; plans/breakdowns to their asset's farm; readings to their meter's farm.
var farmOf = map[string]string{
	"assets": "t.farm_id", "meters": "t.farm_id", "lab_tests": "t.farm_id",
	"maintenance_plans": "(SELECT a.farm_id FROM assets a WHERE a.id=t.asset_id)",
	"breakdowns":        "(SELECT a.farm_id FROM assets a WHERE a.id=t.asset_id)",
	"readings":          "(SELECT mt.farm_id FROM meters mt WHERE mt.id=t.meter_id)",
	"farms":             "t.id",
}

// farmScope limits rows of table (alias t) to farms that contain the member's scope (a member limited to a field
// still works with that farm's machines and meters). "" when the caller is unrestricted.
func farmScope(c fiber.Ctx, table string, next int) (string, []any) {
	a := perm.FromCtx(c)
	expr, ok := farmOf[table]
	if a == nil || a.IsOwner || a.Scope == nil || !ok {
		return "", nil
	}
	s := a.Scope
	return " AND " + expr + " IN (SELECT unnest($" + itoa(next) + "::uuid[]) UNION SELECT farm_id FROM blocks WHERE id = ANY($" + itoa(next+1) +
			") UNION SELECT farm_id FROM fields WHERE id = ANY($" + itoa(next+2) + "))",
		[]any{orEmpty(s.Farms), orEmpty(s.Blocks), orEmpty(s.Fields)}
}

func orEmpty(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// tableOf reads the table name from a " FROM <table> t" clause.
func tableOf(from string) string {
	if f := strings.Fields(from); len(f) >= 2 {
		return f[1]
	}
	return ""
}

// inScope reports whether row id of table is inside the caller's scope (true when unrestricted).
func inScope(c fiber.Ctx, q db.Querier, table string, id uuid.UUID) (bool, error) {
	sc, args := farmScope(c, table, 2)
	if sc == "" {
		return true, nil
	}
	return exists(c, q, `SELECT 1 FROM `+table+` t WHERE t.id=$1`+sc, append([]any{id}, args...)...)
}

// fetch loads one row as JSON (404 when not in the org) and applies post.
func fetch(c fiber.Ctx, q db.Querier, sel, from, cond string, id uuid.UUID, post func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	var j json.RawMessage
	sc, sargs := farmScope(c, tableOf(from), 3)
	err := q.QueryRow(c, `SELECT (`+sel+`)`+from+` WHERE t.id=$1 AND t.org_id=$2 AND `+cond+sc, append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if post != nil {
		return post(j)
	}
	return j, nil
}

// assignedOnly limits rows to the caller's own entries for visibility=assigned roles.
func assignedOnly(c fiber.Ctx, cond string, args []any) (string, []any) {
	if a := perm.FromCtx(c); !a.IsOwner && a.Visibility == "assigned" {
		args = append(args, a.UserID)
		cond += " AND t.created_by = $" + itoa(len(args)+1)
	}
	return cond, args
}

func (m *Module) page(c fiber.Ctx, spec listquery.Spec, sel, from, cond string, post func(json.RawMessage) (json.RawMessage, error), args ...any) error {
	q, err := listquery.Parse(c.Query, spec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	type row struct {
		J    json.RawMessage
		Sort any
		ID   uuid.UUID
	}
	sc, sargs := farmScope(c, tableOf(from), 2+len(args))
	args = append(args, sargs...)
	sql, qargs := q.SQL("SELECT ("+sel+"), "+q.SortColumn()+", t.id"+from, cond+sc, append([]any{httpx.OrgID(c)}, args...)...)
	rows, err := m.d.DB.Query(c, sql, qargs...)
	if err != nil {
		return err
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

// insertRow inserts v (+ org/created_by/updated_by and a client id) and returns the id.
func insertRow(c fiber.Ctx, tx pgx.Tx, table string, id opt[uuid.UUID], v map[string]any) (uuid.UUID, error) {
	org, by := httpx.OrgID(c), httpx.UserID(c)
	cols, args := []string{"org_id", "created_by", "updated_by"}, []any{org, by, by}
	if id.Set && !id.Null {
		cols, args = append(cols, "id"), append(args, id.V)
	}
	for k, x := range v {
		cols, args = append(cols, k), append(args, x)
	}
	phs := make([]string, len(args))
	for i := range args {
		phs[i] = "$" + itoa(i+1)
	}
	var out uuid.UUID
	err := tx.QueryRow(c, `INSERT INTO `+table+`(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING id`, args...).Scan(&out)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return out, httpx.Err(409, "already_exists", "This record already exists")
	}
	if err != nil {
		return out, err
	}
	return out, history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: out, Op: "create", By: by, Diff: redact(v)})
}

// redact keeps encrypted values out of record_history.
func redact(v map[string]any) map[string]any {
	out := map[string]any{}
	for k, x := range v {
		if strings.HasSuffix(k, "_enc") {
			out[strings.TrimSuffix(k, "_enc")] = "changed"
			continue
		}
		out[k] = x
	}
	return out
}

// tx runs fn in a transaction and sends its JSON with status.
func (m *Module) tx(c fiber.Ctx, status int, fn func(tx pgx.Tx) (json.RawMessage, error)) error {
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	j, err := fn(tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, status, j)
}

// lock loads the version of a live row for update (404 when not in the org).
func lock(c fiber.Ctx, tx pgx.Tx, table string, id uuid.UUID, extra ...any) (int, error) {
	var ver int
	dest := append([]any{&ver}, extra...)
	cols := "version"
	if len(extra) > 0 {
		cols += ", status"
	}
	sc, sargs := farmScope(c, table, 3)
	err := tx.QueryRow(c, `SELECT `+cols+` FROM `+table+` t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+sc+` FOR UPDATE OF t`,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, httpx.ErrNotFound
	}
	return ver, err
}

// updateRow applies v at version (409 with the current row on a stale version).
func updateRow(c fiber.Ctx, tx pgx.Tx, table string, id uuid.UUID, version, cur int, v map[string]any, fetch func(db.Querier, uuid.UUID) (json.RawMessage, error)) error {
	if cur != version {
		j, err := fetch(tx, id)
		if err != nil {
			return err
		}
		return &conflict{j}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
	for k, x := range v {
		args = append(args, x)
		sets = append(sets, k+" = $"+itoa(len(args)))
	}
	if _, err := tx.Exec(c, `UPDATE `+table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
		return err
	}
	return history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: id, Op: "update", By: by, Diff: redact(v)})
}

// conflict is a stale-version error carrying the current row.
type conflict struct{ current json.RawMessage }

func (e *conflict) Error() string { return "conflict" }

// send409 turns a *conflict into the standard 409 body; other errors pass through.
func send409(c fiber.Ctx, err error) error {
	var cf *conflict
	if errors.As(err, &cf) {
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": cf.current})
	}
	return err
}

// softDelete marks a row deleted; before runs in the same tx (status must allow it).
func (m *Module) softDelete(c fiber.Ctx, table string, before func(tx pgx.Tx, id uuid.UUID) error) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := lock(c, tx, table, id); err != nil {
		return err
	}
	if before != nil {
		if err := before(tx, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(c, `UPDATE `+table+` SET deleted_at=now(), updated_by=$3, version=version+1 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

// inOrg checks that id is a live row of table in the caller's org.
func inOrg(c fiber.Ctx, q db.Querier, table string, id uuid.UUID) (bool, error) {
	return exists(c, q, `SELECT 1 FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, httpx.OrgID(c))
}

func lookupOK(c fiber.Ctx, q db.Querier, list string, id uuid.UUID) (bool, error) {
	return exists(c, q, `SELECT 1 FROM lookup_values WHERE id=$1 AND list_key=$2 AND active AND merged_into IS NULL`, id, list)
}
