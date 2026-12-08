package work

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"

	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

const syncOverlap = 5 * time.Second

// syncWindow limits the first (since-less) pull of the ledger tables to recent rows:
// open tasks are always included; done work older than this is fetched by list pages.
const syncWindow = 60 * 24 * time.Hour

// sync is the work offline pack (RULES §8), like GET /v1/sync for structure: rows
// changed since ?since= incl. tombstones, scope- and visibility-filtered, only for the
// modules the member can view.
func (m *Module) sync(c fiber.Ctx) error {
	since := time.Time{}
	if s := c.Query("since"); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return httpx.Err(400, "invalid_query", "since must be an RFC 3339 time")
		}
		since = t
	}
	var now time.Time
	if err := m.d.DB.QueryRow(c, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	out := fiber.Map{"next_since": now.Add(-syncOverlap).UTC().Format(time.RFC3339Nano)}
	a := perm.FromCtx(c)
	for _, t := range []string{"crop_batches", "batch_areas", "stage_logs", "schedules", "activities", "observations",
		"animal_groups", "animals", "animal_events", "production_records", "grazing_moves"} {
		e := entities[t]
		if !a.Can(e.module + ".view") {
			continue
		}
		extra := "$4::timestamptz IS NOT NULL"
		if since.IsZero() {
			switch t {
			case "activities":
				extra = "(t.status IN ('todo','in_progress','blocked') OR t.updated_at > $4)"
			case "observations", "stage_logs", "animal_events", "production_records", "grazing_moves":
				extra = "(t.updated_at > $4)"
			}
		}
		sc, sargs := where(a, e, true, 5)
		row := e.rowExpr()
		if t == "activities" { // extra places and cost lines ride along, so the task page works offline (M10c-B11)
			row = "(" + rowJSON + ") || jsonb_build_object('lines', " + linesExpr(a, "t.id", "t.org_id") + ")"
		}
		var rows json.RawMessage
		if err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(`+row+` ORDER BY t.updated_at), '[]') FROM `+t+
			` t WHERE t.org_id=$1 AND t.updated_at > $2 AND (t.deleted_at IS NULL OR NOT $3) AND `+extra+` AND `+sc,
			append([]any{httpx.OrgID(c), since, since.IsZero(), now.Add(-syncWindow)}, sargs...)...).Scan(&rows); err != nil {
			return err
		}
		out[t] = rows
	}
	return c.JSON(out)
}
