package money

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/costs"
	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Weather damage (M13-B5, RULES §17): an incident's impacts — what it hit (field, plot, crop batch, animal group,
// asset, feature), how much (area % and/or qty lost) and the estimated loss. The loss is typed, or else qty lost ×
// the crop's market modal price (latest in the 30 days up to the incident's last day; est_source 'market', B6), or
// else its latest sale price (lots of that crop sold in the year before the incident; est_source 'sales'); no
// price → left empty with a reason. Impacts on a crop batch, or on a field/plot it grew on at the incident's date,
// feed the batch's weather_loss metric. The list for one incident also returns the weather_daily days it covered
// and the insurance claims (finance_records.incident_id) that cite it.

var impactTargets = map[string]string{"field": "fields", "plot": "plots", "crop_batch": "crop_batches", "animal_group": "animal_groups",
	"asset": "assets", "feature": "features"}

type impactIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	IncidentID opt[uuid.UUID] `json:"incident_id"`
	TargetType opt[string]    `json:"target_type"`
	TargetID   opt[uuid.UUID] `json:"target_id"`
	AreaPct    opt[float64]   `json:"area_pct"`
	QtyLost    opt[float64]   `json:"qty_lost"`
	Unit       opt[string]    `json:"unit"`
	EstLoss    opt[float64]   `json:"est_loss"`
	Notes      opt[string]    `json:"notes"`
	Version    int            `json:"version"`
}

const impactSel = `to_jsonb(t) - 'org_id' - 'deleted_at' || jsonb_build_object(
	'target_name', CASE t.target_type WHEN 'field' THEN (SELECT name FROM fields WHERE id=t.target_id)
		WHEN 'plot' THEN (SELECT name FROM plots WHERE id=t.target_id) WHEN 'crop_batch' THEN (SELECT name FROM crop_batches WHERE id=t.target_id)
		WHEN 'animal_group' THEN (SELECT name FROM animal_groups WHERE id=t.target_id) WHEN 'asset' THEN (SELECT name FROM assets WHERE id=t.target_id)
		WHEN 'feature' THEN (SELECT name FROM features WHERE id=t.target_id) END,
	'incident_date', i.date, 'incident_event', i.event, 'incident_kind', i.kind)`
const impactFrom = ` FROM incident_impacts t JOIN incidents i ON i.id=t.incident_id`

