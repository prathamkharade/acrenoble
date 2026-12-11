package money

import (
	"encoding/json"
	"math"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Electricity bills (M13-B6): one bill of the power company for an electricity meter and a period. Units metered
// are what the meter's readings say for the period (meter_use, computed on read); mismatch = |billed − metered| >
// 5 % of metered. A bill posts Dr Electricity / Cr payables of the provider (ledger_sync_utility_bills); without
// a provider it counts as paid in cash at once. Outgoing payments to the provider allocate to bills (bill_id) and
// raise paid; paid in full → status paid. A bill with payments cannot be deleted or have its provider changed.
// Amounts need see_money (to read and to write).

var billMoney = []string{"fixed", "energy", "tax", "export_credit", "total", "paid", "tariff", "export_rate"}

type billIn struct {
	ID           opt[uuid.UUID] `json:"id"`
	MeterID      opt[uuid.UUID] `json:"meter_id"`
	ProviderID   opt[uuid.UUID] `json:"provider_id"`
	ConsumerNo   opt[string]    `json:"consumer_no"`
	PeriodFrom   opt[string]    `json:"period_from"`
	PeriodTo     opt[string]    `json:"period_to"`
	UnitsBilled  opt[float64]   `json:"units_billed"`
	Fixed        opt[float64]   `json:"fixed"`
	Energy       opt[float64]   `json:"energy"`
	Tax          opt[float64]   `json:"tax"`
	ExportKWh    opt[float64]   `json:"export_kwh"`
	ExportCredit opt[float64]   `json:"export_credit"`
	Total        opt[float64]   `json:"total"`
	DueOn        opt[string]    `json:"due_on"`
	DocumentID   opt[uuid.UUID] `json:"document_id"`
	Notes        opt[string]    `json:"notes"`
	DeviceTime   opt[string]    `json:"device_time"`
	Version      int            `json:"version"`
}

// billSel adds the metered units, the gap, the effective tariff (energy charge / units billed) and the export rate.
const billSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('provider_name', pa.name, 'meter_name', mt.name, 'farm_name', f.name,
	'units_metered', u.metered, 'tariff', CASE WHEN t.units_billed > 0 AND t.energy > 0 THEN round(t.energy / t.units_billed, 4) END,
	'export_rate', CASE WHEN t.export_kwh > 0 AND t.export_credit > 0 THEN round(t.export_credit / t.export_kwh, 4) END,
	'mismatch_pct', CASE WHEN u.metered > 0 AND t.units_billed IS NOT NULL THEN round((t.units_billed - u.metered) / u.metered * 100, 1) END,
	'mismatch', CASE WHEN u.metered > 0 AND t.units_billed IS NOT NULL THEN abs(t.units_billed - u.metered) / u.metered * 100 > 5 END)` // RULES §17: > 5 % flags the bill
const billFrom = ` FROM utility_bills t JOIN meters mt ON mt.id=t.meter_id JOIN farms f ON f.id=t.farm_id
	LEFT JOIN parties pa ON pa.id=t.provider_id
	LEFT JOIN LATERAL (SELECT round(meter_use(t.meter_id, t.period_from, t.period_to), 2) AS metered) u ON true`

func (m *Module) fetchBill(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	sc, args := farmScope(c, "t.farm_id", 3)
	if sc != "" {
		if ok, err := exists(c, q, `SELECT 1 FROM utility_bills t WHERE t.id=$1 AND t.org_id=$2`+sc, append([]any{id, httpx.OrgID(c)}, args...)...); err != nil {
			return nil, err
		} else if !ok {
			return nil, httpx.ErrNotFound
		}
	}
	return fetch(c, q, billSel, billFrom, "t.deleted_at IS NULL", id, moneyPost(c, billMoney...))
}

var billSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"meter_id": {Column: "t.meter_id", Type: listquery.UUID}, "farm_id": {Column: "t.farm_id", Type: listquery.UUID},
		"provider_id": {Column: "t.provider_id", Type: listquery.UUID}, "status": {Column: "t.status", Type: listquery.Text},
		"period_to": {Column: "t.period_to", Type: listquery.Time}, "due_on": {Column: "t.due_on", Type: listquery.Time}},
	Sorts: map[string]listquery.Field{"period_to": {Column: "t.period_to", Type: listquery.Time}, "due_on": {Column: "t.due_on", Type: listquery.Time},
		"updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-period_to", IDColumn: "t.id",
}

func (m *Module) listBills(c fiber.Ctx) error {
	sc, args := farmScope(c, "t.farm_id", 2)
	return m.page(c, billSpec, billSel, billFrom, "t.org_id = $1 AND t.deleted_at IS NULL"+sc, moneyPost(c, billMoney...), args...)
}

func (m *Module) getBill(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchBill(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func amountOpt(o opt[float64], key string, max float64, nullable bool, f map[string]string, v map[string]any) {
	if !o.Set {
		return
	}
	if o.Null {
		if !nullable {
			f[key] = "required"
			return
		}
		v[key] = nil
		return
	}
	if o.V < 0 || o.V > max || math.IsNaN(o.V) || math.IsInf(o.V, 0) {
		f[key] = "invalid"
		return
	}
	v[key] = r2(o.V)
}

func (m *Module) checkBill(c fiber.Ctx, in *billIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if creating && (!in.MeterID.Set || in.MeterID.Null) {
		f["meter_id"] = "required"
	} else if in.MeterID.Set {
		if in.MeterID.Null {
			f["meter_id"] = "required"
		} else {
			var farm uuid.UUID
			sc, args := farmScope(c, "farm_id", 3)
			err := q.QueryRow(c, `SELECT farm_id FROM meters WHERE id=$1 AND org_id=$2 AND kind='electricity' AND deleted_at IS NULL`+sc,
				append([]any{in.MeterID.V, httpx.OrgID(c)}, args...)...).Scan(&farm)
			if err == pgx.ErrNoRows {
				f["meter_id"] = "invalid"
			} else if err != nil {
				return nil, err
			} else {
				v["meter_id"], v["farm_id"] = in.MeterID.V, farm
			}
		}
	}
	for _, d := range []struct {
		o   opt[string]
		key string
	}{{in.PeriodFrom, "period_from"}, {in.PeriodTo, "period_to"}} {
		if creating && (!d.o.Set || d.o.Null) {
			f[d.key] = "required"
			continue
		}
		if d.o.Set && d.o.Null {
			f[d.key] = "required"
			continue
		}
		optDate(d.o, d.key, f, v)
	}
	if s, ok := v["period_from"].(string); ok {
		if e, ok := v["period_to"].(string); ok && e < s {
			f["period_to"] = "before_start"
		}
	}
	optDate(in.DueOn, "due_on", f, v)
	text(in.ConsumerNo, "consumer_no", 40, f, v)
	text(in.Notes, "notes", 2000, f, v)
	amountOpt(in.UnitsBilled, "units_billed", 1e9, true, f, v)
	amountOpt(in.ExportKWh, "export_kwh", 1e9, true, f, v)
	for key, o := range map[string]opt[float64]{"fixed": in.Fixed, "energy": in.Energy, "tax": in.Tax, "export_credit": in.ExportCredit} {
		amountOpt(o, key, 1e12, false, f, v)
	}
	if creating && (!in.Total.Set || in.Total.Null) {
		f["total"] = "required"
	} else {
		amountOpt(in.Total, "total", 1e12, false, f, v)
	}
	for _, ref := range []struct {
		o          opt[uuid.UUID]
		key, table string
	}{{in.ProviderID, "provider_id", "parties"}, {in.DocumentID, "document_id", "documents"}} {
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

// billAfter re-checks the stored row (period order, paid not above total) and settles paid/status: no provider =
// paid in cash at once; otherwise paid comes from payment allocations.
func billAfter(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	var bad string
	if err := tx.QueryRow(c, `SELECT CASE WHEN period_to < period_from THEN 'period_to'
			WHEN provider_id IS NOT NULL AND paid > total + 0.005 THEN 'total' ELSE '' END FROM utility_bills WHERE id=$1`, id).Scan(&bad); err != nil {
		return err
	}
	switch bad {
	case "period_to":
		return validation(map[string]string{"period_to": "before_start"})
	case "total":
		return validation(map[string]string{"total": "below_paid"})
	}
	_, err := tx.Exec(c, `UPDATE utility_bills SET paid = CASE WHEN provider_id IS NULL THEN total ELSE paid END,
		status = CASE WHEN provider_id IS NULL OR paid >= total - 0.005 THEN 'paid' ELSE 'unpaid' END WHERE id=$1`, id)
	return err
}

func (m *Module) createBill(c fiber.Ctx) error {
	var in billIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	v, err := m.checkBill(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "utility_bills", in.ID, v)
		if err != nil {
			return nil, err
		}
		if err := billAfter(c, tx, id); err != nil {
			return nil, err
		}
		return m.fetchBill(c, tx, id)
	})
}

func (m *Module) updateBill(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in billIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	v, err := m.checkBill(c, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		if _, err := m.fetchBill(c, tx, id); err != nil { // scope
			return nil, err
		}
		cur, err := lock(c, tx, "utility_bills", id)
		if err != nil {
			return nil, err
		}
		if in.ProviderID.Set {
			var paid float64
			var prov *uuid.UUID
			if err := tx.QueryRow(c, `SELECT paid, provider_id FROM utility_bills WHERE id=$1`, id).Scan(&paid, &prov); err != nil {
				return nil, err
			}
			same := (prov == nil && in.ProviderID.Null) || (prov != nil && !in.ProviderID.Null && *prov == in.ProviderID.V)
			if prov != nil && paid > 0 && !same {
				return nil, httpx.Err(409, "has_payments", "Payments are allocated to this bill; take them back first")
			}
			if prov == nil && !same {
				v["paid"] = 0 // was settled in cash at once; now owed to the provider
			}
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchBill(c, q, id) }
		if err := updateRow(c, tx, "utility_bills", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		if err := billAfter(c, tx, id); err != nil {
			return nil, err
		}
		return m.fetchBill(c, tx, id)
	}))
}

func (m *Module) deleteBill(c fiber.Ctx) error {
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	return m.softDelete(c, "utility_bills", func(tx pgx.Tx, id uuid.UUID) error {
		if _, err := m.fetchBill(c, tx, id); err != nil {
			return err
		}
		if ok, err := exists(c, tx, `SELECT 1 FROM utility_bills WHERE id=$1 AND provider_id IS NOT NULL AND paid > 0`, id); err != nil {
			return err
		} else if ok {
			return httpx.Err(409, "has_payments", "Payments are allocated to this bill; take them back first")
		}
		return nil
	})
}
