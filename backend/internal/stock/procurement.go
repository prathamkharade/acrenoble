package stock

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Procurement (M13-B3, RULES §17): purchase requests → RFQs to several suppliers → quotes → comparison by
// landed cost per unit (price + tax + the quote's freight shared by line value) → award (a non-lowest line needs a
// reason) → a purchase that goes through the purchase approval and becomes a purchase order (po_no, ordered).

// qtyLine is a requested item: quantity in any unit of the item's kind, stored in the item's unit.
type qtyLine struct {
	ItemID uuid.UUID `json:"item_id"`
	Qty    float64   `json:"qty"`
	Unit   string    `json:"unit"`
	Note   string    `json:"note"`
	NeedBy *string   `json:"need_by"`
}

// checkQtyLines validates item lines (into f, keys lines.<i>.<field>) and converts units in place.
func (m *Module) checkQtyLines(ctx context.Context, org uuid.UUID, lines []qtyLine, f map[string]string) error {
	if len(lines) == 0 {
		f["lines"] = "required"
	}
	if len(lines) > 200 {
		f["lines"] = "too_long"
	}
	for i, l := range lines {
		k := "lines." + itoa(i) + "."
		if l.Qty <= 0 || l.Qty > 1e12 {
			f[k+"qty"] = "invalid"
		}
		if len([]rune(l.Note)) > 200 {
			f[k+"note"] = "too_long"
		}
		if l.NeedBy != nil && !validDate(*l.NeedBy) {
			f[k+"need_by"] = "invalid"
		}
		ok, err := exists(ctx, m.d.DB, `SELECT 1 FROM items WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, l.ItemID, org)
		if err != nil {
			return err
		}
		if !ok {
			f[k+"item_id"] = "invalid"
			continue
		}
		if l.Unit != "" && f[k+"qty"] == "" {
			q, err := Convert(ctx, m.d.DB, org, l.ItemID, l.Qty, l.Unit)
			if errors.Is(err, ErrUnitMismatch) || q == 0 {
				f[k+"unit"] = "unit_mismatch"
				continue
			} else if err != nil {
				return err
			}
			lines[i].Qty, lines[i].Unit = q, ""
		}
	}
	return nil
}

func textField(f map[string]string, v map[string]any, key string, o opt[string], max int) {
	if !o.Set {
		return
	}
	s := strings.TrimSpace(o.V)
	if len([]rune(s)) > max {
		f[key] = "too_long"
	}
	v[key] = s
}

func dateField(f map[string]string, v map[string]any, key string, o opt[string]) {
	if !o.Set {
		return
	}
	if o.Null || o.V == "" {
		v[key] = nil
		return
	}
	if !validDate(o.V) {
		f[key] = "invalid"
	}
	v[key] = o.V
}

// ---------------------------------------------------------------- purchase requests

type requestIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	NeedBy     opt[string]    `json:"need_by"`
	TargetType opt[string]    `json:"target_type"`
	TargetID   opt[uuid.UUID] `json:"target_id"`
	Notes      opt[string]    `json:"notes"`
	Lines      *[]qtyLine     `json:"lines"`
	Version    int            `json:"version"`
}

var targetTables = map[string]string{"farm": "farms", "field": "fields", "crop_batch": "crop_batches"}

func (m *Module) checkRequest(c fiber.Ctx, in *requestIn, creating bool) (map[string]any, error) {
	org := httpx.OrgID(c)
	f, v := map[string]string{}, map[string]any{}
	dateField(f, v, "need_by", in.NeedBy)
	textField(f, v, "notes", in.Notes, 2000)
	if in.TargetType.Set || in.TargetID.Set {
		if in.TargetType.Null || in.TargetType.V == "" {
			v["target_type"], v["target_id"] = nil, nil
		} else {
			t, ok := targetTables[in.TargetType.V]
			if !ok || !in.TargetID.Set || in.TargetID.Null {
				f["target_type"] = "invalid"
			} else {
				found, err := exists(c, m.d.DB, `SELECT 1 FROM `+t+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.TargetID.V, org)
				if err != nil {
					return nil, err
				}
				if !found {
					f["target_id"] = "invalid"
				}
			}
			v["target_type"], v["target_id"] = in.TargetType.V, in.TargetID.val()
		}
	}
	if in.Lines != nil {
		if err := m.checkQtyLines(c, org, *in.Lines, f); err != nil {
			return nil, err
		}
	} else if creating {
		f["lines"] = "required"
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const requestJSON = `to_jsonb(t) - 'org_id' || jsonb_build_object('requested_by_name', u.name,
	'target_name', CASE t.target_type WHEN 'farm' THEN (SELECT name FROM farms WHERE id=t.target_id)
		WHEN 'field' THEN (SELECT name FROM fields WHERE id=t.target_id) WHEN 'crop_batch' THEN (SELECT name FROM crop_batches WHERE id=t.target_id) END,
	'lines', coalesce((SELECT jsonb_agg(to_jsonb(l) - 'org_id' - 'request_id' || jsonb_build_object('item_name', i.name, 'unit', i.unit) ORDER BY l.sort)
		FROM purchase_request_lines l JOIN items i ON i.id=l.item_id WHERE l.request_id=t.id), '[]'::jsonb),
	'rfq_id', (SELECT r.id FROM rfqs r WHERE r.request_id=t.id AND r.deleted_at IS NULL AND r.status <> 'cancelled' ORDER BY r.created_at DESC LIMIT 1))`
const requestFrom = ` FROM purchase_requests t LEFT JOIN users u ON u.id=t.requested_by`

func (m *Module) fetchRequest(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+requestJSON+requestFrom+` WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return j, err
}

var requestSpec = listquery.Spec{
	Filters:     map[string]listquery.Field{"status": {Column: "t.status", Type: listquery.Text}, "need_by": {Column: "t.need_by", Type: listquery.Time}},
	Sorts:       map[string]listquery.Field{"created_at": {Column: "t.created_at", Type: listquery.Time}, "need_by": {Column: "t.need_by", Type: listquery.Time}},
	DefaultSort: "-created_at", IDColumn: "t.id",
}

func (m *Module) listRequests(c fiber.Ctx) error {
	return m.page(c, requestSpec, "SELECT ("+requestJSON+")", requestFrom, "t.org_id = $1 AND t.deleted_at IS NULL", nil)
}

func (m *Module) getRequest(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchRequest(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func writeRequestLines(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, lines []qtyLine) error {
	if _, err := tx.Exec(ctx, `DELETE FROM purchase_request_lines WHERE request_id=$1`, id); err != nil {
		return err
	}
	for i, l := range lines {
		if _, err := tx.Exec(ctx, `INSERT INTO purchase_request_lines(org_id, request_id, item_id, qty, note, sort) VALUES ($1,$2,$3,$4,$5,$6)`,
			org, id, l.ItemID, l.Qty, strings.TrimSpace(l.Note), i); err != nil {
			return err
		}
	}
	return nil
}

// insertRow inserts cols/args + v into table and returns the id (409 already_exists on a duplicate id).
func insertRow(ctx context.Context, tx pgx.Tx, table string, cols []string, args []any, v map[string]any) (uuid.UUID, error) {
	for k, x := range v {
		cols, args = append(cols, k), append(args, x)
	}
	phs := make([]string, len(args))
	for i := range args {
		phs[i] = "$" + itoa(i+1)
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO `+table+`(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING id`, args...).Scan(&id)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return id, httpx.Err(409, "already_exists", "This record already exists")
	}
	return id, err
}

func updateRow(ctx context.Context, tx pgx.Tx, table string, id, org, by uuid.UUID, v map[string]any) error {
	sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
	for k, x := range v {
		args = append(args, x)
		sets = append(sets, k+" = $"+itoa(len(args)))
	}
	_, err := tx.Exec(ctx, `UPDATE `+table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...)
	return err
}

func (m *Module) createRequest(c fiber.Ctx) error {
	var in requestIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkRequest(c, &in, true)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	cols, args := []string{"org_id", "created_by", "updated_by", "requested_by"}, []any{org, by, by, by}
	if in.ID.Set && !in.ID.Null {
		cols, args = append(cols, "id"), append(args, in.ID.V)
	}
	var no string
	if err := tx.QueryRow(c, `SELECT doc_next_no($1, 'PR', org_today($1))`, org).Scan(&no); err != nil {
		return err
	}
	cols, args = append(cols, "no"), append(args, no)
	id, err := insertRow(c, tx, "purchase_requests", cols, args, v)
	if err != nil {
		return err
	}
	if err := writeRequestLines(c, tx, org, id, *in.Lines); err != nil {
		return err
	}
	v["no"], v["lines"] = no, len(*in.Lines)
	return m.finish(c, tx, "purchase_requests", id, "create", v, 201, m.fetchRequest)
}

// finish records history, fetches the row, commits and sends it.
func (m *Module) finish(c fiber.Ctx, tx pgx.Tx, entity string, id uuid.UUID, op string, diff map[string]any, status int,
	fetch func(fiber.Ctx, db.Querier, uuid.UUID) (json.RawMessage, error)) error {
	if err := history.Record(c, tx, history.Entry{OrgID: httpx.OrgID(c), Entity: entity, EntityID: id, Op: op, By: httpx.UserID(c), Diff: diff}); err != nil {
		return err
	}
	j, err := fetch(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, status, j)
}

// lockRow loads status/version (and an optional extra column) of a live org row FOR UPDATE; 404 when absent.
func lockRow(c fiber.Ctx, tx pgx.Tx, table string, id uuid.UUID) (status string, version int, err error) {
	err = tx.QueryRow(c, `SELECT status, version FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, httpx.OrgID(c)).Scan(&status, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = httpx.ErrNotFound
	}
	return
}

func (m *Module) conflict(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, fetch func(fiber.Ctx, db.Querier, uuid.UUID) (json.RawMessage, error)) error {
	j, err := fetch(c, tx, id)
	if err != nil {
		return err
	}
	return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": j})
}

// ownRequest: the requester may change their own open request; others need purchases.edit.
func ownRequest(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	a := perm.FromCtx(c)
	if a.Can("purchases.edit") {
		return nil
	}
	var by *uuid.UUID
	if err := tx.QueryRow(c, `SELECT requested_by FROM purchase_requests WHERE id=$1`, id).Scan(&by); err != nil {
		return err
	}
	if by == nil || *by != a.UserID {
		return perm.ErrDenied
	}
	return nil
}

func (m *Module) updateRequest(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in requestIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkRequest(c, &in, false)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	status, version, err := lockRow(c, tx, "purchase_requests", id)
	if err != nil {
		return err
	}
	if err := ownRequest(c, tx, id); err != nil {
		return err
	}
	if version != in.Version {
		return m.conflict(c, tx, id, m.fetchRequest)
	}
	if status != "open" {
		return httpx.Err(409, "request_locked", "Only an open request can be changed")
	}
	if err := updateRow(c, tx, "purchase_requests", id, org, by, v); err != nil {
		return err
	}
	if in.Lines != nil {
		if err := writeRequestLines(c, tx, org, id, *in.Lines); err != nil {
			return err
		}
		v["lines"] = len(*in.Lines)
	}
	return m.finish(c, tx, "purchase_requests", id, "update", v, 200, m.fetchRequest)
}

func (m *Module) cancelRequest(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	status, _, err := lockRow(c, tx, "purchase_requests", id)
	if err != nil {
		return err
	}
	if err := ownRequest(c, tx, id); err != nil {
		return err
	}
	if status != "open" && status != "rfq" {
		return httpx.Err(409, "request_locked", "This request is already ordered or cancelled")
	}
	if err := updateRow(c, tx, "purchase_requests", id, httpx.OrgID(c), httpx.UserID(c), map[string]any{"status": "cancelled"}); err != nil {
		return err
	}
	return m.finish(c, tx, "purchase_requests", id, "update", map[string]any{"action": "cancel"}, 200, m.fetchRequest)
}

func (m *Module) deleteRequest(c fiber.Ctx) error {
	return m.softDelete(c, "purchase_requests", ` AND status IN ('open','cancelled')`)
}

// ---------------------------------------------------------------- RFQs

type rfqIn struct {
	ID        opt[uuid.UUID] `json:"id"`
	RequestID opt[uuid.UUID] `json:"request_id"`
	Title     opt[string]    `json:"title"`
	DueOn     opt[string]    `json:"due_on"`
	Notes     opt[string]    `json:"notes"`
	PartyIDs  *[]uuid.UUID   `json:"party_ids"`
	Lines     *[]qtyLine     `json:"lines"`
	Version   int            `json:"version"`
}

func (m *Module) checkRFQ(c fiber.Ctx, in *rfqIn, creating bool) (map[string]any, error) {
	org := httpx.OrgID(c)
	f, v := map[string]string{}, map[string]any{}
	textField(f, v, "title", in.Title, 120)
	textField(f, v, "notes", in.Notes, 2000)
	dateField(f, v, "due_on", in.DueOn)
	if creating && in.RequestID.Set && !in.RequestID.Null {
		var status string
		err := m.d.DB.QueryRow(c, `SELECT status FROM purchase_requests WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.RequestID.V, org).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			f["request_id"] = "invalid"
		} else if err != nil {
			return nil, err
		} else if status != "open" && status != "rfq" {
			f["request_id"] = "closed"
		}
		v["request_id"] = in.RequestID.V
		if in.Lines == nil && f["request_id"] == "" { // copy the request's lines
			rows, err := m.d.DB.Query(c, `SELECT l.item_id, l.qty, r.need_by::text FROM purchase_request_lines l JOIN purchase_requests r ON r.id=l.request_id
				WHERE l.request_id=$1 ORDER BY l.sort`, in.RequestID.V)
			if err != nil {
				return nil, err
			}
			ls, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (qtyLine, error) {
				var l qtyLine
				return l, r.Scan(&l.ItemID, &l.Qty, &l.NeedBy)
			})
			if err != nil {
				return nil, err
			}
			in.Lines = &ls
		}
	}
	if in.PartyIDs != nil {
		if len(*in.PartyIDs) == 0 || len(*in.PartyIDs) > 50 {
			f["party_ids"] = "required"
		}
		for i, p := range *in.PartyIDs {
			ok, err := exists(c, m.d.DB, `SELECT 1 FROM parties WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, p, org)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["party_ids."+itoa(i)] = "invalid"
			}
		}
	} else if creating {
		f["party_ids"] = "required"
	}
	if in.Lines != nil {
		if err := m.checkQtyLines(c, org, *in.Lines, f); err != nil {
			return nil, err
		}
	} else if creating {
		f["lines"] = "required"
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func writeRFQParties(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, parties []uuid.UUID) error {
	// parties that already quoted stay invited
	if _, err := tx.Exec(ctx, `DELETE FROM rfq_parties WHERE rfq_id=$1 AND NOT (party_id = ANY($2))
		AND party_id NOT IN (SELECT party_id FROM quotes WHERE rfq_id=$1 AND deleted_at IS NULL)`, id, parties); err != nil {
		return err
	}
	for _, p := range parties {
		if _, err := tx.Exec(ctx, `INSERT INTO rfq_parties(org_id, rfq_id, party_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, org, id, p); err != nil {
			return err
		}
	}
	return nil
}

func writeRFQLines(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, lines []qtyLine) error {
	if _, err := tx.Exec(ctx, `DELETE FROM rfq_lines WHERE rfq_id=$1`, id); err != nil {
		return err
	}
	for i, l := range lines {
		if _, err := tx.Exec(ctx, `INSERT INTO rfq_lines(org_id, rfq_id, item_id, qty, need_by, sort) VALUES ($1,$2,$3,$4,$5,$6)`,
			org, id, l.ItemID, l.Qty, l.NeedBy, i); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) createRFQ(c fiber.Ctx) error {
	var in rfqIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkRFQ(c, &in, true)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	cols, args := []string{"org_id", "created_by", "updated_by"}, []any{org, by, by}
	if in.ID.Set && !in.ID.Null {
		cols, args = append(cols, "id"), append(args, in.ID.V)
	}
	var no string
	if err := tx.QueryRow(c, `SELECT doc_next_no($1, 'RFQ', org_today($1))`, org).Scan(&no); err != nil {
		return err
	}
	cols, args = append(cols, "no"), append(args, no)
	id, err := insertRow(c, tx, "rfqs", cols, args, v)
	if err != nil {
		return err
	}
	if err := writeRFQLines(c, tx, org, id, *in.Lines); err != nil {
		return err
	}
	if err := writeRFQParties(c, tx, org, id, *in.PartyIDs); err != nil {
		return err
	}
	if r, ok := v["request_id"].(uuid.UUID); ok {
		if _, err := tx.Exec(c, `UPDATE purchase_requests SET status='rfq', version=version+1, updated_by=$2 WHERE id=$1 AND status='open'`, r, by); err != nil {
			return err
		}
	}
	v["no"], v["lines"], v["parties"] = no, len(*in.Lines), len(*in.PartyIDs)
	return m.finish(c, tx, "rfqs", id, "create", v, 201, m.fetchRFQ)
}

func (m *Module) updateRFQ(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in rfqIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	in.RequestID = opt[uuid.UUID]{}
	v, err := m.checkRFQ(c, &in, false)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	status, version, err := lockRow(c, tx, "rfqs", id)
	if err != nil {
		return err
	}
	if version != in.Version {
		return m.conflict(c, tx, id, m.fetchRFQ)
	}
	if status != "open" {
		return httpx.Err(409, "rfq_closed", "This RFQ is awarded or cancelled")
	}
	if in.Lines != nil {
		quoted, err := exists(c, tx, `SELECT 1 FROM quotes WHERE rfq_id=$1 AND deleted_at IS NULL`, id)
		if err != nil {
			return err
		}
		if quoted {
			return httpx.Err(409, "rfq_has_quotes", "Lines cannot change once a quote is in; cancel and make a new RFQ")
		}
	}
	if err := updateRow(c, tx, "rfqs", id, org, by, v); err != nil {
		return err
	}
	if in.Lines != nil {
		if err := writeRFQLines(c, tx, org, id, *in.Lines); err != nil {
			return err
		}
		v["lines"] = len(*in.Lines)
	}
	if in.PartyIDs != nil {
		if err := writeRFQParties(c, tx, org, id, *in.PartyIDs); err != nil {
			return err
		}
		v["parties"] = len(*in.PartyIDs)
	}
	return m.finish(c, tx, "rfqs", id, "update", v, 200, m.fetchRFQ)
}

func (m *Module) cancelRFQ(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	status, _, err := lockRow(c, tx, "rfqs", id)
	if err != nil {
		return err
	}
	awarded, err := exists(c, tx, `SELECT 1 FROM quote_lines ql JOIN quotes q ON q.id=ql.quote_id WHERE q.rfq_id=$1 AND ql.awarded`, id)
	if err != nil {
		return err
	}
	if status != "open" || awarded {
		return httpx.Err(409, "rfq_closed", "An awarded or cancelled RFQ cannot be cancelled")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if err := updateRow(c, tx, "rfqs", id, org, by, map[string]any{"status": "cancelled"}); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE purchase_requests SET status='open', version=version+1, updated_by=$2
		WHERE id=(SELECT request_id FROM rfqs WHERE id=$1) AND status='rfq'`, id, by); err != nil {
		return err
	}
	return m.finish(c, tx, "rfqs", id, "update", map[string]any{"action": "cancel"}, 200, m.fetchRFQ)
}

func (m *Module) deleteRFQ(c fiber.Ctx) error {
	return m.softDelete(c, "rfqs", ` AND status IN ('open','cancelled') AND NOT EXISTS (SELECT 1 FROM quote_lines ql JOIN quotes q ON q.id=ql.quote_id
		WHERE q.rfq_id=rfqs.id AND ql.awarded)`)
}

// ---------------------------------------------------------------- comparison

type rfqLineView struct {
	ID          uuid.UUID  `json:"id"`
	ItemID      uuid.UUID  `json:"item_id"`
	ItemName    string     `json:"item_name"`
	Unit        string     `json:"unit"`
	Qty         float64    `json:"qty"`
	NeedBy      *string    `json:"need_by"`
	BestQuoteID *uuid.UUID `json:"best_quote_id"`
	BestUnit    *float64   `json:"best_landed_unit,omitempty"`
	AwardedTo   *uuid.UUID `json:"awarded_quote_id"`
}

type quoteLineView struct {
	RFQLineID  uuid.UUID `json:"rfq_line_id"`
	Price      float64   `json:"price"`
	TaxPct     float64   `json:"tax_pct"`
	Freight    float64   `json:"freight_share"`
	LineLanded float64   `json:"line_landed"`
	LandedUnit float64   `json:"landed_unit"`
	Best       bool      `json:"best"`
	Awarded    bool      `json:"awarded"`
}

type quoteView struct {
	ID           uuid.UUID       `json:"id"`
	PartyID      uuid.UUID       `json:"party_id"`
	PartyName    string          `json:"party_name"`
	QuotedOn     string          `json:"quoted_on"`
	ValidUntil   *string         `json:"valid_until"`
	DeliveryDays int             `json:"delivery_days"`
	Terms        string          `json:"terms"`
	Freight      float64         `json:"freight"`
	LandedTotal  float64         `json:"landed_total"`
	Status       string          `json:"status"`
	Version      int             `json:"version"`
	Expired      bool            `json:"expired"`
	Complete     bool            `json:"complete"`
	Lowest       bool            `json:"lowest"`
	Lines        []quoteLineView `json:"lines"`
}

type rfqView struct {
	Row      map[string]any
	Lines    []rfqLineView
	Quotes   []quoteView
	Parties  []map[string]any
	Purchase []map[string]any
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// landed fills each quote line's freight share (quote freight by line value incl. tax; equally when the value is 0),
// landed total and landed cost per unit; marks the best quote per line and the lowest complete quote.
func landed(lines []rfqLineView, quotes []quoteView) {
	qty := map[uuid.UUID]float64{}
	for _, l := range lines {
		qty[l.ID] = l.Qty
	}
	for qi := range quotes {
		q := &quotes[qi]
		sum := 0.0
		for _, ql := range q.Lines {
			sum += qty[ql.RFQLineID] * ql.Price * (1 + ql.TaxPct/100)
		}
		total := 0.0
		for li := range q.Lines {
			ql := &q.Lines[li]
			v := qty[ql.RFQLineID] * ql.Price * (1 + ql.TaxPct/100)
			share := 0.0
			if sum > 0 {
				share = q.Freight * v / sum
			} else if len(q.Lines) > 0 {
				share = q.Freight / float64(len(q.Lines))
			}
			ql.Freight = round2(share)
			ql.LineLanded = round2(v + share)
			if qty[ql.RFQLineID] > 0 {
				ql.LandedUnit = math.Round((v+share)/qty[ql.RFQLineID]*10000) / 10000
			}
			total += v + share
		}
		q.LandedTotal = round2(total)
		q.Complete = len(q.Lines) == len(lines)
	}
	for li := range lines {
		l := &lines[li]
		for qi := range quotes {
			for _, ql := range quotes[qi].Lines {
				if ql.RFQLineID != l.ID {
					continue
				}
				if ql.Awarded {
					id := quotes[qi].ID
					l.AwardedTo = &id
				}
				if l.BestUnit == nil || ql.LandedUnit < *l.BestUnit-1e-9 {
					u, id := ql.LandedUnit, quotes[qi].ID
					l.BestUnit, l.BestQuoteID = &u, &id
				}
			}
		}
		for qi := range quotes {
			for k := range quotes[qi].Lines {
				ql := &quotes[qi].Lines[k]
				if ql.RFQLineID == l.ID && l.BestUnit != nil && ql.LandedUnit <= *l.BestUnit+1e-9 {
					ql.Best = true
				}
			}
		}
	}
	lowest := -1
	for qi := range quotes {
		if quotes[qi].Complete && (lowest < 0 || quotes[qi].LandedTotal < quotes[lowest].LandedTotal) {
			lowest = qi
		}
	}
	if lowest >= 0 {
		quotes[lowest].Lowest = true
	}
}

func (m *Module) loadRFQ(ctx context.Context, q db.Querier, org, id uuid.UUID) (*rfqView, error) {
	var row map[string]any
	err := q.QueryRow(ctx, `SELECT to_jsonb(t) - 'org_id' || jsonb_build_object('request_no', (SELECT no FROM purchase_requests WHERE id=t.request_id))
		FROM rfqs t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, id, org).Scan(&row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v := &rfqView{Row: row}
	rows, err := q.Query(ctx, `SELECT l.id, l.item_id, i.name, i.unit, l.qty::float8, l.need_by::text FROM rfq_lines l JOIN items i ON i.id=l.item_id
		WHERE l.rfq_id=$1 ORDER BY l.sort, l.id`, id)
	if err != nil {
		return nil, err
	}
	if v.Lines, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (rfqLineView, error) {
		var l rfqLineView
		return l, r.Scan(&l.ID, &l.ItemID, &l.ItemName, &l.Unit, &l.Qty, &l.NeedBy)
	}); err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT q.id, q.party_id, p.name, q.quoted_on::text, q.valid_until::text, q.delivery_days, q.terms, q.freight::float8,
			q.status, q.version, coalesce(q.valid_until < org_today(q.org_id), false)
		FROM quotes q JOIN parties p ON p.id=q.party_id WHERE q.rfq_id=$1 AND q.deleted_at IS NULL ORDER BY q.created_at, q.id`, id)
	if err != nil {
		return nil, err
	}
	if v.Quotes, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (quoteView, error) {
		var x quoteView
		return x, r.Scan(&x.ID, &x.PartyID, &x.PartyName, &x.QuotedOn, &x.ValidUntil, &x.DeliveryDays, &x.Terms, &x.Freight, &x.Status, &x.Version, &x.Expired)
	}); err != nil {
		return nil, err
	}
	for qi := range v.Quotes {
		rows, err := q.Query(ctx, `SELECT ql.rfq_line_id, ql.price::float8, ql.tax_pct::float8, ql.awarded FROM quote_lines ql JOIN rfq_lines l ON l.id=ql.rfq_line_id
			WHERE ql.quote_id=$1 ORDER BY l.sort, l.id`, v.Quotes[qi].ID)
		if err != nil {
			return nil, err
		}
		if v.Quotes[qi].Lines, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (quoteLineView, error) {
			var x quoteLineView
			return x, r.Scan(&x.RFQLineID, &x.Price, &x.TaxPct, &x.Awarded)
		}); err != nil {
			return nil, err
		}
	}
	landed(v.Lines, v.Quotes)
	rows, err = q.Query(ctx, `SELECT jsonb_build_object('party_id', rp.party_id, 'name', p.name,
			'quoted', EXISTS(SELECT 1 FROM quotes q WHERE q.rfq_id=rp.rfq_id AND q.party_id=rp.party_id AND q.deleted_at IS NULL), 'score', vendor_score(p.id))
		FROM rfq_parties rp JOIN parties p ON p.id=rp.party_id WHERE rp.rfq_id=$1 ORDER BY p.name, p.id`, id)
	if err != nil {
		return nil, err
	}
	if v.Parties, err = pgx.CollectRows(rows, pgx.RowTo[map[string]any]); err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT jsonb_build_object('id', pu.id, 'po_no', pu.po_no, 'status', pu.status, 'party_name', p.name)
		FROM purchases pu JOIN quotes q ON q.id=pu.quote_id LEFT JOIN parties p ON p.id=pu.party_id
		WHERE q.rfq_id=$1 AND pu.deleted_at IS NULL ORDER BY pu.created_at`, id)
	if err != nil {
		return nil, err
	}
	if v.Purchase, err = pgx.CollectRows(rows, pgx.RowTo[map[string]any]); err != nil {
		return nil, err
	}
	return v, nil
}

func (m *Module) fetchRFQ(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	v, err := m.loadRFQ(c, q, httpx.OrgID(c), id)
	if err != nil {
		return nil, err
	}
	out := v.Row
	out["lines"], out["parties"], out["purchases"] = v.Lines, v.Parties, v.Purchase
	if perm.FromCtx(c).SeeMoney {
		out["quotes"] = v.Quotes
	} else { // who quoted and when, not the prices
		qs := make([]map[string]any, len(v.Quotes))
		for i, x := range v.Quotes {
			qs[i] = map[string]any{"id": x.ID, "party_id": x.PartyID, "party_name": x.PartyName, "quoted_on": x.QuotedOn, "valid_until": x.ValidUntil,
				"delivery_days": x.DeliveryDays, "status": x.Status, "version": x.Version, "expired": x.Expired, "complete": x.Complete}
		}
		out["quotes"] = qs
		for i := range v.Lines {
			v.Lines[i].BestUnit = nil
		}
	}
	return json.Marshal(out)
}

func (m *Module) getRFQ(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchRFQ(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

const rfqListJSON = `to_jsonb(t) - 'org_id' || jsonb_build_object(
	'lines', (SELECT count(*) FROM rfq_lines WHERE rfq_id=t.id),
	'parties', (SELECT count(*) FROM rfq_parties WHERE rfq_id=t.id),
	'quotes', (SELECT count(*) FROM quotes WHERE rfq_id=t.id AND deleted_at IS NULL),
	'request_no', (SELECT no FROM purchase_requests WHERE id=t.request_id))`

var rfqSpec = listquery.Spec{
	Filters:     map[string]listquery.Field{"status": {Column: "t.status", Type: listquery.Text}, "request_id": {Column: "t.request_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"created_at": {Column: "t.created_at", Type: listquery.Time}, "due_on": {Column: "t.due_on", Type: listquery.Time}},
	DefaultSort: "-created_at", IDColumn: "t.id",
}

func (m *Module) listRFQs(c fiber.Ctx) error {
	return m.page(c, rfqSpec, "SELECT ("+rfqListJSON+")", " FROM rfqs t", "t.org_id = $1 AND t.deleted_at IS NULL", nil)
}

// ---------------------------------------------------------------- quotes

type quoteLineIn struct {
	RFQLineID uuid.UUID `json:"rfq_line_id"`
	Price     float64   `json:"price"`
	TaxPct    float64   `json:"tax_pct"`
}

type quoteIn struct {
	ID           opt[uuid.UUID] `json:"id"`
	RFQID        uuid.UUID      `json:"rfq_id"`
	PartyID      opt[uuid.UUID] `json:"party_id"`
	QuotedOn     opt[string]    `json:"quoted_on"`
	ValidUntil   opt[string]    `json:"valid_until"`
	DeliveryDays opt[int]       `json:"delivery_days"`
	Terms        opt[string]    `json:"terms"`
	Freight      opt[float64]   `json:"freight"`
	Lines        *[]quoteLineIn `json:"lines"`
	Version      int            `json:"version"`
}

func (m *Module) checkQuote(c fiber.Ctx, in *quoteIn, rfq uuid.UUID, creating bool) (map[string]any, error) {
	org := httpx.OrgID(c)
	f, v := map[string]string{}, map[string]any{}
	if creating {
		if !in.PartyID.Set || in.PartyID.Null {
			f["party_id"] = "required"
		} else {
			ok, err := exists(c, m.d.DB, `SELECT 1 FROM parties WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.PartyID.V, org)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["party_id"] = "invalid"
			}
			v["party_id"] = in.PartyID.V
		}
		if !in.QuotedOn.Set {
			d, err := orgToday(c, m.d.DB, org)
			if err != nil {
				return nil, err
			}
			v["quoted_on"] = d
		}
	}
	if in.QuotedOn.Set {
		if in.QuotedOn.Null || !validDate(in.QuotedOn.V) {
			f["quoted_on"] = "invalid"
		}
		v["quoted_on"] = in.QuotedOn.V
	}
	dateField(f, v, "valid_until", in.ValidUntil)
	textField(f, v, "terms", in.Terms, 500)
	if in.DeliveryDays.Set {
		if in.DeliveryDays.V < 0 || in.DeliveryDays.V > 365 {
			f["delivery_days"] = "invalid"
		}
		v["delivery_days"] = in.DeliveryDays.V
	}
	if in.Freight.Set {
		if in.Freight.V < 0 || in.Freight.V > 1e12 {
			f["freight"] = "invalid"
		}
		v["freight"] = in.Freight.V
	}
	if in.Lines != nil {
		if len(*in.Lines) == 0 {
			f["lines"] = "required"
		}
		seen := map[uuid.UUID]bool{}
		for i, l := range *in.Lines {
			k := "lines." + itoa(i) + "."
			if l.Price < 0 || l.Price > 1e12 {
				f[k+"price"] = "invalid"
			}
			if l.TaxPct < 0 || l.TaxPct > 100 {
				f[k+"tax_pct"] = "invalid"
			}
			ok, err := exists(c, m.d.DB, `SELECT 1 FROM rfq_lines WHERE id=$1 AND rfq_id=$2`, l.RFQLineID, rfq)
			if err != nil {
				return nil, err
			}
			if !ok || seen[l.RFQLineID] {
				f[k+"rfq_line_id"] = "invalid"
			}
			seen[l.RFQLineID] = true
		}
	} else if creating {
		f["lines"] = "required"
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func writeQuoteLines(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, lines []quoteLineIn) error {
	if _, err := tx.Exec(ctx, `DELETE FROM quote_lines WHERE quote_id=$1`, id); err != nil {
		return err
	}
	for _, l := range lines {
		if _, err := tx.Exec(ctx, `INSERT INTO quote_lines(org_id, quote_id, rfq_line_id, price, tax_pct) VALUES ($1,$2,$3,$4,$5)`,
			org, id, l.RFQLineID, l.Price, l.TaxPct); err != nil {
			return err
		}
	}
	return nil
}

// refreshLanded rewrites the landed_total cache of every quote of the RFQ.
func (m *Module) refreshLanded(ctx context.Context, tx pgx.Tx, org, rfq uuid.UUID) error {
	v, err := m.loadRFQ(ctx, tx, org, rfq)
	if err != nil {
		return err
	}
	for _, q := range v.Quotes {
		if _, err := tx.Exec(ctx, `UPDATE quotes SET landed_total=$2 WHERE id=$1 AND landed_total IS DISTINCT FROM $2`, q.ID, q.LandedTotal); err != nil {
			return err
		}
	}
	return nil
}

func lockOpenRFQ(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	status, _, err := lockRow(c, tx, "rfqs", id)
	if err != nil {
		return err
	}
	if status != "open" {
		return httpx.Err(409, "rfq_closed", "This RFQ is awarded or cancelled")
	}
	return nil
}

func (m *Module) createQuote(c fiber.Ctx) error {
	var in quoteIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if err := lockOpenRFQ(c, tx, in.RFQID); err != nil {
		return err
	}
	v, err := m.checkQuote(c, &in, in.RFQID, true)
	if err != nil {
		return err
	}
	cols, args := []string{"org_id", "created_by", "updated_by", "rfq_id"}, []any{org, by, by, in.RFQID}
	if in.ID.Set && !in.ID.Null {
		cols, args = append(cols, "id"), append(args, in.ID.V)
	}
	id, err := insertRow(c, tx, "quotes", cols, args, v)
	var ae *httpx.APIError
	if errors.As(err, &ae) && ae.Code == "already_exists" {
		return httpx.Err(409, "quote_exists", "This supplier already has a quote on this RFQ; edit it instead")
	}
	if err != nil {
		return err
	}
	if err := writeQuoteLines(c, tx, org, id, *in.Lines); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `INSERT INTO rfq_parties(org_id, rfq_id, party_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, org, in.RFQID, in.PartyID.V); err != nil {
		return err
	}
	if err := m.refreshLanded(c, tx, org, in.RFQID); err != nil {
		return err
	}
	v["rfq_id"], v["lines"] = in.RFQID, len(*in.Lines)
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "quotes", EntityID: id, Op: "create", By: by, Diff: v}); err != nil {
		return err
	}
	return m.finishRFQ(c, tx, in.RFQID, 201)
}

func (m *Module) finishRFQ(c fiber.Ctx, tx pgx.Tx, rfq uuid.UUID, status int) error {
	j, err := m.fetchRFQ(c, tx, rfq)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, status, j)
}

// quoteRFQ returns the RFQ of a live quote in the org and the quote's status/version, locked.
func quoteRFQ(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) (rfq uuid.UUID, status string, version int, err error) {
	err = tx.QueryRow(c, `SELECT rfq_id, status, version FROM quotes WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, httpx.OrgID(c)).
		Scan(&rfq, &status, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = httpx.ErrNotFound
	}
	return
}

func (m *Module) updateQuote(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in quoteIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	rfq, status, version, err := quoteRFQ(c, tx, id)
	if err != nil {
		return err
	}
	if err := lockOpenRFQ(c, tx, rfq); err != nil {
		return err
	}
	if version != in.Version {
		j, err := m.fetchRFQ(c, tx, rfq)
		if err != nil {
			return err
		}
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": j})
	}
	if status == "awarded" {
		return httpx.Err(409, "quote_awarded", "An awarded quote cannot be changed")
	}
	in.PartyID = opt[uuid.UUID]{}
	v, err := m.checkQuote(c, &in, rfq, false)
	if err != nil {
		return err
	}
	if err := updateRow(c, tx, "quotes", id, org, by, v); err != nil {
		return err
	}
	if in.Lines != nil {
		if err := writeQuoteLines(c, tx, org, id, *in.Lines); err != nil {
			return err
		}
		v["lines"] = len(*in.Lines)
	}
	if err := m.refreshLanded(c, tx, org, rfq); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "quotes", EntityID: id, Op: "update", By: by, Diff: v}); err != nil {
		return err
	}
	return m.finishRFQ(c, tx, rfq, 200)
}

