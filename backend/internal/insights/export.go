package insights

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"app/internal/platform/httpx"
	"app/internal/platform/meterkind"
	"app/internal/platform/perm"
)

// CSV export (GET /v1/export/:entity?from=YYYY-MM-DD&to=YYYY-MM-DD). Gated by "<module>.export"; money columns
// are left out without see_money; farm-limited members get only their farms' rows where the table has farm_id.
// Cells that a spreadsheet would run as a formula are prefixed with ' (CSV injection).

const exportMaxRows = 50000

type export struct {
	perm     string
	sql      string // $1 org, $2 from, $3 to; selects text columns in header order
	header   []string
	money    []string // header names hidden without see_money
	farmCol  string
	assigned bool
	byKind   bool // meter readings: perm is "<kind's module>.export" per meter kind (internal/platform/meterkind)
}

var exports = map[string]export{
	"activities": {perm: "activities.export", farmCol: "t.farm_id", assigned: true,
		header: []string{"id", "title", "type", "status", "farm", "field", "plot", "due_at", "done_at", "source"},
		sql: `SELECT t.id::text, t.title, (SELECT code FROM lookup_values WHERE id=t.type), t.status, (SELECT name FROM farms WHERE id=t.farm_id),
			coalesce((SELECT name FROM fields WHERE id=t.field_id),''), coalesce((SELECT name FROM plots WHERE id=t.plot_id),''),
			coalesce(t.due_at::text,''), coalesce(t.done_at::text,''), t.source
			FROM activities t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND coalesce(t.done_at, t.due_at, t.created_at)::date BETWEEN $2 AND $3`},
	"lots": {perm: "harvest.export", farmCol: "t.farm_id",
		header: []string{"id", "code", "date", "farm", "crop_batch", "qty", "unit", "qty_left", "status", "phi_ok"},
		sql: `SELECT t.id::text, t.code, t.date::text, (SELECT name FROM farms WHERE id=t.farm_id), coalesce((SELECT name FROM crop_batches WHERE id=t.crop_batch_id),''),
			t.qty::text, t.unit, t.qty_left::text, t.status, t.phi_ok::text
			FROM lots t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.date BETWEEN $2 AND $3`},
	"sales": {perm: "sales.export", money: []string{"subtotal", "discount", "total", "paid"},
		header: []string{"id", "date", "party", "status", "invoice_no", "subtotal", "discount", "total", "paid"},
		sql: `SELECT t.id::text, t.date::text, coalesce((SELECT name FROM parties WHERE id=t.party_id),''), t.status, t.invoice_no,
			t.subtotal::text, t.discount::text, t.total::text, t.paid::text
			FROM sales t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.date BETWEEN $2 AND $3`},
	"expenses": {perm: "expenses.export", farmCol: "t.farm_id", money: []string{"amount"},
		header: []string{"id", "date", "category", "amount", "method", "target_type", "status"},
		sql: `SELECT t.id::text, t.date::text, (SELECT code FROM lookup_values WHERE id=t.category), t.amount::text, coalesce(t.method,''),
			coalesce(t.target_type,''), t.status
			FROM expenses t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.date BETWEEN $2 AND $3`},
	// M12 livestock: the herd register (animals on the farm in the period) and the event log.
	"animals": {perm: "livestock.export", farmCol: "t.farm_id",
		header: []string{"id", "tag", "name", "species", "breed", "sex", "born_on", "group", "farm", "origin", "status", "exit_on", "dam_tag", "sire", "last_weight_kg"},
		sql: `SELECT t.id::text, t.tag, t.name, (SELECT name FROM catalog_items WHERE id=t.species_id), coalesce((SELECT name FROM catalog_items WHERE id=t.breed_id),''),
			t.sex, coalesce(t.born_on::text,''), coalesce((SELECT name FROM animal_groups WHERE id=t.group_id),''), (SELECT name FROM farms WHERE id=t.farm_id),
			t.origin, t.status, coalesce(t.exit_on::text,''), coalesce((SELECT tag FROM animals WHERE id=t.dam_id),''),
			coalesce((SELECT tag FROM animals WHERE id=t.sire_id), t.sire_text), coalesce(t.last_weight_kg::text,'')
			FROM animals t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND coalesce(t.born_on, t.created_at::date) <= $3
			AND (t.exit_on IS NULL OR t.exit_on >= $2)`},
	"animal_events": {perm: "livestock.export", farmCol: "t.farm_id",
		header: []string{"id", "date", "kind", "animal_tag", "group", "farm", "measures", "qty", "result", "notes"},
		sql: `SELECT t.id::text, t.date::text, t.kind, coalesce((SELECT tag FROM animals WHERE id=t.animal_id),''),
			coalesce((SELECT name FROM animal_groups WHERE id=t.group_id),''), (SELECT name FROM farms WHERE id=t.farm_id),
			t.measures::text, coalesce(t.qty::text,''), t.result, t.notes
			FROM animal_events t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.date BETWEEN $2 AND $3`},
	"production_records": {perm: "livestock.export", farmCol: "t.farm_id",
		header: []string{"id", "date", "session", "product", "animal_tag", "group", "farm", "qty", "unit", "rejected", "withheld", "lot", "quality", "notes"},
		sql: `SELECT t.id::text, t.date::text, t.session, t.product, coalesce((SELECT tag FROM animals WHERE id=t.animal_id),''),
			coalesce((SELECT name FROM animal_groups WHERE id=t.group_id),''), (SELECT name FROM farms WHERE id=t.farm_id),
			t.qty::text, t.unit, coalesce(t.rejected::text,''), t.withheld::text, coalesce((SELECT code FROM lots WHERE id=t.lot_id),''),
			t.quality::text, t.notes
			FROM production_records t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.date BETWEEN $2 AND $3`},
	"grazing_moves": {perm: "livestock.export", farmCol: "t.farm_id",
		header: []string{"id", "group", "farm", "place", "in_on", "out_on", "head_count", "notes"},
		sql: `SELECT t.id::text, (SELECT name FROM animal_groups WHERE id=t.group_id), (SELECT name FROM farms WHERE id=t.farm_id),
			coalesce((SELECT name FROM fields WHERE id=t.field_id), (SELECT name FROM features WHERE id=t.feature_id)),
			t.in_on::text, coalesce(t.out_on::text,''), coalesce(t.head_count::text,''), t.notes
			FROM grazing_moves t WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.in_on <= $3 AND coalesce(t.out_on, $3) >= $2`},
	"metric_facts": {perm: "reports.export", money: moneyKeys,
		header: []string{"period", "period_key", "level", "entity_id", "key", "value", "unit", "completeness", "computed_at"},
		sql: `SELECT t.period, t.period_key, t.level, t.entity_id::text, t.key, coalesce(t.value::text,''), t.unit, t.completeness::text, t.computed_at::text
			FROM metric_facts t WHERE t.org_id=$1 AND t.computed_at::date BETWEEN $2 AND $3`},
	// Data Act (Art. 4/5): the readings a farm's meters and sensors made, raw (sensor rows kept 90 days) and per day.
	"readings": {byKind: true, farmCol: "t.farm_id",
		header: []string{"id", "meter_id", "meter", "kind", "unit", "farm", "ts", "value", "source"},
		sql: `SELECT r.id::text, t.id::text, t.name, t.kind, t.unit, (SELECT name FROM farms WHERE id=t.farm_id), r.ts::text, r.value::text, r.source
			FROM readings r JOIN meters t ON t.id=r.meter_id WHERE r.org_id=$1 AND t.org_id=$1 AND r.deleted_at IS NULL AND t.deleted_at IS NULL
			AND r.ts::date BETWEEN $2 AND $3`},
	"reading_daily": {byKind: true, farmCol: "t.farm_id",
		header: []string{"meter_id", "day", "meter", "kind", "unit", "farm", "min", "max", "avg", "sum", "count", "first", "last"},
		sql: `SELECT t.id::text, d.day::text, t.name, t.kind, t.unit, (SELECT name FROM farms WHERE id=t.farm_id), d.min::text, d.max::text,
			d.avg::text, d.sum::text, d.count::text, d.first::text, d.last::text
			FROM reading_daily d JOIN meters t ON t.id=d.meter_id WHERE d.org_id=$1 AND t.org_id=$1 AND t.deleted_at IS NULL
			AND d.day BETWEEN $2 AND $3`},
}

