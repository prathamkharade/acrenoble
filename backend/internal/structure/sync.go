package structure

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"

	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// syncOverlap re-sends rows near the boundary: a transaction that started before
// "now" may commit with an older updated_at. Clients upsert, so repeats are harmless.
const syncOverlap = 5 * time.Second

// sync is the offline sync pack (RULES §8): structure rows changed since ?since=
// (RFC 3339; empty = everything) including tombstones (deleted_at set), scope-filtered.
// Plants are not included: the client re-fetches GET /plots/:id/plants for plots whose
// plants_version changed (ETag → 304 when unchanged).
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
	for _, t := range []string{"farms", "blocks", "fields", "plots", "features"} {
		sc, sargs := scopeWhere(a, t, true, 4)
		var rows json.RawMessage
		if err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(`+rowJSON+` ORDER BY t.updated_at), '[]') FROM `+t+
			` t WHERE t.org_id=$1 AND t.updated_at > $2 AND (t.deleted_at IS NULL OR NOT $3) AND `+sc,
			append([]any{httpx.OrgID(c), since, since.IsZero()}, sargs...)...).Scan(&rows); err != nil {
			return err
		}
		out[t] = rows
	}
	return c.JSON(out)
}
