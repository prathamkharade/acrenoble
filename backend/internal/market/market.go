// Package market holds mandi (market) prices (M13-B6, RULES §17 Market prices): min/max/modal price of a crop at a
// market on a day, in a unit (Agmarknet quotes ₹ per quintal). Org rows (typed or imported from CSV) are private to
// the org; api rows (the data.gov.in Agmarknet job) have no org and every farm sees them. The sale form asks for a
// hint: the latest modal price of the lot's crop on or up to 7 days before the sale date, converted to the sale
// unit. Weather-damage estimates (money/impacts.go) read the same table.
package market

import (
	"context"
	"encoding/json"
	"errors"
	"math"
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
	"app/internal/platform/refs"
)

func init() {
	refs.Declare(refs.Catalog, refs.Column{Table: "market_prices", Column: "crop_id"})
}

type Module struct{ d *kit.Deps }

// Register mounts /market-prices. group(prefix) must return a router that already runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/market-prices")
	r.Get("/", perm.Require("market.view"), m.list)
	r.Get("/hint", perm.Require("market.view"), m.hint)
	r.Post("/", perm.Require("market.create"), m.create)
	r.Post("/import", perm.Require("market.create"), m.importCSV)
	r.Get("/:id", perm.Require("market.view"), m.get)
	r.Patch("/:id", perm.Require("market.edit"), m.update)
	r.Delete("/:id", perm.Require("market.delete"), m.remove)
}

// visible: the org's own rows and the shared (api) rows.
const visible = `(t.org_id = $1 OR t.org_id IS NULL) AND t.deleted_at IS NULL`

const sel = `to_jsonb(t) - 'org_id' || jsonb_build_object('crop_name', ci.name, 'shared', t.org_id IS NULL)`
const from = ` FROM market_prices t JOIN catalog_items ci ON ci.id = t.crop_id`

var spec = listquery.Spec{
	Filters: map[string]listquery.Field{"crop_id": {Column: "t.crop_id", Type: listquery.UUID}, "market": {Column: "t.market", Type: listquery.Text},
		"date": {Column: "t.date", Type: listquery.Time}, "source": {Column: "t.source", Type: listquery.Text},
		"state": {Column: "t.state", Type: listquery.Text}},
	Sorts: map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "market": {Column: "t.market", Type: listquery.Text}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func validation(f map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Some fields are invalid", Fields: f}
}

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return uuid.Nil, httpx.ErrNotFound
	}
	return id, nil
}

func (m *Module) list(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, spec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	type row struct {
		J    json.RawMessage
		Sort any
		ID   uuid.UUID
	}
	sql, args := q.SQL("SELECT ("+sel+"), "+q.SortColumn()+", t.id"+from, visible, httpx.OrgID(c))
	rows, err := m.d.DB.Query(c, sql, args...)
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
		out.Items[i] = x.J
	}
	return c.JSON(out)
}

func fetch(ctx context.Context, q db.Querier, org, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(ctx, `SELECT (`+sel+`)`+from+` WHERE t.id = $2 AND `+visible, org, id).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return j, err
}

func (m *Module) get(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	j, err := fetch(c, m.d.DB, httpx.OrgID(c), id)
	if err != nil {
		return err
	}
	return c.Status(200).Type("json").Send(j)
}

// priceIn is one price row. PATCH sends the whole row again (with version).
type priceIn struct {
	ID         *uuid.UUID `json:"id"`
	CropID     *uuid.UUID `json:"crop_id"`
	Variety    string     `json:"variety"`
	Grade      string     `json:"grade"`
	Market     string     `json:"market"`
	State      string     `json:"state"`
	Date       string     `json:"date"`
	Min        *float64   `json:"min"`
	Max        *float64   `json:"max"`
	Modal      *float64   `json:"modal"`
	Unit       string     `json:"unit"`
	DeviceTime *string    `json:"device_time"`
	Version    int        `json:"version"`
}

func badNum(x *float64) bool {
	return x != nil && (*x < 0 || *x > 1e9 || math.IsNaN(*x) || math.IsInf(*x, 0))
}

