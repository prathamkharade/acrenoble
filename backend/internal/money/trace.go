package money

import (
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Traceability (RULES §11): one lot, or the lot behind a sale line, traced back to its places
// (plots/plants), crop batch, harvest, parent lots, every chemical application on an
// overlapping place since the crop batch started (or 1 year before the lot), each flagged
// when the lot date fell inside its PHI, and the people involved; and forward to child lots
// and sales. Recall: given a lot (and everything split from it) or a product sprayed in a
// date range, which lots are affected, how much is still in store and which buyers got what.

const traceSQL = `WITH RECURSIVE
up AS (SELECT l.id, l.parent_ids, 0 AS depth FROM lots l WHERE l.id=$1 AND l.org_id=$2
       UNION SELECT p.id, p.parent_ids, up.depth+1 FROM lots p JOIN up ON p.id = ANY(up.parent_ids) WHERE up.depth < 20),
down AS (SELECT l.id, 0 AS depth FROM lots l WHERE l.id=$1 AND l.org_id=$2
         UNION SELECT c.id, down.depth+1 FROM lots c JOIN down ON down.id = ANY(c.parent_ids) WHERE c.org_id=$2 AND c.deleted_at IS NULL AND down.depth < 20),
lot AS (SELECT l.*, co.timezone FROM lots l JOIN orgs o ON o.id=l.org_id JOIN countries co ON co.code=o.country_code WHERE l.id=$1 AND l.org_id=$2),
chem AS (
  SELECT DISTINCT ON (s.id) s.id, s.chem, s.done_at, s.assignee_id, s.created_by, s.farm_id, s.block_id, s.field_id, s.plot_id, s.plant_id,
         (s.done_at AT TIME ZONE lot.timezone)::date AS sprayed_on
  FROM lot JOIN lot_sources h ON h.lot_id=lot.id
  JOIN activities s ON s.org_id=lot.org_id
  WHERE s.deleted_at IS NULL AND s.status='done' AND s.done_at IS NOT NULL AND s.chem ? 'product_id'
    AND (s.done_at AT TIME ZONE lot.timezone)::date <= lot.date
    AND (s.done_at AT TIME ZONE lot.timezone)::date >= coalesce((SELECT start_date FROM crop_batches WHERE id=lot.crop_batch_id), lot.date - 365)
    AND ` + overlap + `),
harvest AS (SELECT a.* FROM activities a JOIN lot ON a.id=lot.activity_id)
SELECT jsonb_build_object(
  'lot', (SELECT to_jsonb(lot) - 'org_id' - 'timezone' - 'search' FROM lot),
  'crop_batch', (SELECT jsonb_build_object('id', b.id, 'name', b.name, 'crop_name', ci.name, 'start_date', b.start_date)
                 FROM lot JOIN crop_batches b ON b.id=lot.crop_batch_id JOIN catalog_items ci ON ci.id=b.crop_id),
  'harvest', (SELECT jsonb_build_object('id', a.id, 'title', a.title, 'done_at', a.done_at, 'due_at', a.due_at, 'status', a.status) FROM harvest a),
  'sources', coalesce((SELECT jsonb_agg(jsonb_build_object('farm_id', s.farm_id, 'block_id', s.block_id, 'field_id', s.field_id,
       'plot_id', s.plot_id, 'plant_id', s.plant_id, 'qty', s.qty, 'count', s.count, 'label', ` + placeLabel + `,
       'plant_code', (SELECT code FROM plants WHERE id=s.plant_id), 'plot_name', (SELECT name FROM plots WHERE id=s.plot_id)) ORDER BY s.id)
     FROM lot_sources s WHERE s.lot_id=$1), '[]'),
  'parents', coalesce((SELECT jsonb_agg(jsonb_build_object('id', l.id, 'code', l.code, 'date', l.date, 'qty', l.qty, 'unit', l.unit) ORDER BY up.depth)
     FROM up JOIN lots l ON l.id=up.id WHERE up.depth > 0), '[]'),
  'children', coalesce((SELECT jsonb_agg(jsonb_build_object('id', l.id, 'code', l.code, 'qty', l.qty, 'qty_left', l.qty_left, 'unit', l.unit, 'status', l.status) ORDER BY l.code)
     FROM down JOIN lots l ON l.id=down.id WHERE down.depth > 0), '[]'),
  'chemicals', coalesce((SELECT jsonb_agg(jsonb_build_object('activity_id', s.id, 'product_id', s.chem->>'product_id',
       'product', ci.name, 'reg_status', ci.reg_status, 'dose', s.chem->'dose', 'dose_unit', s.chem->'dose_unit',
       'done_at', s.done_at, 'sprayed_on', s.sprayed_on, 'phi_days', s.chem->'phi_days',
       'safe_from', CASE WHEN jsonb_typeof(s.chem->'phi_days')='number' THEN s.sprayed_on + (s.chem->>'phi_days')::numeric::int END,
       'within_phi', jsonb_typeof(s.chem->'phi_days')='number' AND lot.date < s.sprayed_on + (s.chem->>'phi_days')::numeric::int,
       'place', ` + placeLabel + `,
       'applicator', (SELECT name FROM users WHERE id=coalesce(s.assignee_id, s.created_by))) ORDER BY s.done_at)
     FROM chem s CROSS JOIN lot LEFT JOIN catalog_items ci ON ci.id=(s.chem->>'product_id')::uuid), '[]'),
  'people', coalesce((SELECT jsonb_agg(jsonb_build_object('user_id', p.uid, 'name', u.name, 'roles', p.roles) ORDER BY u.name)
     FROM (SELECT uid, array_agg(DISTINCT role ORDER BY role) AS roles FROM (
             SELECT coalesce(assignee_id, created_by) AS uid, 'harvested' AS role FROM harvest
             UNION ALL SELECT created_by, 'recorded_lot' FROM lot
             UNION ALL SELECT coalesce(assignee_id, created_by), 'applied_chemical' FROM chem) x
           WHERE uid IS NOT NULL GROUP BY uid) p JOIN users u ON u.id=p.uid), '[]'),
  'trips', coalesce((SELECT jsonb_agg(jsonb_build_object('id', tr.id, 'code', tr.code, 'status', tr.status, 'planned_at', tr.planned_at,
       'arrived_at', tr.arrived_at, 'temp_min', tr.temp_min, 'temp_max', tr.temp_max, 'cold_excursion', tr.cold_excursion,
       'excursions', coalesce((SELECT jsonb_agg(jsonb_build_object('started_at', e.started_at, 'ended_at', e.ended_at, 'minutes', e.minutes,
         'peak', e.peak, 'ongoing', e.ongoing) ORDER BY e.started_at) FROM trip_excursions e WHERE e.trip_id=tr.id), '[]')) ORDER BY tr.planned_at)
     FROM trips tr WHERE tr.org_id=$2 AND tr.deleted_at IS NULL AND EXISTS (SELECT 1 FROM trip_loads tl JOIN down ON down.id=tl.lot_id WHERE tl.trip_id=tr.id)), '[]'),
  'sales', CASE WHEN $3 THEN coalesce((SELECT jsonb_agg(jsonb_build_object('sale_id', sa.id, 'line_id', sl.id, 'lot_id', sl.lot_id, 'lot_code', l.code,
       'date', sa.date, 'status', sa.status, 'party_id', sa.party_id, 'party_name', pa.name, 'qty', sl.qty, 'unit', l.unit) ORDER BY sa.date, sl.id)
     FROM down JOIN sale_lines sl ON sl.lot_id=down.id JOIN sales sa ON sa.id=sl.sale_id JOIN lots l ON l.id=sl.lot_id
     LEFT JOIN parties pa ON pa.id=sa.party_id WHERE sa.deleted_at IS NULL AND sa.status NOT IN ('cancelled','rejected')), '[]') END
)`

// traceLot builds the trace document (sales only when the caller may see sales).
func (m *Module) traceLot(c fiber.Ctx, id uuid.UUID) (json.RawMessage, error) {
	if _, err := m.fetchLot(c, m.d.DB, id); err != nil {
		return nil, err
	}
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, traceSQL, id, httpx.OrgID(c), perm.FromCtx(c).Can("sales.view")).Scan(&j)
	return j, err
}