// incidentVisible: the incident is live in the org and on the member's farms (404 otherwise).
func incidentVisible(c fiber.Ctx, q db.Querier, id uuid.UUID) error {
	sc, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, 3)
	if sc != "" {
		sc = " AND (t.farm_id IS NULL OR " + sc + ")"
	}
	ok, err := exists(c, q, `SELECT 1 FROM incidents t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+sc, append([]any{id, httpx.OrgID(c)}, args...)...)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound
	}
	return nil
}

func (m *Module) fetchImpact(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, impactSel, impactFrom, "t.deleted_at IS NULL AND i.deleted_at IS NULL", id, moneyPost(c, "est_loss"))
}

// listImpacts: GET /incident-impacts?incident_id= (with weather days and claims) or ?crop_batch_id= (the batch's
// impacts: on it, or on its fields/plots while it grew there).
func (m *Module) listImpacts(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	var cond string
	var args []any
	var incident uuid.UUID
	switch {
	case c.Query("incident_id") != "":
		id, err := uuid.Parse(c.Query("incident_id"))
		if err != nil {
			return validation(map[string]string{"incident_id": "invalid"})
		}
		if err := incidentVisible(c, m.d.DB, id); err != nil {
			return err
		}
		incident, cond, args = id, "t.incident_id=$2", []any{org, id}
	case c.Query("crop_batch_id") != "":
		id, err := uuid.Parse(c.Query("crop_batch_id"))
		if err != nil {
			return validation(map[string]string{"crop_batch_id": "invalid"})
		}
		if ok, err := inOrg(c, m.d.DB, "crop_batches", id); err != nil {
			return err
		} else if !ok {
			return httpx.ErrNotFound
		}
		cond, args = costs.BatchImpactCond, []any{org, id}
		if sc, sargs := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "i.farm_id"}, 3); sc != "" {
			cond, args = cond+" AND (i.farm_id IS NULL OR "+sc+")", append(args, sargs...)
		}
	default:
		return validation(map[string]string{"incident_id": "required"})
	}
	rows, err := m.d.DB.Query(c, `SELECT (`+impactSel+`)`+impactFrom+` WHERE t.org_id=$1 AND t.deleted_at IS NULL AND i.deleted_at IS NULL AND `+cond+`
		ORDER BY i.date DESC, t.created_at`, args...)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if err != nil {
		return err
	}
	post := moneyPost(c, "est_loss")
	for i := range items {
		if post != nil {
			if items[i], err = post(items[i]); err != nil {
				return err
			}
		}
	}
	out := fiber.Map{"items": items}
	if incident != uuid.Nil {
		var weather, claims json.RawMessage
		if err := m.d.DB.QueryRow(c, `SELECT coalesce((SELECT jsonb_agg(jsonb_build_object('date', x.date, 'tmin', x.tmin, 'tmax', x.tmax,
				'rain_mm', x.rain_mm, 'wind', x.wind, 'rh', x.rh, 'source', x.source) ORDER BY x.date)
			FROM (SELECT DISTINCT ON (w.date) w.* FROM weather_daily w JOIN farms f ON f.id=i.farm_id
				WHERE w.deleted_at IS NULL AND w.date BETWEEN coalesce(i.start_on, i.date) AND coalesce(i.end_on, i.start_on, i.date)
				  AND (w.farm_id = f.id OR (w.weather_point_id IS NOT NULL AND w.weather_point_id = f.weather_point_id))
				ORDER BY w.date, (w.source = 'api')) x), '[]'),
			coalesce((SELECT jsonb_agg(jsonb_build_object('id', r.id, 'title', r.title, 'status', r.status, 'kind', r.kind) ORDER BY r.created_at)
				FROM finance_records r WHERE r.org_id=i.org_id AND r.incident_id=i.id AND r.deleted_at IS NULL), '[]')
			FROM incidents i WHERE i.id=$1`, incident).Scan(&weather, &claims); err != nil {
			return err
		}
		out["weather"], out["claims"] = weather, claims
	}
	return c.JSON(out)
}

func (m *Module) checkImpact(c fiber.Ctx, q db.Querier, in *impactIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	if creating {
		if !in.IncidentID.Set || in.IncidentID.Null {
			f["incident_id"] = "required"
		} else if err := incidentVisible(c, q, in.IncidentID.V); errors.Is(err, httpx.ErrNotFound) {
			f["incident_id"] = "invalid"
		} else if err != nil {
			return nil, err
		}
		v["incident_id"] = in.IncidentID.V
	}
	if in.TargetType.Set || in.TargetID.Set || creating {
		table, ok := impactTargets[in.TargetType.V]
		if !ok || in.TargetType.Null || !in.TargetID.Set || in.TargetID.Null {
			f["target_type"] = "required"
		} else if ok, err := inOrg(c, q, table, in.TargetID.V); err != nil {
			return nil, err
		} else if !ok {
			f["target_id"] = "invalid"
		}
		v["target_type"], v["target_id"] = in.TargetType.V, in.TargetID.V
	}
	for _, n := range []struct {
		o      opt[float64]
		key    string
		lo, hi float64
	}{{in.AreaPct, "area_pct", 0, 100}, {in.QtyLost, "qty_lost", 0, 1e12}, {in.EstLoss, "est_loss", -1, 1e12}} {
		if !n.o.Set {
			continue
		}
		if n.o.Null {
			v[n.key] = nil
			continue
		}
		if math.IsNaN(n.o.V) || n.o.V <= n.lo || n.o.V > n.hi {
			f[n.key] = "invalid"
			continue
		}
		v[n.key] = r2(n.o.V)
	}
	if in.Unit.Set {
		if !in.Unit.Null && in.Unit.V != "" {
			if ok, err := exists(c, q, `SELECT 1 FROM units WHERE code=$1 AND kind IN ('weight','count','volume','area')`, in.Unit.V); err != nil {
				return nil, err
			} else if !ok {
				f["unit"] = "invalid"
			}
			v["unit"] = in.Unit.V
		} else {
			v["unit"] = nil
		}
	}
	if in.EstLoss.Set {
		if in.EstLoss.Null {
			v["est_source"] = nil
		} else {
			v["est_source"] = "typed"
		}
		if !perm.FromCtx(c).SeeMoney {
			return nil, httpx.Err(403, "forbidden", "You cannot record money")
		}
	}
	text(in.Notes, "notes", 1000, f, v)
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

// impactAfter checks the row as stored (area or qty; a unit with the qty) and fills the estimated loss from sales.
func impactAfter(ctx context.Context, tx db.Querier, org, id uuid.UUID) error {
	var bad string
	if err := tx.QueryRow(ctx, `SELECT CASE WHEN area_pct IS NULL AND qty_lost IS NULL THEN 'area_pct'
		WHEN qty_lost IS NOT NULL AND unit IS NULL THEN 'unit' ELSE '' END FROM incident_impacts WHERE id=$1`, id).Scan(&bad); err != nil {
		return err
	}
	if bad != "" {
		return validation(map[string]string{bad: "required"})
	}
	if _, err := tx.Exec(ctx, `UPDATE incident_impacts SET unit=NULL WHERE id=$1 AND qty_lost IS NULL AND unit IS NOT NULL`, id); err != nil {
		return err
	}
	// qty lost × the crop's market modal price (latest within 30 days before the incident's last day, B6), else its
	// latest sale price (per the lost qty's unit, same unit kind)
	_, err := tx.Exec(ctx, `WITH x AS (SELECT x.id, x.qty_lost, u.to_base, u.kind, coalesce(i.end_on, i.date) AS on_day, i.date,
				CASE x.target_type WHEN 'crop_batch' THEN (SELECT crop_id FROM crop_batches WHERE id=x.target_id)
				ELSE (SELECT b.crop_id FROM batch_areas ba JOIN crop_batches b ON b.id=ba.batch_id
					WHERE ba.org_id=$2 AND ba.deleted_at IS NULL AND b.deleted_at IS NULL
					  AND (x.target_type='field' AND ba.field_id=x.target_id OR x.target_type='plot' AND (ba.plot_id=x.target_id
					    OR ba.plot_id IS NULL AND ba.field_id=(SELECT field_id FROM plots WHERE id=x.target_id)))
					  AND b.start_date <= i.date AND (b.end_date IS NULL OR b.end_date >= i.date)
					ORDER BY b.start_date DESC LIMIT 1) END AS crop_id
			FROM incident_impacts x JOIN incidents i ON i.id=x.incident_id JOIN units u ON u.code=x.unit WHERE x.id=$1),
		mk AS (SELECT round(x.qty_lost * x.to_base * (mp.modal / pu.to_base), 2) AS est
			FROM x JOIN market_prices mp ON mp.crop_id = x.crop_id JOIN units pu ON pu.code = mp.unit
			WHERE (mp.org_id = $2 OR mp.org_id IS NULL) AND mp.deleted_at IS NULL AND pu.kind = x.kind
			  AND mp.date BETWEEN x.on_day - 30 AND x.on_day
			ORDER BY mp.date DESC, mp.org_id IS NULL, mp.updated_at DESC LIMIT 1),
		sl AS (SELECT round(x.qty_lost * x.to_base * (sl.price / lu.to_base), 2) AS est
			FROM x, sale_lines sl JOIN sales s ON s.id=sl.sale_id JOIN lots l ON l.id=sl.lot_id JOIN units lu ON lu.code=l.unit
			WHERE x.kind=lu.kind AND sl.org_id=$2 AND s.deleted_at IS NULL AND s.status IN ('confirmed','paid')
			  AND l.nursery_batch_id IS NULL AND l.crop_id = x.crop_id
			  AND s.date BETWEEN x.on_day - 365 AND x.on_day + 30
			ORDER BY s.date DESC, sl.id DESC LIMIT 1),
		p AS (SELECT coalesce((SELECT est FROM mk), (SELECT est FROM sl)) AS est,
			CASE WHEN EXISTS (SELECT 1 FROM mk) THEN 'market' WHEN EXISTS (SELECT 1 FROM sl) THEN 'sales' END AS src)
		UPDATE incident_impacts t SET est_loss = p.est, est_source = p.src
		FROM p WHERE t.id=$1 AND coalesce(t.est_source, 'sales') IN ('sales','market')`, id, org)
	return err
}

func (m *Module) createImpact(c fiber.Ctx) error {
	var in impactIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org := httpx.OrgID(c)
	if in.ID.Set && !in.ID.Null {
		if ok, err := exists(c, m.d.DB, `SELECT 1 FROM incident_impacts WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.ID.V, org); err != nil {
			return err
		} else if ok {
			j, err := m.fetchImpact(c, m.d.DB, in.ID.V)
			if err != nil {
				return err
			}
			return sendJSON(c, 200, j)
		}
	}
	v, err := m.checkImpact(c, m.d.DB, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "incident_impacts", in.ID, v)
		if err != nil {
			return nil, err
		}
		if err := impactAfter(c, tx, org, id); err != nil {
			return nil, err
		}
		return m.fetchImpact(c, tx, id)
	})
}