func r2p(x *float64) any {
	if x == nil {
		return nil
	}
	return math.Round(*x*100) / 100
}

// check validates a row; the crop must be a catalogue crop the org can use, the unit a weight or count unit.
func check(ctx context.Context, q db.Querier, org uuid.UUID, in *priceIn) (map[string]string, error) {
	f := map[string]string{}
	in.Market, in.Variety, in.Grade, in.State = strings.TrimSpace(in.Market), strings.TrimSpace(in.Variety),
		strings.TrimSpace(in.Grade), strings.TrimSpace(in.State)
	if in.CropID == nil {
		f["crop_id"] = "required"
	} else {
		var ok bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM catalog_items WHERE id=$1 AND kind='crop' AND merged_into IS NULL
			AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending'))))`, *in.CropID, org).Scan(&ok); err != nil {
			return nil, err
		} else if !ok {
			f["crop_id"] = "invalid"
		}
	}
	switch n := len([]rune(in.Market)); {
	case n == 0:
		f["market"] = "required"
	case n > 120:
		f["market"] = "too_long"
	}
	if len([]rune(in.Variety)) > 80 {
		f["variety"] = "too_long"
	}
	if len([]rune(in.Grade)) > 40 {
		f["grade"] = "too_long"
	}
	if len([]rune(in.State)) > 80 {
		f["state"] = "too_long"
	}
	if _, err := time.Parse("2006-01-02", in.Date); err != nil {
		f["date"] = "invalid"
	}
	switch {
	case in.Modal == nil:
		f["modal"] = "required"
	case badNum(in.Modal):
		f["modal"] = "invalid"
	}
	if badNum(in.Min) || (in.Min != nil && in.Modal != nil && *in.Min > *in.Modal) {
		f["min"] = "invalid"
	}
	if badNum(in.Max) || (in.Max != nil && in.Modal != nil && *in.Max < *in.Modal) {
		f["max"] = "invalid"
	}
	if in.Unit == "" {
		in.Unit = "quintal"
	}
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM units WHERE code=$1 AND active AND kind IN ('weight','count'))`, in.Unit).Scan(&ok); err != nil {
		return nil, err
	} else if !ok {
		f["unit"] = "invalid"
	}
	return f, nil
}

func (in *priceIn) values() map[string]any {
	return map[string]any{"crop_id": *in.CropID, "variety": in.Variety, "grade": in.Grade, "market": in.Market, "state": in.State,
		"date": in.Date, "min": r2p(in.Min), "max": r2p(in.Max), "modal": r2p(in.Modal), "unit": in.Unit}
}

func (m *Module) create(c fiber.Ctx) error {
	var in priceIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f, err := check(c, m.d.DB, org, &in)
	if err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if in.ID != nil { // offline retry: the same id again returns the row
		if j, err := fetch(c, tx, org, *in.ID); err == nil {
			return c.Status(201).Type("json").Send(j)
		}
	}
	id := uuid.Must(uuid.NewV7())
	if in.ID != nil {
		id = *in.ID
	}
	v := in.values()
	err = tx.QueryRow(c, `INSERT INTO market_prices(id, org_id, crop_id, variety, grade, market, state, date, min, max, modal, unit, source,
			device_time, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'manual',$13,$14,$14) RETURNING id`,
		id, org, v["crop_id"], v["variety"], v["grade"], v["market"], v["state"], v["date"], v["min"], v["max"], v["modal"], v["unit"],
		in.DeviceTime, by).Scan(&id)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return httpx.Err(409, "already_exists", "A price for this crop, market and day already exists")
	}
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "market_prices", EntityID: id, Op: "create", By: by, Diff: v}); err != nil {
		return err
	}
	j, err := fetch(c, tx, org, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(201).Type("json").Send(j)
}

// own locks one of the org's own rows (shared rows are read-only: 404 like another org's id).
func own(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) (int, error) {
	var version int
	err := tx.QueryRow(c, `SELECT version FROM market_prices WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, httpx.OrgID(c)).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, httpx.ErrNotFound
	}
	return version, err
}

