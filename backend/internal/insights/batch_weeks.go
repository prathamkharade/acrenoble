package insights

import (
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// batchWeeks (M10c-B10, per-batch chart): GET /v1/insights/batches/:id/weeks → one row per week (Monday, in
// the org's time zone) with harvested kg (root lots in a weight unit, as yield_kg) and the direct cost booked
// that week: inputs, labour, machine and energy/fuel/water lines of done activities on the batch + posted
// expenses on the batch. No overhead share (that is a season figure). Cost is left out without see_money.
func (m *Module) batchWeeks(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	cond, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "farm_id"}, 3)
	sql := `SELECT 1 FROM crop_batches WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	var one int
	if err := m.d.DB.QueryRow(c, sql, append([]any{id, org}, args...)...).Scan(&one); errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	var j json.RawMessage
	err = m.d.DB.QueryRow(c, `WITH tz AS (SELECT co.timezone FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$2),
		done AS (SELECT a.id, date_trunc('week', (a.done_at AT TIME ZONE (SELECT timezone FROM tz)))::date AS wk
			FROM activities a WHERE a.crop_batch_id=$1 AND a.org_id=$2 AND a.deleted_at IS NULL AND a.status='done' AND a.done_at IS NOT NULL),
		h AS (SELECT date_trunc('week', l.date)::date AS wk, sum(l.qty * u.to_base) AS kg
			FROM lots l JOIN units u ON u.code=l.unit AND u.kind='weight'
			WHERE l.crop_batch_id=$1 AND l.org_id=$2 AND l.deleted_at IS NULL AND cardinality(l.parent_ids)=0 GROUP BY 1),
		cst AS (SELECT wk, sum(v) AS cost FROM (
			SELECT d.wk, x.cost AS v FROM done d JOIN activity_inputs x ON x.activity_id=d.id AND x.deleted_at IS NULL
			UNION ALL SELECT d.wk, x.cost FROM done d JOIN activity_labour x ON x.activity_id=d.id AND x.deleted_at IS NULL
			UNION ALL SELECT d.wk, x.cost FROM done d JOIN activity_machine x ON x.activity_id=d.id AND x.deleted_at IS NULL
			UNION ALL SELECT d.wk, x.cost FROM done d JOIN activity_resources x ON x.activity_id=d.id AND x.deleted_at IS NULL
			UNION ALL SELECT date_trunc('week', e.date)::date, e.amount FROM expenses e
				WHERE e.target_type='crop_batch' AND e.target_id=$1 AND e.org_id=$2 AND e.status='posted' AND e.deleted_at IS NULL
			) z WHERE v IS NOT NULL GROUP BY wk)
		SELECT jsonb_build_object('id', $1::uuid, 'items', coalesce(jsonb_agg(jsonb_build_object('week', to_char(w.wk, 'YYYY-MM-DD'),
			'harvest_kg', round(coalesce(h.kg, 0)::numeric, 3)) || CASE WHEN $3 THEN jsonb_build_object('cost', round(coalesce(cst.cost, 0)::numeric, 2))
			ELSE '{}' END ORDER BY w.wk), '[]'))
		FROM (SELECT wk FROM h UNION SELECT wk FROM cst) w LEFT JOIN h USING (wk) LEFT JOIN cst USING (wk)`,
		id, org, perm.FromCtx(c).SeeMoney).Scan(&j)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}