func (m *Module) deleteQuote(c fiber.Ctx) error {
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
	rfq, status, _, err := quoteRFQ(c, tx, id)
	if err != nil {
		return err
	}
	if status == "awarded" {
		return httpx.Err(409, "quote_awarded", "An awarded quote cannot be deleted")
	}
	if _, err := tx.Exec(c, `UPDATE quotes SET deleted_at=now(), updated_by=$2, version=version+1 WHERE id=$1`, id, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "quotes", EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	return m.finishRFQ(c, tx, rfq, 200)
}

// ---------------------------------------------------------------- award → purchase order

func (m *Module) awardRFQ(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		QuoteID    uuid.UUID   `json:"quote_id"`
		Lines      []uuid.UUID `json:"lines"` // rfq line ids; empty = every line the quote prices that is not yet awarded
		Reason     string      `json:"reason"`
		ExpectedOn *string     `json:"expected_on"`
		PurchaseID *uuid.UUID  `json:"purchase_id"` // client id for the new purchase (offline-safe retries)
	}
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if len([]rune(in.Reason)) > 500 {
		return validation(map[string]string{"reason": "too_long"})
	}
	if in.ExpectedOn != nil && !validDate(*in.ExpectedOn) {
		return validation(map[string]string{"expected_on": "invalid"})
	}
	a := perm.FromCtx(c)
	if !a.SeeMoney {
		return perm.ErrDenied
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if err := lockOpenRFQ(c, tx, id); err != nil {
		return err
	}
	v, err := m.loadRFQ(c, tx, org, id)
	if err != nil {
		return err
	}
	qi := slices.IndexFunc(v.Quotes, func(q quoteView) bool { return q.ID == in.QuoteID })
	if qi < 0 {
		return validation(map[string]string{"quote_id": "invalid"})
	}
	q := v.Quotes[qi]
	lineByID := map[uuid.UUID]rfqLineView{}
	for _, l := range v.Lines {
		lineByID[l.ID] = l
	}
	want := map[uuid.UUID]bool{}
	for _, l := range in.Lines {
		want[l] = true
	}
	var picked []quoteLineView
	notLowest := false
	for _, ql := range q.Lines {
		l := lineByID[ql.RFQLineID]
		if len(want) > 0 && !want[ql.RFQLineID] {
			continue
		}
		delete(want, ql.RFQLineID)
		if l.AwardedTo != nil {
			if len(in.Lines) > 0 {
				return httpx.Err(409, "line_awarded", "A line was already awarded")
			}
			continue
		}
		if !ql.Best {
			notLowest = true
		}
		picked = append(picked, ql)
	}
	if len(want) > 0 {
		return validation(map[string]string{"lines": "not_quoted"})
	}
	if len(picked) == 0 {
		return httpx.Err(409, "nothing_to_award", "Every line of this quote is already awarded")
	}
	if notLowest && len([]rune(in.Reason)) < 3 {
		return validation(map[string]string{"reason": "required"})
	}

	// the purchase: one line per awarded RFQ line at the quoted price, tax and freight share
	today, err := orgToday(c, tx, org)
	if err != nil {
		return err
	}
	notes := "RFQ " + asString(v.Row["no"])
	if in.Reason != "" {
		notes += ": " + in.Reason
	}
	cols, args := []string{"org_id", "created_by", "updated_by", "party_id", "date", "quote_id", "notes"}, []any{org, by, by, q.PartyID, today, q.ID, notes}
	if in.PurchaseID != nil {
		cols, args = append(cols, "id"), append(args, *in.PurchaseID)
	}
	pid, err := insertRow(c, tx, "purchases", cols, args, nil)
	if err != nil {
		return err
	}
	total := 0.0
	for i, ql := range picked {
		l := lineByID[ql.RFQLineID]
		price := ql.Price
		if _, err := tx.Exec(c, `INSERT INTO purchase_lines(org_id, purchase_id, item_id, qty, price, tax_pct, freight, sort) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			org, pid, l.ItemID, l.Qty, price, ql.TaxPct, ql.Freight, i); err != nil {
			return err
		}
		total += lineTotal(l.Qty, &price, ql.TaxPct) + ql.Freight
		if _, err := tx.Exec(c, `UPDATE quote_lines SET awarded=true WHERE quote_id=$1 AND rfq_line_id=$2`, q.ID, ql.RFQLineID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(c, `UPDATE purchases SET total=$2 WHERE id=$1`, pid, round2(total)); err != nil {
		return err
	}
	if err := submit(c, tx, a, pid); err != nil {
		return err
	}
	if _, err := placeOrder(c, tx, org, pid, by, in.ExpectedOn, false); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE quotes SET status='awarded', version=version+1, updated_by=$2 WHERE id=$1`, q.ID, by); err != nil {
		return err
	}
	var open int
	if err := tx.QueryRow(c, `SELECT count(*) FROM rfq_lines l WHERE l.rfq_id=$1 AND NOT EXISTS (SELECT 1 FROM quote_lines ql WHERE ql.rfq_line_id=l.id AND ql.awarded)`, id).
		Scan(&open); err != nil {
		return err
	}
	rfqDiff := map[string]any{"action": "award", "quote_id": q.ID, "purchase_id": pid, "lines": len(picked)}
	if in.Reason != "" {
		rfqDiff["reason"] = in.Reason
	}
	if open == 0 {
		if _, err := tx.Exec(c, `UPDATE rfqs SET status='awarded', version=version+1, updated_by=$2 WHERE id=$1`, id, by); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE quotes q SET status='lost', version=version+1, updated_by=$2 WHERE q.rfq_id=$1 AND q.deleted_at IS NULL
			AND q.status='received' AND NOT EXISTS (SELECT 1 FROM quote_lines ql WHERE ql.quote_id=q.id AND ql.awarded)`, id, by); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE purchase_requests SET status='ordered', version=version+1, updated_by=$2
			WHERE id=(SELECT request_id FROM rfqs WHERE id=$1) AND status IN ('open','rfq')`, id, by); err != nil {
			return err
		}
	} else if _, err := tx.Exec(c, `UPDATE rfqs SET version=version+1, updated_by=$2 WHERE id=$1`, id, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "rfqs", EntityID: id, Op: "update", By: by, Diff: rfqDiff}); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "purchases", EntityID: pid, Op: "create", By: by,
		Diff: map[string]any{"quote_id": q.ID, "lines": len(picked), "total": round2(total)}}); err != nil {
		return err
	}
	j, err := m.fetchPurchase(c, tx, pid)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, j)
}