func (m *Module) update(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in priceIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f, err := check(c, m.d.DB, org, &in)
	if err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	cur, err := own(c, tx, id)
	if err != nil {
		return err
	}
	if cur != in.Version {
		j, err := fetch(c, tx, org, id)
		if err != nil {
			return err
		}
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": j})
	}
	v := in.values()
	_, err = tx.Exec(c, `UPDATE market_prices SET crop_id=$3, variety=$4, grade=$5, market=$6, state=$7, date=$8, min=$9, max=$10, modal=$11,
		unit=$12, version=version+1, updated_by=$13 WHERE id=$1 AND org_id=$2`,
		id, org, v["crop_id"], v["variety"], v["grade"], v["market"], v["state"], v["date"], v["min"], v["max"], v["modal"], v["unit"], by)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return httpx.Err(409, "already_exists", "A price for this crop, market and day already exists")
	}
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "market_prices", EntityID: id, Op: "update", By: by, Diff: v}); err != nil {
		return err
	}
	j, err := fetch(c, tx, org, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(200).Type("json").Send(j)
}

func (m *Module) remove(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := own(c, tx, id); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE market_prices SET deleted_at=now(), version=version+1, updated_by=$3 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "market_prices", EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

// Hint is the price the sale form shows (and weather damage uses): the latest modal price of the crop on or up to
// `days` days before the date, the org's own row first on the same day, per `unit` (same unit kind).
type Hint struct {
	Modal   float64  `json:"modal"`
	Min     *float64 `json:"min"`
	Max     *float64 `json:"max"`
	Unit    string   `json:"unit"`
	PerUnit *float64 `json:"per_unit"` // modal converted to the asked unit (nil when the kinds differ)
	Market  string   `json:"market"`
	Date    string   `json:"date"`
	Source  string   `json:"source"`
	Shared  bool     `json:"shared"`
}

// Latest finds the hint; nil when there is no price in the window.
func Latest(ctx context.Context, q db.Querier, org, crop uuid.UUID, on string, days int, unit string) (*Hint, error) {
	var h Hint
	var date time.Time
	err := q.QueryRow(ctx, `SELECT t.modal::float8, t.min::float8, t.max::float8, t.unit, t.market, t.date, t.source, t.org_id IS NULL,
			CASE WHEN au.kind = pu.kind THEN round(t.modal / pu.to_base * au.to_base, 2)::float8 END
		FROM market_prices t JOIN units pu ON pu.code = t.unit LEFT JOIN units au ON au.code = $5
		WHERE (t.org_id = $1 OR t.org_id IS NULL) AND t.deleted_at IS NULL AND t.crop_id = $2
		  AND t.date BETWEEN $3::date - $4::int AND $3::date
		ORDER BY t.date DESC, t.org_id IS NULL, t.updated_at DESC LIMIT 1`, org, crop, on, days, unit).
		Scan(&h.Modal, &h.Min, &h.Max, &h.Unit, &h.Market, &date, &h.Source, &h.Shared, &h.PerUnit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	h.Date = date.Format("2006-01-02")
	return &h, nil
}

// hint: GET /market-prices/hint?crop_id=&date=&unit= → {hint: Hint|null}.
func (m *Module) hint(c fiber.Ctx) error {
	crop, err := uuid.Parse(c.Query("crop_id"))
	if err != nil {
		return validation(map[string]string{"crop_id": "required"})
	}
	org := httpx.OrgID(c)
	on := c.Query("date")
	if on == "" {
		if err := m.d.DB.QueryRow(c, `SELECT org_today($1)::text`, org).Scan(&on); err != nil {
			return err
		}
	} else if _, err := time.Parse("2006-01-02", on); err != nil {
		return validation(map[string]string{"date": "invalid"})
	}
	h, err := Latest(c, m.d.DB, org, crop, on, 7, c.Query("unit", "kg"))
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"hint": h})
}
