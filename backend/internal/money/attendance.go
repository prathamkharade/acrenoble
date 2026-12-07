package money

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
)

// Attendance: one row per person per day. Marking is an upsert on (person, date), so an
// offline replay or a second supervisor marking the same day updates the row instead of
// failing. PUT /attendance/day marks a whole roster in one request.

var attStatuses = []string{"present", "half", "absent", "leave", "off"}

type attIn struct {
	ID        opt[uuid.UUID] `json:"id"`
	PersonID  uuid.UUID      `json:"person_id"`
	Date      opt[string]    `json:"date"`
	Status    string         `json:"status"`
	Hours     opt[float64]   `json:"hours"`
	OvertimeH opt[float64]   `json:"overtime_h"`
	FieldID   opt[uuid.UUID] `json:"field_id"`
	Shift     opt[string]    `json:"shift"`
	Notes     opt[string]    `json:"notes"`
}

const attSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('person_name', p.name)`
const attFrom = ` FROM attendance t JOIN people p ON p.id=t.person_id`

var attSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"person_id": {Column: "t.person_id", Type: listquery.UUID}, "date": {Column: "t.date", Type: listquery.Time},
		"status": {Column: "t.status", Type: listquery.Text}, "field_id": {Column: "t.field_id", Type: listquery.UUID},
		"farm_id": {Column: "p.farm_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listAttendance(c fiber.Ctx) error {
	cond, args := "t.org_id = $1 AND t.deleted_at IS NULL", []any{}
	cond, args = assignedOnly(c, cond, args)
	sc, sargs := scopeCond(c, "attendance", len(args)+2)
	cond, args = cond+sc, append(args, sargs...)
	return m.page(c, attSpec, attSel, attFrom, cond, nil, args...)
}

// upsertAtt validates and writes one attendance row in tx and returns its id.
func (m *Module) upsertAtt(c fiber.Ctx, tx pgx.Tx, in attIn, date string) (uuid.UUID, error) {
	f := map[string]string{}
	if !slices.Contains(attStatuses, in.Status) {
		f["status"] = "invalid"
	}
	num := func(o opt[float64], key string) any {
		if o.Set && !o.Null && (o.V < 0 || o.V > 24) {
			f[key] = "invalid"
		}
		if !o.Set {
			return nil
		}
		return o.val()
	}
	hours, ot := num(in.Hours, "hours"), num(in.OvertimeH, "overtime_h")
	shift := strings.TrimSpace(in.Shift.V)
	if len([]rune(shift)) > 40 {
		f["shift"] = "too_long"
	}
	notes := strings.TrimSpace(in.Notes.V)
	if len([]rune(notes)) > 1000 {
		f["notes"] = "too_long"
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if ok, err := inOrg(c, tx, "people", in.PersonID); err != nil {
		return uuid.Nil, err
	} else if ok2, err := inScope(c, tx, "people", in.PersonID); err != nil {
		return uuid.Nil, err
	} else if !ok || !ok2 {
		f["person_id"] = "invalid"
	}
	var field any
	if in.FieldID.Set && !in.FieldID.Null {
		if ok, err := inOrg(c, tx, "fields", in.FieldID.V); err != nil {
			return uuid.Nil, err
		} else if !ok {
			f["field_id"] = "invalid"
		}
		field = in.FieldID.V
	}
	if len(f) > 0 {
		return uuid.Nil, validation(f)
	}
	id := in.ID.V
	if !in.ID.Set || in.ID.Null {
		id = uuid.Must(uuid.NewV7())
	}
	var out uuid.UUID
	var created bool
	err := tx.QueryRow(c, `INSERT INTO attendance(id, org_id, person_id, date, status, hours, overtime_h, field_id, shift, notes, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)
		ON CONFLICT (person_id, date) WHERE deleted_at IS NULL DO UPDATE SET status=EXCLUDED.status, hours=EXCLUDED.hours,
			overtime_h=EXCLUDED.overtime_h, field_id=EXCLUDED.field_id, shift=EXCLUDED.shift, notes=EXCLUDED.notes,
			updated_by=EXCLUDED.updated_by, version=attendance.version+1
		RETURNING id, (xmax = 0)`, id, org, in.PersonID, date, in.Status, hours, ot, field, shift, notes, by).Scan(&out, &created)
	if err != nil {
		return uuid.Nil, err
	}
	op := "update"
	if created {
		op = "create"
	}
	return out, history.Record(c, tx, history.Entry{OrgID: org, Entity: "attendance", EntityID: out, Op: op, By: by,
		Diff: map[string]any{"person_id": in.PersonID, "date": date, "status": in.Status, "hours": hours, "overtime_h": ot}})
}

func (m *Module) markAttendance(c fiber.Ctx) error {
	var in attIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f, v := map[string]string{}, map[string]any{}
	if err := dateField(c, m.d.DB, in.Date, true, "date", f, v); err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := m.upsertAtt(c, tx, in, v["date"].(string))
		if err != nil {
			return nil, err
		}
		return fetch(c, tx, attSel, attFrom, "t.deleted_at IS NULL", id, nil)
	})
}

// markDay: {"date": "...", "entries": [{person_id, status, hours, overtime_h, field_id, shift}]}.
func (m *Module) markDay(c fiber.Ctx) error {
	var in struct {
		Date    opt[string] `json:"date"`
		Entries []attIn     `json:"entries"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f, v := map[string]string{}, map[string]any{}
	if err := dateField(c, m.d.DB, in.Date, true, "date", f, v); err != nil {
		return err
	}
	if len(in.Entries) == 0 || len(in.Entries) > 500 {
		f["entries"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		ids := make([]uuid.UUID, 0, len(in.Entries))
		for i, e := range in.Entries {
			e.ID = opt[uuid.UUID]{} // a roster row has no client id; the (person, date) key identifies it
			id, err := m.upsertAtt(c, tx, e, v["date"].(string))
			if err != nil {
				var ae *httpx.APIError
				if errors.As(err, &ae) && ae.Fields != nil {
					for k, x := range ae.Fields {
						f["entries."+itoa(i)+"."+k] = x
					}
					return nil, validation(f)
				}
				return nil, err
			}
			ids = append(ids, id)
		}
		var j json.RawMessage
		err := tx.QueryRow(c, `SELECT jsonb_build_object('items', coalesce(jsonb_agg(`+attSel+` ORDER BY p.name), '[]'::jsonb))`+attFrom+
			` WHERE t.id = ANY($1)`, ids).Scan(&j)
		return j, err
	})
}

func (m *Module) deleteAttendance(c fiber.Ctx) error {
	return m.softDelete(c, "attendance", func(tx pgx.Tx, id uuid.UUID) error { return scoped404(c, tx, "attendance", id) })
}