func asString(x any) string {
	s, _ := x.(string)
	return s
}

// placeOrder turns an approved purchase into a purchase order: po_no (PO<yy>-NNNN, kept once given), ordered_on
// today, expected_on = the given date, else today + the quote's delivery days. Pending purchases are left alone
// (the approval decision orders them). Returns whether it ordered. force=true reports a wrong status as an error.
func placeOrder(ctx context.Context, tx pgx.Tx, org, id, by uuid.UUID, expected *string, force bool) (bool, error) {
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM purchases WHERE id=$1 AND org_id=$2`, id, org).Scan(&status); err != nil {
		return false, err
	}
	switch status {
	case "approved":
	case "ordered":
		if !force {
			return false, nil
		}
		if expected != nil {
			_, err := tx.Exec(ctx, `UPDATE purchases SET expected_on=$2, version=version+1, updated_by=$3 WHERE id=$1`, id, *expected, by)
			return err == nil, err
		}
		return false, nil
	case "pending":
		if force {
			return false, errPending
		}
		return false, nil
	default:
		if force {
			return false, httpx.Err(409, "not_orderable", "Only an approved purchase can be ordered")
		}
		return false, nil
	}
	_, err := tx.Exec(ctx, `UPDATE purchases p SET status='ordered', po_no=coalesce(p.po_no, doc_next_no(p.org_id, 'PO', org_today(p.org_id))),
		ordered_on=org_today(p.org_id),
		expected_on=coalesce($2::date, CASE WHEN p.quote_id IS NOT NULL THEN org_today(p.org_id) + (SELECT delivery_days FROM quotes WHERE id=p.quote_id) END),
		version=version+1, updated_by=$3 WHERE p.id=$1`, id, expected, by)
	return err == nil, err
}

func (m *Module) orderPurchase(c fiber.Ctx) error {
	var in struct {
		ExpectedOn *string `json:"expected_on"`
	}
	_ = c.Bind().Body(&in)
	if in.ExpectedOn != nil && *in.ExpectedOn == "" {
		in.ExpectedOn = nil
	}
	if in.ExpectedOn != nil && !validDate(*in.ExpectedOn) {
		return validation(map[string]string{"expected_on": "invalid"})
	}
	return m.transition(c, "order", func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error) {
		if status == "draft" || status == "rejected" {
			return nil, httpx.Err(409, "not_submitted", "Submit this purchase first")
		}
		if _, err := placeOrder(c, tx, httpx.OrgID(c), id, httpx.UserID(c), in.ExpectedOn, true); err != nil {
			return nil, err
		}
		d := map[string]any{}
		if in.ExpectedOn != nil {
			d["expected_on"] = *in.ExpectedOn
		}
		return d, nil
	})
}
