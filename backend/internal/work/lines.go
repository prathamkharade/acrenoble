package work

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/costs"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
	"app/internal/stock"
)

// Activity lines (DATA_MODEL §Work): extra target places, inputs, labour, machine and energy/fuel/water lines.
// "+ Record" sends them with the activity (one request, so an offline record keeps its lines); later changes go
// through /v1/activity-lines/:id. Labour and machine costs are frozen when the activity is done (syncLines);
// piece-rate labour posts wage_earned to the worker ledger then, and the entry is reversed when the activity is
// reopened, deleted or the line removed.

var lineKeys = []string{"targets", "inputs", "labour", "machine", "resources"}

const maxLines = 50

// takeLines removes the line keys from an activity body (values() rejects unknown keys).
func takeLines(e *entity, in map[string]json.RawMessage) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if e.table != "activities" {
		return out
	}
	for _, k := range lineKeys {
		if raw, ok := in[k]; ok {
			out[k] = raw
			delete(in, k)
		}
	}
	return out
}

type labourIn struct {
	PersonID uuid.UUID `json:"person_id"`
	Hours    *float64  `json:"hours"`
	Units    *float64  `json:"units"`
	Amount   *float64  `json:"amount"`
}

type machineIn struct {
	AssetID    uuid.UUID `json:"asset_id"`
	Hours      *float64  `json:"hours"`
	MeterStart *float64  `json:"meter_start"`
	MeterEnd   *float64  `json:"meter_end"`
	FuelL      *float64  `json:"fuel_l"`
	AreaM2     *float64  `json:"area_covered_m2"`
}

type resourceIn struct {
	Kind string   `json:"kind"`
	Qty  float64  `json:"qty"`
	Unit string   `json:"unit"`
	Cost *float64 `json:"cost"`
}

type inputIn struct {
	ItemID uuid.UUID `json:"item_id"`
	Qty    float64   `json:"qty"`
	Unit   string    `json:"unit"` // optional; converted to the item's unit
}

func decodeList[T any](raw json.RawMessage, key string) ([]T, error) {
	var out []T
	if string(raw) == "null" {
		return nil, nil
	}
	if json.Unmarshal(raw, &out) != nil {
		return nil, validation(map[string]string{key: "invalid"})
	}
	if len(out) > maxLines {
		return nil, validation(map[string]string{key: "too_long"})
	}
	return out, nil
}

// applyLines writes the lines of an activity body. targets replace the extra places; the others are added.
func (m *Module) applyLines(c fiber.Ctx, tx pgx.Tx, org, by, id uuid.UUID, farm uuid.UUID, lines map[string]json.RawMessage) error {
	if len(lines) == 0 {
		return nil
	}
	if raw, ok := lines["targets"]; ok {
		ts, err := decodeList[map[string]json.RawMessage](raw, "targets")
		if err != nil {
			return err
		}
		if err := m.setTargets(c, tx, org, id, farm, ts); err != nil {
			return err
		}
	}
	if raw, ok := lines["inputs"]; ok {
		ins, err := decodeList[inputIn](raw, "inputs")
		if err != nil {
			return err
		}
		for i, x := range ins {
			if f, err := stock.InsertInput(c, tx, org, by, id, x.ItemID, x.Qty, x.Unit); err != nil {
				return err
			} else if f != "" {
				return validation(map[string]string{"inputs." + strconv.Itoa(i) + "." + f: "invalid"})
			}
		}
	}
	if raw, ok := lines["labour"]; ok {
		ls, err := decodeList[labourIn](raw, "labour")
		if err != nil {
			return err
		}
		for i, x := range ls {
			if err := insertLabour(c, tx, org, by, id, x, "labour."+strconv.Itoa(i)+"."); err != nil {
				return err
			}
		}
	}
	if raw, ok := lines["machine"]; ok {
		ms, err := decodeList[machineIn](raw, "machine")
		if err != nil {
			return err
		}
		for i, x := range ms {
			if err := insertMachine(c, tx, org, by, id, x, "machine."+strconv.Itoa(i)+"."); err != nil {
				return err
			}
		}
	}
	if raw, ok := lines["resources"]; ok {
		rs, err := decodeList[resourceIn](raw, "resources")
		if err != nil {
			return err
		}
		for i, x := range rs {
			if err := insertResource(c, tx, org, by, id, x, "resources."+strconv.Itoa(i)+"."); err != nil {
				return err
			}
		}
	}
	if err := touch(c, tx, id); err != nil {
		return err
	}
	return history.Record(c, tx, history.Entry{OrgID: org, Entity: "activities", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"lines": slices.Sorted(func(yield func(string) bool) {
			for k := range lines {
				if !yield(k) {
					return
				}
			}
		})}})
}