func (m *Module) traceLotHandler(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.traceLot(c, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// traceSaleLine: the trace of the lot a sale line sold, with the line itself.
func (m *Module) traceSaleLine(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var lot uuid.UUID
	var line json.RawMessage
	err = m.d.DB.QueryRow(c, `SELECT sl.lot_id, jsonb_build_object('id', sl.id, 'sale_id', sl.sale_id, 'qty', sl.qty, 'date', s.date,
		'party_name', (SELECT name FROM parties WHERE id=s.party_id))
		FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id WHERE sl.id=$1 AND sl.org_id=$2 AND s.deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&lot, &line)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	j, err := m.traceLot(c, lot)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(j, &doc); err != nil {
		return err
	}
	doc["sale_line"] = line
	return c.JSON(doc)
}

// recall: ?lot_id= (that lot and every lot split from it) or ?product_id=&from=&to= (lots whose
// places got that product in the range before harvest). Returns lots with what is left in
// store and the buyers who received each, so they can be called.
func (m *Module) recall(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	var lotIDs []uuid.UUID
	var err error
	switch {
	case c.Query("lot_id") != "":
		id, perr := uuid.Parse(c.Query("lot_id"))
		if perr != nil {
			return httpx.ErrNotFound
		}
		if _, err := m.fetchLot(c, m.d.DB, id); err != nil {
			return err
		}
		err = queryIDs(c, m, &lotIDs, `WITH RECURSIVE down AS (SELECT id, 0 AS depth FROM lots WHERE id=$1 AND org_id=$2
			UNION SELECT l.id, down.depth+1 FROM lots l JOIN down ON down.id = ANY(l.parent_ids) WHERE l.org_id=$2 AND l.deleted_at IS NULL AND down.depth < 20)
			SELECT id FROM down`, id, org)
	case c.Query("product_id") != "":
		pid, perr := uuid.Parse(c.Query("product_id"))
		from, to := c.Query("from", "1900-01-01"), c.Query("to", "2999-12-31")
		if perr != nil || !validDate(from) || !validDate(to) {
			return validation(map[string]string{"product_id": "invalid"})
		}
		sc, sargs := lotScope(c, 5)
		err = queryIDs(c, m, &lotIDs, `SELECT DISTINCT t.id FROM lots t JOIN lot_sources h ON h.lot_id=t.id
			JOIN orgs o ON o.id=t.org_id JOIN countries co ON co.code=o.country_code
			JOIN activities s ON s.org_id=t.org_id AND s.deleted_at IS NULL AND s.status='done' AND s.chem->>'product_id' = $2::text
			WHERE t.org_id=$1 AND t.deleted_at IS NULL
			  AND (s.done_at AT TIME ZONE co.timezone)::date BETWEEN $3::date AND $4::date
			  AND (s.done_at AT TIME ZONE co.timezone)::date <= t.date AND `+overlap+sc+` LIMIT 1000`,
			append([]any{org, pid.String(), from, to}, sargs...)...)
	default:
		return validation(map[string]string{"lot_id": "required"})
	}
	if err != nil {
		return err
	}
	if lotIDs == nil {
		lotIDs = []uuid.UUID{}
	}
	var j json.RawMessage
	err = m.d.DB.QueryRow(c, `SELECT jsonb_build_object(
		'lots', coalesce((SELECT jsonb_agg(jsonb_build_object('id', l.id, 'code', l.code, 'date', l.date, 'qty', l.qty, 'qty_left', l.qty_left,
			'unit', l.unit, 'status', l.status, 'store_id', l.store_id, 'cold_excursion', l.cold_excursion) ORDER BY l.date, l.code) FROM lots l WHERE l.id = ANY($1) AND l.org_id=$2), '[]'),
		'in_store', coalesce((SELECT sum(qty_left) FROM lots WHERE id = ANY($1) AND org_id=$2), 0),
		'cold_excursions', (SELECT count(*) FROM lots WHERE id = ANY($1) AND org_id=$2 AND cold_excursion),
		'buyers', coalesce((SELECT jsonb_agg(b ORDER BY b->>'party_name') FROM (
			SELECT jsonb_build_object('party_id', sa.party_id, 'party_name', coalesce(pa.name, ''), 'qty', sum(sl.qty),
				'sales', jsonb_agg(jsonb_build_object('sale_id', sa.id, 'line_id', sl.id, 'lot_code', l.code, 'date', sa.date, 'qty', sl.qty) ORDER BY sa.date)) AS b
			FROM sale_lines sl JOIN sales sa ON sa.id=sl.sale_id JOIN lots l ON l.id=sl.lot_id LEFT JOIN parties pa ON pa.id=sa.party_id
			WHERE sl.lot_id = ANY($1) AND sl.org_id=$2 AND sa.deleted_at IS NULL AND sa.status NOT IN ('cancelled','rejected')
			GROUP BY sa.party_id, pa.name) x), '[]'))`, lotIDs, org).Scan(&j)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func queryIDs(c fiber.Ctx, m *Module, out *[]uuid.UUID, sql string, args ...any) error {
	rows, err := m.d.DB.Query(c, sql, args...)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	*out = ids
	return err
}
