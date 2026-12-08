package insights

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// One global search (RULES §13). Instead of a separate search_index table it queries each source's name column
// (trigram-indexed on the big tables) with the caller's permissions and scope applied per source, so a hit is
// never something the caller could not open.

type source struct {
	entity, perm, table, title, subtitle, path string // path: SQL expression of the app route ('' = none)
	scope                                      perm.ScopeCols
	assigned                                   bool // visibility=assigned limits to own rows (assignee_id)
}

var sources = []source{
	{"farm", "structure.view", "farms", "t.name", "''", "'/farm/' || t.id", perm.ScopeCols{Farm: "t.id"}, false},
	{"field", "structure.view", "fields", "t.name", "(SELECT name FROM farms WHERE id=t.farm_id)", "'/farm/' || t.farm_id", perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.id"}, false},
	{"plot", "structure.view", "plots", "t.name", "(SELECT name FROM fields WHERE id=t.field_id)", "'/farm/plot/' || t.id", perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"}, false},
	{"crop_batch", "crops.view", "crop_batches", "t.name", "t.year::text", "'/work'", perm.ScopeCols{Farm: "t.farm_id"}, false},
	{"activity", "activities.view", "activities", "t.title", "t.status", "'/work'", perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"}, true},
	{"lot", "harvest.view", "lots", "t.code", "t.date::text", "'/settings/harvest/lot/' || t.id", perm.ScopeCols{Farm: "t.farm_id"}, false},
	{"item", "stock.view", "items", "t.name", "t.unit", "'/settings/stock'", perm.ScopeCols{}, false},
	{"party", "parties.view", "parties", "t.name", "t.kind", "''", perm.ScopeCols{}, false},
	{"person", "people.view", "people", "t.name", "t.type", "'/money/worker/' || t.id", perm.ScopeCols{}, false},
	{"document", "documents.view", "documents", "t.title", "array_to_string(t.tags, ', ')", "'/settings/records'", perm.ScopeCols{}, false},
	{"knowledge", "knowledge.view", "knowledge", "t.title", "t.kind", "'/settings/records'", perm.ScopeCols{}, false},
	{"animal", "livestock.view", "animals", "t.tag || coalesce(nullif(' ' || t.name, ' '), '')", "t.status", "'/livestock/animal/' || t.id", perm.ScopeCols{Farm: "t.farm_id"}, false},
	{"animal_group", "livestock.view", "animal_groups", "t.name", "t.kind", "'/livestock/group/' || t.id", perm.ScopeCols{Farm: "t.farm_id"}, false},
	{"asset", "assets.view", "assets", "t.name", "t.code", "'/settings/assets'", perm.ScopeCols{Farm: "t.farm_id"}, false},
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (m *Module) search(c fiber.Ctx) error {
	q := strings.TrimSpace(c.Query("q"))
	if n := len([]rune(q)); n < 2 || n > 80 {
		return httpx.Err(422, "validation_failed", "Type 2 to 80 characters")
	}
	a := perm.FromCtx(c)
	org := httpx.OrgID(c)
	var parts []string
	args := []any{org, "%" + likeEscape(q) + "%", likeEscape(q) + "%"}
	for _, s := range sources {
		if !a.Can(s.perm) {
			continue
		}
		cond := "t.org_id=$1 AND t.deleted_at IS NULL AND " + s.title + " ILIKE $2"
		if s.scope != (perm.ScopeCols{}) {
			sc, sa := perm.ScopeSQL(a, s.scope, len(args)+1)
			if sc != "" {
				cond += " AND " + sc
				args = append(args, sa...)
			}
		} else if a.Scope != nil && !a.IsOwner && s.entity != "item" && s.entity != "party" {
			continue // org-wide records (people) are left out for farm-limited members
		}
		if s.assigned && a.Visibility == "assigned" && !a.IsOwner {
			args = append(args, a.UserID)
			cond += " AND t.assignee_id=$" + strconv.Itoa(len(args))
		}
		parts = append(parts, `(SELECT '`+s.entity+`' AS entity, t.id, `+s.title+` AS title, coalesce(`+s.subtitle+`,'') AS subtitle,
			`+s.path+` AS path, (`+s.title+` ILIKE $3) AS prefix FROM `+s.table+` t WHERE `+cond+` ORDER BY `+s.title+` LIMIT 10)`)
	}
	if len(parts) == 0 {
		return c.JSON(fiber.Map{"items": []any{}})
	}
	rows, err := m.d.DB.Query(c, `SELECT jsonb_build_object('entity', entity, 'id', id, 'title', title, 'subtitle', subtitle, 'path', path)
		FROM (`+strings.Join(parts, " UNION ALL ")+`) u ORDER BY prefix DESC, length(title), title LIMIT 30`, args...)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[map[string]any])
	if err != nil {
		return err
	}
	if items == nil {
		items = []map[string]any{}
	}
	return c.JSON(fiber.Map{"items": items})
}