// setTargets replaces the extra places: each in the member's scope and on the activity's farm.
func (m *Module) setTargets(c fiber.Ctx, tx pgx.Tx, org, id, farm uuid.UUID, ts []map[string]json.RawMessage) error {
	if _, err := tx.Exec(c, `UPDATE activity_targets SET deleted_at=now() WHERE activity_id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org); err != nil {
		return err
	}
	var primary place
	if err := tx.QueryRow(c, `SELECT farm_id, block_id, field_id, plot_id, plant_id FROM activities WHERE id=$1`, id).
		Scan(&primary.Farm, &primary.Block, &primary.Field, &primary.Plot, &primary.Plant); err != nil {
		return err
	}
	seen := map[string]bool{key(primary): true}
	for i, t := range ts {
		p, ok, err := m.resolvePlace(c, tx, entities["activities"], t)
		var ve *httpx.APIError
		if errors.As(err, &ve) || (err == nil && !ok) {
			return validation(map[string]string{"targets." + strconv.Itoa(i): "invalid"})
		}
		if err != nil {
			return err
		}
		if *p.Farm != farm {
			return validation(map[string]string{"targets." + strconv.Itoa(i): "other_farm"})
		}
		if seen[key(p)] {
			continue
		}
		seen[key(p)] = true
		if _, err := tx.Exec(c, `INSERT INTO activity_targets(org_id, activity_id, farm_id, block_id, field_id, plot_id, plant_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, append([]any{org, id}, p.args()...)...); err != nil {
			return err
		}
	}
	return nil
}

func key(p place) string { return fmt.Sprint(p.args()...) }

func num01(v *float64, max float64) bool {
	return v == nil || (*v > 0 && *v <= max && !math.IsNaN(*v) && !math.IsInf(*v, 0))
}

