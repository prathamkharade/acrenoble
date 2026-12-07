package insights

import (
	"encoding/json"

	"github.com/gofiber/fiber/v3"

	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// plantPage: GET /v1/insights/plants/:id — the plant page (M10c-B6, TODO 14/28): a timeline of the last 100
// events on this plant (tasks via activity_places, observations, stage logs, harvest lots) and harvest kg per
// season ('2026-kharif' when the lot's batch has a season, else the year). YoY comes from /insights/yoy?level=plant.
// Rows follow the caller's farm scope and module view rights; another org's plant is 404.
func (m *Module) plantPage(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, a := httpx.OrgID(c), perm.FromCtx(c)
	cond, args := perm.ScopeSQL(a, perm.ScopeCols{Farm: "p.farm_id", Block: "p.block_id", Field: "p.field_id"}, 3)
	sql := `SELECT EXISTS(SELECT 1 FROM plants pl JOIN plots p ON p.id=pl.plot_id WHERE pl.id=$1 AND pl.org_id=$2 AND pl.deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	var ok bool
	if err := m.d.DB.QueryRow(c, sql+")", append([]any{id, org}, args...)...).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return notFound()
	}
	assigned := !a.IsOwner && a.Visibility == "assigned"
	var j json.RawMessage
	err = m.d.DB.QueryRow(c, `SELECT jsonb_build_object(
		'timeline', coalesce((SELECT jsonb_agg(e ORDER BY e->>'at' DESC) FROM (
			SELECT e FROM (
				SELECT jsonb_build_object('kind','activity','id',t.id,'at',coalesce(t.done_at, t.due_at, t.created_at),
					'title',t.title,'type',t.type,'status',t.status) e, coalesce(t.done_at, t.due_at, t.created_at) at
				FROM activities t WHERE $3 AND t.org_id=$2 AND t.deleted_at IS NULL
				  AND t.id IN (SELECT ap.activity_id FROM activity_places ap WHERE ap.plant_id=$1)
				  AND (NOT $6 OR t.assignee_id=$7 OR t.created_by=$7)
				UNION ALL
				SELECT jsonb_build_object('kind','observation','id',o.id,'at',o.date,'obs_kind',o.kind,'severity',o.severity,'open',o.open), o.date
				FROM observations o WHERE $4 AND o.org_id=$2 AND o.plant_id=$1 AND o.deleted_at IS NULL AND (NOT $6 OR o.created_by=$7)
				UNION ALL
				SELECT jsonb_build_object('kind','stage','id',s.id,'at',s.date,'stage',s.stage,'condition',s.condition), s.date
				FROM stage_logs s WHERE $8 AND s.org_id=$2 AND s.plant_id=$1 AND s.deleted_at IS NULL
				UNION ALL
				SELECT jsonb_build_object('kind','harvest','id',l.id,'at',l.date,'code',l.code,'qty',coalesce(ls.qty, l.qty),'unit',l.unit), l.date
				FROM lot_sources ls JOIN lots l ON l.id=ls.lot_id WHERE $5 AND ls.org_id=$2 AND ls.plant_id=$1 AND l.deleted_at IS NULL
			) x ORDER BY x.at DESC LIMIT 100) y), '[]'::jsonb),
		'seasons', CASE WHEN $5 THEN coalesce((SELECT jsonb_agg(jsonb_build_object('season', s.k, 'kg', s.kg) ORDER BY s.k DESC) FROM (
			SELECT coalesce(b.year::text || '-' || lv.code, extract(year FROM l.date)::text) k, sum(coalesce(ls.qty, l.qty)*u.to_base) kg
			FROM lot_sources ls JOIN lots l ON l.id=ls.lot_id JOIN units u ON u.code=l.unit
			LEFT JOIN crop_batches b ON b.id=l.crop_batch_id LEFT JOIN lookup_values lv ON lv.id=b.season
			WHERE ls.org_id=$2 AND ls.plant_id=$1 AND l.deleted_at IS NULL AND cardinality(l.parent_ids)=0 AND u.kind='weight'
			GROUP BY 1) s), '[]'::jsonb) ELSE '[]'::jsonb END)`,
		id, org, a.Can("activities.view"), a.Can("observations.view"), a.Can("harvest.view"), assigned, a.UserID, a.Can("crops.view")).Scan(&j)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}