// impactOwned: the impact is live and its incident visible to the caller.
func (m *Module) impactOwned(c fiber.Ctx, id uuid.UUID) error {
	var inc uuid.UUID
	err := m.d.DB.QueryRow(c, `SELECT incident_id FROM incident_impacts WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&inc)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	return incidentVisible(c, m.d.DB, inc)
}

func (m *Module) updateImpact(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in impactIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if err := m.impactOwned(c, id); err != nil {
		return err
	}
	in.IncidentID = opt[uuid.UUID]{}
	v, err := m.checkImpact(c, m.d.DB, &in, false)
	if err != nil {
		return err
	}
	if in.QtyLost.Set && !in.EstLoss.Set { // a new qty re-estimates unless the loss was typed
		v["est_source"] = nil
		if _, typed := v["est_loss"]; !typed {
			var src *string
			if err := m.d.DB.QueryRow(c, `SELECT est_source FROM incident_impacts WHERE id=$1`, id).Scan(&src); err != nil {
				return err
			}
			if src != nil && *src == "typed" {
				delete(v, "est_source")
			} else {
				v["est_loss"] = nil
			}
		}
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "incident_impacts", id)
		if err != nil {
			return nil, err
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchImpact(c, q, id) }
		if err := updateRow(c, tx, "incident_impacts", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		if err := impactAfter(c, tx, httpx.OrgID(c), id); err != nil {
			return nil, err
		}
		return m.fetchImpact(c, tx, id)
	}))
}

func (m *Module) deleteImpact(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if err := m.impactOwned(c, id); err != nil {
		return err
	}
	return m.softDelete(c, "incident_impacts", nil)
}