func insertLabour(c fiber.Ctx, tx pgx.Tx, org, by, id uuid.UUID, x labourIn, pfx string) error {
	a := perm.FromCtx(c)
	if !a.Can("people.view") {
		return perm.ErrDenied
	}
	f := map[string]string{}
	if !num01(x.Hours, 24) {
		f[pfx+"hours"] = "invalid"
	}
	if !num01(x.Units, 1e9) {
		f[pfx+"units"] = "invalid"
	}
	if x.Amount != nil {
		if !a.SeeMoney {
			f[pfx+"amount"] = "forbidden"
		} else if *x.Amount < 0 || *x.Amount > 1e9 || math.IsNaN(*x.Amount) {
			f[pfx+"amount"] = "invalid"
		}
	}
	if x.Hours == nil && x.Units == nil && x.Amount == nil {
		f[pfx+"hours"] = "required"
	}
	var ok bool
	if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM people WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, x.PersonID, org).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		f[pfx+"person_id"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	_, err := tx.Exec(c, `INSERT INTO activity_labour(org_id, activity_id, person_id, hours, units, amount, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		org, id, x.PersonID, x.Hours, x.Units, x.Amount, by)
	return err
}

func insertMachine(c fiber.Ctx, tx pgx.Tx, org, by, id uuid.UUID, x machineIn, pfx string) error {
	if !perm.FromCtx(c).Can("assets.view") {
		return perm.ErrDenied
	}
	f := map[string]string{}
	if !num01(x.Hours, 24) {
		f[pfx+"hours"] = "invalid"
	}
	for k, v := range map[string]*float64{"meter_start": x.MeterStart, "meter_end": x.MeterEnd} {
		if v != nil && (*v < 0 || *v > 1e7 || math.IsNaN(*v)) {
			f[pfx+k] = "invalid"
		}
	}
	if x.MeterStart != nil && x.MeterEnd != nil && *x.MeterEnd < *x.MeterStart {
		f[pfx+"meter_end"] = "before_start"
	}
	if !num01(x.FuelL, 1e5) {
		f[pfx+"fuel_l"] = "invalid"
	}
	if !num01(x.AreaM2, 1e9) {
		f[pfx+"area_covered_m2"] = "invalid"
	}
	if costs.MachineHours(x.Hours, x.MeterStart, x.MeterEnd) == nil {
		f[pfx+"hours"] = "required"
	}
	var ok bool
	if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM assets WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, x.AssetID, org).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		f[pfx+"asset_id"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	_, err := tx.Exec(c, `INSERT INTO activity_machine(org_id, activity_id, asset_id, hours, meter_start, meter_end, fuel_l, area_covered_m2, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, org, id, x.AssetID, x.Hours, x.MeterStart, x.MeterEnd, x.FuelL, x.AreaM2, by)
	return err
}

// resource kinds → unit kind and the module that may record them.
var resourceKinds = map[string][2]string{"energy": {"energy", "energy"}, "fuel": {"volume", "energy"}, "water": {"volume", "water"}}

func insertResource(c fiber.Ctx, tx pgx.Tx, org, by, id uuid.UUID, x resourceIn, pfx string) error {
	a := perm.FromCtx(c)
	k, ok := resourceKinds[x.Kind]
	if !ok {
		return validation(map[string]string{pfx + "kind": "invalid"})
	}
	if !a.Can(k[1] + ".view") {
		return perm.ErrDenied
	}
	f := map[string]string{}
	if x.Qty <= 0 || x.Qty > 1e9 || math.IsNaN(x.Qty) {
		f[pfx+"qty"] = "invalid"
	}
	if x.Cost != nil {
		if !a.SeeMoney {
			f[pfx+"cost"] = "forbidden"
		} else if *x.Cost < 0 || *x.Cost > 1e9 || math.IsNaN(*x.Cost) {
			f[pfx+"cost"] = "invalid"
		}
	}
	var unitOK bool
	if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM units WHERE code=$1 AND kind=$2 AND active)`, x.Unit, k[0]).Scan(&unitOK); err != nil {
		return err
	}
	if !unitOK {
		f[pfx+"unit"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	_, err := tx.Exec(c, `INSERT INTO activity_resources(org_id, activity_id, kind, qty, unit, cost, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		org, id, x.Kind, x.Qty, x.Unit, x.Cost, by)
	return err
}