// exportKinds: meter kinds whose module the member may export.
func exportKinds(a *perm.Access) []string {
	out := []string{}
	for k, x := range meterkind.Kinds {
		if a.Can(x.Module + ".export") {
			out = append(out, k)
		}
	}
	return out
}

func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		if _, err := strconv.ParseFloat(s, 64); err != nil { // keep negative numbers as numbers
			return "'" + s
		}
	}
	return s
}

func (m *Module) export(c fiber.Ctx) error {
	name := strings.TrimSuffix(c.Params("entity"), ".csv")
	e, ok := exports[name]
	a := perm.FromCtx(c)
	var kinds []string
	if ok && e.byKind {
		kinds = exportKinds(a)
	}
	if !ok || (e.byKind && len(kinds) == 0) || (!e.byKind && !a.Can(e.perm)) {
		return httpx.Err(404, "not_found", "Not found")
	}
	from, to := c.Query("from", "1950-01-01"), c.Query("to", "2200-12-31")
	for _, d := range []string{from, to} {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return httpx.Err(422, "validation_failed", "from/to must be YYYY-MM-DD")
		}
	}
	sql, args := e.sql, []any{httpx.OrgID(c), from, to}
	if e.farmCol != "" {
		if sc, sa := perm.ScopeSQL(a, perm.ScopeCols{Farm: e.farmCol}, 4); sc != "" {
			sql += " AND " + sc
			args = append(args, sa...)
		}
	} else if a.Scope != nil && !a.IsOwner && name != "metric_facts" {
		return httpx.Err(404, "not_found", "Not found")
	}
	if e.byKind {
		args = append(args, kinds)
		sql += fmt.Sprintf(" AND t.kind = ANY($%d)", len(args))
	}
	if e.assigned && a.Visibility == "assigned" && !a.IsOwner {
		args = append(args, a.UserID)
		sql += fmt.Sprintf(" AND t.assignee_id=$%d", len(args))
	}
	if name == "metric_facts" && !a.SeeMoney {
		args = append(args, moneyKeys)
		sql += fmt.Sprintf(" AND NOT (t.key = ANY($%d))", len(args))
	}
	rows, err := m.d.DB.Query(c, sql+fmt.Sprintf(" ORDER BY 1 LIMIT %d", exportMaxRows+1), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	hide := map[int]bool{}
	if !a.SeeMoney && name != "metric_facts" {
		for i, h := range e.header {
			for _, mk := range e.money {
				if h == mk {
					hide[i] = true
				}
			}
		}
	}
	keep := func(rec []string) []string {
		out := make([]string, 0, len(rec))
		for i, s := range rec {
			if !hide[i] {
				out = append(out, safeCell(s))
			}
		}
		return out
	}
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf") // Excel opens UTF-8 (Hindi names) correctly with a BOM
	w := csv.NewWriter(&buf)
	_ = w.Write(keep(e.header))
	n := 0
	for rows.Next() {
		if n++; n > exportMaxRows {
			return httpx.Err(422, "export_too_large", "More than 50,000 rows: choose a shorter date range")
		}
		vals, err := rows.Values()
		if err != nil {
			return err
		}
		rec := make([]string, len(vals))
		for i, v := range vals {
			if v != nil {
				rec[i] = fmt.Sprint(v)
			}
		}
		if err := w.Write(keep(rec)); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	w.Flush()
	c.Set("Content-Type", "text/csv; charset=utf-8")
	c.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.csv"`, name, time.Now().Format("20060102")))
	return c.Send(buf.Bytes())
}
