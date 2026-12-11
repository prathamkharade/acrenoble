package money

import (
	"encoding/json"
	"math"
	"slices"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Finance records (M13-B2): insurance policies and claims, subsidies, government schemes, tax dues. They are
// records with dates and amounts, not postings: money received or paid on them goes through payments. The
// nightly alerts remind 7 days before due_on / end_on (finance_due) and flag a passed due date (finance_overdue)
// while the record is applied/active/claimed.

var (
	financeKinds  = []string{"insurance", "subsidy", "scheme", "tax", "other"}
	financeStatus = []string{"applied", "active", "claimed", "received", "rejected", "expired", "closed"}
	financeMoney  = []string{"amount", "premium"}
)

type financeIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	Kind       opt[string]    `json:"kind"`
	Title      opt[string]    `json:"title"`
	ProviderID opt[uuid.UUID] `json:"provider_id"`
	RefNo      opt[string]    `json:"ref_no"`
	Amount     opt[float64]   `json:"amount"`
	Premium    opt[float64]   `json:"premium"`
	StartOn    opt[string]    `json:"start_on"`
	EndOn      opt[string]    `json:"end_on"`
	DueOn      opt[string]    `json:"due_on"`
	Status     opt[string]    `json:"status"`
	IncidentID opt[uuid.UUID] `json:"incident_id"`
	AssetID    opt[uuid.UUID] `json:"asset_id"`
	DocumentID opt[uuid.UUID] `json:"document_id"`
	Notes      opt[string]    `json:"notes"`
	DeviceTime opt[string]    `json:"device_time"`
	Version    int            `json:"version"`
}

const financeSel = `to_jsonb(t) - 'org_id' - 'search' || jsonb_build_object('provider_name', pa.name,
	'incident_title', (SELECT initcap(i.kind) || ' ' || i.date FROM incidents i WHERE i.id=t.incident_id),
	'asset_name', (SELECT a.name FROM assets a WHERE a.id=t.asset_id))`
const financeFrom = ` FROM finance_records t LEFT JOIN parties pa ON pa.id=t.provider_id`

func (m *Module) fetchFinance(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, financeSel, financeFrom, "t.deleted_at IS NULL", id, moneyPost(c, financeMoney...))
}

var financeSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"kind": {Column: "t.kind", Type: listquery.Text}, "status": {Column: "t.status", Type: listquery.Text},
		"provider_id": {Column: "t.provider_id", Type: listquery.UUID}, "due_on": {Column: "t.due_on", Type: listquery.Time},
		"incident_id": {Column: "t.incident_id", Type: listquery.UUID}},
	Sorts: map[string]listquery.Field{"updated_at": {Column: "t.updated_at", Type: listquery.Time}, "due_on": {Column: "t.due_on", Type: listquery.Time},
		"title": {Column: "t.title", Type: listquery.Text}},
	SearchColumn: "t.search",
	DefaultSort:  "-updated_at", IDColumn: "t.id",
}

func (m *Module) listFinance(c fiber.Ctx) error {
	return m.page(c, financeSpec, financeSel, financeFrom, "t.org_id = $1 AND t.deleted_at IS NULL", moneyPost(c, financeMoney...))
}

func (m *Module) getFinance(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchFinance(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) checkFinance(c fiber.Ctx, in *financeIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if in.Kind.Set || creating {
		if !in.Kind.Set || in.Kind.Null || !slices.Contains(financeKinds, in.Kind.V) {
			f["kind"] = "invalid"
		} else {
			v["kind"] = in.Kind.V
		}
	}
	if in.Status.Set {
		if in.Status.Null || !slices.Contains(financeStatus, in.Status.V) {
			f["status"] = "invalid"
		} else {
			v["status"] = in.Status.V
		}
	}
	text(in.Title, "title", 200, f, v)
	if s, ok := v["title"].(string); (creating || in.Title.Set) && (!ok || s == "") {
		f["title"] = "required"
	}
	text(in.RefNo, "ref_no", 80, f, v)
	text(in.Notes, "notes", 2000, f, v)
	for key, o := range map[string]opt[float64]{"amount": in.Amount, "premium": in.Premium} {
		if !o.Set {
			continue
		}
		if !o.Null && (o.V < 0 || o.V > 1e12 || math.IsNaN(o.V)) {
			f[key] = "invalid"
			continue
		}
		if o.Null {
			v[key] = nil
		} else {
			v[key] = r2(o.V)
		}
	}
	optDate(in.StartOn, "start_on", f, v)
	optDate(in.EndOn, "end_on", f, v)
	optDate(in.DueOn, "due_on", f, v)
	if s, ok := v["start_on"].(string); ok {
		if e, ok := v["end_on"].(string); ok && e < s {
			f["end_on"] = "before_start"
		}
	}
	for _, ref := range []struct {
		o          opt[uuid.UUID]
		key, table string
	}{{in.ProviderID, "provider_id", "parties"}, {in.IncidentID, "incident_id", "incidents"}, {in.AssetID, "asset_id", "assets"},
		{in.DocumentID, "document_id", "documents"}} {
		if !ref.o.Set {
			continue
		}
		if !ref.o.Null {
			if ok, err := inOrg(c, q, ref.table, ref.o.V); err != nil {
				return nil, err
			} else if !ok {
				f[ref.key] = "invalid"
			}
		}
		v[ref.key] = ref.o.val()
	}
	deviceTime(in.DeviceTime, v)
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func (m *Module) createFinance(c fiber.Ctx) error {
	var in financeIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	v, err := m.checkFinance(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "finance_records", in.ID, v)
		if err != nil {
			return nil, err
		}
		return m.fetchFinance(c, tx, id)
	})
}

func (m *Module) updateFinance(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in financeIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	v, err := m.checkFinance(c, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "finance_records", id)
		if err != nil {
			return nil, err
		}
		// a start/end pair split across the request and the stored row
		var bad bool
		if err := tx.QueryRow(c, `SELECT coalesce($2::date, end_on) < coalesce($3::date, start_on) FROM finance_records WHERE id=$1`,
			id, dateOr(v, "end_on", in.EndOn, "9999-12-31"), dateOr(v, "start_on", in.StartOn, "0001-01-01")).Scan(&bad); err != nil {
			return nil, err
		} else if bad {
			return nil, validation(map[string]string{"end_on": "before_start"})
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchFinance(c, q, id) }
		if err := updateRow(c, tx, "finance_records", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		return m.fetchFinance(c, tx, id)
	}))
}

func (m *Module) deleteFinance(c fiber.Ctx) error { return m.softDelete(c, "finance_records", nil) }

// dateOr is the date a request sets (cleared → open, the far end given), or nil to keep the stored one.
func dateOr(v map[string]any, key string, o opt[string], open string) any {
	switch {
	case !o.Set:
		return nil
	case o.Null:
		return open
	}
	if s, ok := v[key].(string); ok {
		return s
	}
	return nil
}