// syncLines freezes labour/machine costs and posts piece-rate wages when the activity is done; when it is not
// (reopened, cancelled) or undo is set (deleted), it reverses the wages and clears the costs.
func syncLines(ctx context.Context, tx pgx.Tx, org, by, id uuid.UUID, undo bool) error {
	var status string
	var doneOn *string
	err := tx.QueryRow(ctx, `SELECT a.status, to_char((a.done_at AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM activities a JOIN orgs o ON o.id=a.org_id JOIN countries co ON co.code=o.country_code
		WHERE a.id=$1 AND a.org_id=$2`, id, org).Scan(&status, &doneOn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if undo || status != "done" || doneOn == nil {
		rows, err := tx.Query(ctx, `SELECT ledger_id FROM activity_labour WHERE activity_id=$1 AND org_id=$2 AND ledger_id IS NOT NULL FOR UPDATE`, id, org)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, l := range ids {
			if err := reverseWage(ctx, tx, org, by, l); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE activity_labour SET cost=NULL, ledger_id=NULL WHERE activity_id=$1 AND org_id=$2`, id, org); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE activity_machine SET cost=NULL WHERE activity_id=$1 AND org_id=$2`, id, org)
		return err
	}
	set, err := costs.Load(ctx, tx, org)
	if err != nil {
		return err
	}
	// labour
	type lab struct {
		id, person                 uuid.UUID
		wage                       string
		rate, hours, units, amount *float64
	}
	rows, err := tx.Query(ctx, `SELECT l.id, l.person_id, coalesce(p.wage_type,''), p.wage_rate, l.hours, l.units, l.amount
		FROM activity_labour l JOIN people p ON p.id=l.person_id
		WHERE l.activity_id=$1 AND l.org_id=$2 AND l.deleted_at IS NULL AND l.cost IS NULL AND l.ledger_id IS NULL FOR UPDATE OF l`, id, org)
	if err != nil {
		return err
	}
	labs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (lab, error) {
		var x lab
		return x, r.Scan(&x.id, &x.person, &x.wage, &x.rate, &x.hours, &x.units, &x.amount)
	})
	if err != nil {
		return err
	}
	for _, x := range labs {
		cost, ledger := costs.Labour(x.wage, x.rate, x.hours, x.units, x.amount)
		var lid *uuid.UUID
		if ledger && cost != nil && *cost > 0 {
			var l uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO worker_ledger(org_id, person_id, date, kind, amount, effect, ref, source, activity_id, created_by, updated_by)
				VALUES ($1,$2,$3,'wage_earned',$4,-$4::numeric,'activity','calculated',$5,$6,$6) RETURNING id`,
				org, x.person, *doneOn, *cost, id, by).Scan(&l); err != nil {
				return err
			}
			lid = &l
		}
		if _, err := tx.Exec(ctx, `UPDATE activity_labour SET cost=$2, ledger_id=$3 WHERE id=$1`, x.id, cost, lid); err != nil {
			return err
		}
	}
	// machine
	type mac struct {
		id, asset                              uuid.UUID
		hours, start, end, fuel, rate, c, life *float64
	}
	rows, err = tx.Query(ctx, `SELECT m.id, m.asset_id, m.hours, m.meter_start, m.meter_end, m.fuel_l, a.hourly_rate, a.cost, a.useful_life_y
		FROM activity_machine m JOIN assets a ON a.id=m.asset_id
		WHERE m.activity_id=$1 AND m.org_id=$2 AND m.deleted_at IS NULL AND m.cost IS NULL FOR UPDATE OF m`, id, org)
	if err != nil {
		return err
	}
	macs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (mac, error) {
		var x mac
		return x, r.Scan(&x.id, &x.asset, &x.hours, &x.start, &x.end, &x.fuel, &x.rate, &x.c, &x.life)
	})
	if err != nil {
		return err
	}
	for _, x := range macs {
		cost := costs.Machine(set, costs.MachineHours(x.hours, x.start, x.end), x.rate, x.c, x.life, x.fuel)
		if _, err := tx.Exec(ctx, `UPDATE activity_machine SET cost=$2 WHERE id=$1`, x.id, cost); err != nil {
			return err
		}
		if x.end != nil {
			if _, err := tx.Exec(ctx, `UPDATE assets SET hour_meter=greatest(hour_meter, $2), version=version+1 WHERE id=$1 AND hour_meter < $2`,
				x.asset, *x.end); err != nil {
				return err
			}
		}
	}
	return nil
}

// reverseWage appends an adjustment cancelling a posted wage_earned entry (the ledger is append-only).
func reverseWage(ctx context.Context, tx pgx.Tx, org, by, ledger uuid.UUID) error {
	var rev uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO worker_ledger(org_id, person_id, date, kind, amount, effect, ref, source, reverses, activity_id, created_by, updated_by)
		SELECT w.org_id, w.person_id, (now() AT TIME ZONE co.timezone)::date, 'adjustment', -w.effect, -w.effect, 'activity reopened', 'calculated',
			w.id, w.activity_id, $3, $3
		FROM worker_ledger w JOIN orgs o ON o.id=w.org_id JOIN countries co ON co.code=o.country_code
		WHERE w.id=$1 AND w.org_id=$2 AND w.reversed_by IS NULL RETURNING id`, ledger, org, by).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // already reversed by hand
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE worker_ledger SET reversed_by=$2, version=version+1 WHERE id=$1`, ledger, rev)
	return err
}

// ---------------------------------------------------------------- /v1/activity-lines/:id

func (m *Module) linesJSON(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+linesExpr(perm.FromCtx(c), "$1::uuid", "$2::uuid"), id, httpx.OrgID(c)).Scan(&j)
	return j, err
}

// linesExpr is the {targets, labour, machine, resources} object of activity id in org (SQL expressions), with
// money and people's names hidden as the caller's access says. Used by GET /v1/activity-lines and /v1/work-sync.
func linesExpr(a *perm.Access, id, org string) string {
	money := func(cols ...string) string {
		if a.SeeMoney {
			return ""
		}
		s := ""
		for _, c := range cols {
			s += " - '" + c + "'"
		}
		return s
	}
	person := "NULL"
	if a.Can("people.view") {
		person = "p.name"
	}
	return `jsonb_build_object(
		'targets', coalesce((SELECT jsonb_agg(jsonb_build_object('farm_id', x.farm_id, 'block_id', x.block_id, 'field_id', x.field_id,
			'plot_id', x.plot_id, 'plant_id', x.plant_id) ORDER BY x.created_at) FROM activity_targets x
			WHERE x.activity_id=` + id + ` AND x.org_id=` + org + ` AND x.deleted_at IS NULL), '[]'),
		'labour', coalesce((SELECT jsonb_agg((to_jsonb(l) - 'org_id' - 'deleted_at'` + money("amount", "cost") + `) || jsonb_build_object('person_name', ` + person + `) ORDER BY l.created_at)
			FROM activity_labour l JOIN people p ON p.id=l.person_id WHERE l.activity_id=` + id + ` AND l.org_id=` + org + ` AND l.deleted_at IS NULL), '[]'),
		'machine', coalesce((SELECT jsonb_agg((to_jsonb(x) - 'org_id' - 'deleted_at'` + money("cost") + `) || jsonb_build_object('asset_name', s.name) ORDER BY x.created_at)
			FROM activity_machine x JOIN assets s ON s.id=x.asset_id WHERE x.activity_id=` + id + ` AND x.org_id=` + org + ` AND x.deleted_at IS NULL), '[]'),
		'resources', coalesce((SELECT jsonb_agg((to_jsonb(r) - 'org_id' - 'deleted_at'` + money("cost") + `) ORDER BY r.created_at)
			FROM activity_resources r WHERE r.activity_id=` + id + ` AND r.org_id=` + org + ` AND r.deleted_at IS NULL), '[]'))`
}

func (m *Module) getLines(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	if _, err := m.fetch(c, m.d.DB, entities["activities"], id, true); err != nil {
		return err
	}
	j, err := m.linesJSON(c, m.d.DB, id)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

// lineTables are the line kinds POST/DELETE /activity-lines/:id/:kind accept.
var lineTables = map[string]string{"labour": "activity_labour", "machine": "activity_machine", "resources": "activity_resources"}

func (m *Module) addLine(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	kind := c.Params("kind")
	if _, ok := lineTables[kind]; !ok && kind != "targets" {
		return httpx.ErrNotFound
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := m.fetch(c, tx, entities["activities"], id, false); err != nil {
		return err
	}
	body := json.RawMessage(c.Body())
	if kind != "targets" { // one line object → a list of one
		body = json.RawMessage("[" + string(body) + "]")
	}
	var farm uuid.UUID
	if err := tx.QueryRow(c, `SELECT farm_id FROM activities WHERE id=$1`, id).Scan(&farm); err != nil {
		return err
	}
	if err := m.applyLines(c, tx, org, by, id, farm, map[string]json.RawMessage{kind: body}); err != nil {
		return err
	}
	if err := syncLines(c, tx, org, by, id, false); err != nil {
		return err
	}
	j, err := m.linesJSON(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	c.Status(201).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

func (m *Module) deleteLine(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	table, ok := lineTables[c.Params("kind")]
	line, perr := uuid.Parse(c.Params("line"))
	if !ok || perr != nil {
		return httpx.ErrNotFound
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := m.fetch(c, tx, entities["activities"], id, false); err != nil {
		return err
	}
	if table == "activity_labour" {
		var lid *uuid.UUID
		err := tx.QueryRow(c, `SELECT ledger_id FROM activity_labour WHERE id=$1 AND activity_id=$2 AND org_id=$3 AND deleted_at IS NULL FOR UPDATE`,
			line, id, org).Scan(&lid)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNotFound
		}
		if err != nil {
			return err
		}
		if lid != nil {
			if err := reverseWage(c, tx, org, by, *lid); err != nil {
				return err
			}
		}
	}
	tag, err := tx.Exec(c, `UPDATE `+table+` SET deleted_at=now() WHERE id=$1 AND activity_id=$2 AND org_id=$3 AND deleted_at IS NULL`, line, id, org)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	if err := touch(c, tx, id); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "activities", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"line_removed": c.Params("kind")}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

// touch bumps an activity's updated_at (not its version) after its lines changed, so /v1/work-sync sends it again.
func touch(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(c, `UPDATE activities SET updated_at=now() WHERE id=$1`, id)
	return err
}
