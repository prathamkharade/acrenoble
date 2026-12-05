package structure

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// ------------------------------------------------------------------ plan limits

func planLimit(field string) *httpx.APIError {
	return &httpx.APIError{Status: 422, Code: "plan_limit_reached",
		Message: "Your plan's limit is reached. Ask support to upgrade the plan.", Fields: map[string]string{field: "plan_limit"}}
}

// checkArea enforces plans.max_area_m2 over the org's farms' total area (NULL limit = unlimited).
func checkArea(ctx context.Context, q db.Querier, org, exclude uuid.UUID, v any) error {
	area, ok := v.(float64)
	if !ok {
		return nil
	}
	var over bool
	err := q.QueryRow(ctx, `SELECT coalesce(p.max_area_m2 < $3 + (SELECT coalesce(sum(total_area_m2),0) FROM farms
			WHERE org_id=$1 AND id<>$2 AND deleted_at IS NULL), false)
		FROM orgs o LEFT JOIN plans p ON p.id=o.plan_id WHERE o.id=$1`, org, exclude, area).Scan(&over)
	if err != nil {
		return err
	}
	if over {
		return planLimit("total_area_m2")
	}
	return nil
}

// checkPlants enforces plans.max_plants over live plants.
func checkPlants(ctx context.Context, q db.Querier, org uuid.UUID, adding int) error {
	var over bool
	err := q.QueryRow(ctx, `SELECT coalesce(p.max_plants < $2 + (SELECT count(*) FROM plants
			WHERE org_id=$1 AND status<>'removed' AND deleted_at IS NULL), false)
		FROM orgs o LEFT JOIN plans p ON p.id=o.plan_id WHERE o.id=$1`, org, adding).Scan(&over)
	if err != nil {
		return err
	}
	if over {
		return planLimit("plants")
	}
	return nil
}

// ------------------------------------------------------------------ layout document (map editor)

// layoutDoc reads a farm with everything under it the caller can see, as one document.
func (m *Module) layoutDoc(c fiber.Ctx, q db.Querier, farm uuid.UUID) (fiber.Map, error) {
	f, err := m.fetch(c, q, "farms", farm, true)
	if err != nil {
		return nil, err
	}
	out := fiber.Map{"farm": f}
	a := perm.FromCtx(c)
	for _, t := range []string{"blocks", "fields", "plots", "features"} {
		sc, sargs := scopeWhere(a, t, true, 3)
		order := "t.sort, t.name, t.id"
		if t == "features" {
			order = "t.name, t.id"
		}
		var rows json.RawMessage
		if err := q.QueryRow(c, `SELECT coalesce(jsonb_agg(`+rowJSON+` ORDER BY `+order+`), '[]') FROM `+t+
			` t WHERE t.farm_id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
			append([]any{farm, httpx.OrgID(c)}, sargs...)...).Scan(&rows); err != nil {
			return nil, err
		}
		out[t] = rows
	}
	return out, nil
}

func (m *Module) layout(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	doc, err := m.layoutDoc(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return c.JSON(doc)
}

type layoutIn struct {
	LayoutVersion int             `json:"layout_version" validate:"required,min=1"`
	Canvas        json.RawMessage `json:"canvas"`
	Items         []struct {
		Kind   string          `json:"kind" validate:"oneof=blocks fields plots features"`
		ID     uuid.UUID       `json:"id"`
		Shape  json.RawMessage `json:"shape"`
		Colour *string         `json:"colour" validate:"omitempty,max=9"`
	} `json:"items" validate:"max=2000,dive"`
}

// saveLayout stores the editor's shapes in one versioned write. A stale layout_version
// answers 409 with the current document: the server wins and the client tells the user.
func (m *Module) saveLayout(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in layoutIn
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := m.fetch(c, tx, "farms", id, false); err != nil {
		return err
	}
	var cur int
	if err := tx.QueryRow(c, `SELECT layout_version FROM farms WHERE id=$1 FOR UPDATE`, id).Scan(&cur); err != nil {
		return err
	}
	if cur != in.LayoutVersion {
		doc, err := m.layoutDoc(c, tx, id)
		if err != nil {
			return err
		}
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": doc})
	}
	a := perm.FromCtx(c)
	fields := map[string]string{}
	changed := 0
	for i, it := range in.Items {
		key := "items." + itoa(i)
		v, bad, err := decode(c, tx, org, id, shapeCol, it.Shape)
		if err != nil {
			return err
		}
		if bad != "" || len(it.Shape) == 0 {
			fields[key+".shape"] = "invalid"
			continue
		}
		sc, sargs := scopeWhere(a, it.Kind, false, 6)
		set := "shape=$4"
		args := []any{it.ID, org, id, v, by}
		if it.Colour != nil && it.Kind == "blocks" {
			set += ", colour=" + ph(6+len(sargs))
		}
		args = append(args, sargs...)
		if it.Colour != nil && it.Kind == "blocks" {
			args = append(args, strings.TrimSpace(*it.Colour))
		}
		tag, err := tx.Exec(c, `UPDATE `+it.Kind+` t SET `+set+`, version=version+1, updated_by=$5
			WHERE t.id=$1 AND t.org_id=$2 AND t.farm_id=$3 AND t.deleted_at IS NULL AND `+sc, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			fields[key+".id"] = "invalid"
		}
		changed++
	}
	if len(fields) > 0 {
		return validation(fields)
	}
	set, args := "layout_version=layout_version+1, version=version+1, updated_by=$2", []any{id, by}
	if len(in.Canvas) > 0 {
		v, bad, err := decode(c, tx, org, id, col{"canvas", tObject, "", 200}, in.Canvas)
		if err != nil {
			return err
		}
		if bad != "" {
			return validation(map[string]string{"canvas": bad})
		}
		set += ", canvas=$3"
		args = append(args, v)
	}
	if _, err := tx.Exec(c, `UPDATE farms SET `+set+` WHERE id=$1`, args...); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "farms", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"layout": changed, "layout_version": cur + 1}}); err != nil {
		return err
	}
	doc, err := m.layoutDoc(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.JSON(doc)
}

func itoa(i int) string { return ph(i)[1:] }
