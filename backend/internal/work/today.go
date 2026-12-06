package work

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"

	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// today is the Today tab: open tasks due by the end of the org's local day for me or my
// team (members who report to me), split into overdue and due today, plus the count of
// open observations I can see. Each item carries `overdue`.
func (m *Module) today(c fiber.Ctx) error {
	a := perm.FromCtx(c)
	org := httpx.OrgID(c)
	e := entities["activities"]
	sc, sargs := where(a, e, true, 3)
	var date string
	var tasks json.RawMessage
	err := m.d.DB.QueryRow(c, `
		WITH tz AS (SELECT co.timezone AS z FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1),
		     team AS (SELECT user_id FROM memberships WHERE org_id=$1 AND reports_to=$2 AND active AND deleted_at IS NULL)
		SELECT to_char((now() AT TIME ZONE tz.z)::date, 'YYYY-MM-DD'),
		  coalesce((SELECT jsonb_agg(`+rowJSON+` || jsonb_build_object('overdue', t.due_at < now())
		              ORDER BY t.due_at, array_position(ARRAY['urgent','high','normal','low'], t.priority), t.id)
		    FROM activities t
		    WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.status IN ('todo','in_progress','blocked')
		      AND t.due_at < (((now() AT TIME ZONE tz.z)::date + 1)::timestamp AT TIME ZONE tz.z)
		      AND (t.assignee_id=$2 OR t.assignee_id IN (SELECT user_id FROM team) OR (t.assignee_id IS NULL AND t.created_by=$2))
		      AND `+sc+`), '[]')
		FROM tz`, append([]any{org, a.UserID}, sargs...)...).Scan(&date, &tasks)
	if err != nil {
		return err
	}
	var items []map[string]any
	if err := json.Unmarshal(tasks, &items); err != nil {
		return err
	}
	overdue, due := []map[string]any{}, []map[string]any{}
	for _, it := range items {
		if it["overdue"] == true {
			overdue = append(overdue, it)
		} else {
			due = append(due, it)
		}
	}
	out := fiber.Map{"date": date, "overdue": overdue, "due_today": due, "generated_at": time.Now().UTC()}
	if a.Can("observations.view") {
		oe := entities["observations"]
		osc, oargs := where(a, oe, true, 2)
		var n int
		if err := m.d.DB.QueryRow(c, `SELECT count(*) FROM observations t WHERE t.org_id=$1 AND t.open AND t.deleted_at IS NULL AND `+osc,
			append([]any{org}, oargs...)...).Scan(&n); err != nil {
			return err
		}
		out["open_observations"] = n
	}
	return c.JSON(out)
}
