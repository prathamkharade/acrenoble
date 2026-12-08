package work

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
	"app/internal/stock"
)

// Feed, rations and grazing (M12-B4, RULES §16).
//   - Feed given = an activity with animal_group_id and input lines (issued at FIFO cost when done).
//   - A ration = a schedule with animal_group_id and ration lines; each generated activity gets them as inputs
//     (per_head lines × the group's head count on the day the task is made).
//   - Grazing moves: a group on a field or a pasture feature; recording a new open move takes the group off the
//     pasture it is on (out_on = the new in_on). Rest days per pasture come from the last move out.

type rationLine struct {
	ItemID  uuid.UUID `json:"item_id"`
	Qty     float64   `json:"qty"`
	Unit    string    `json:"unit,omitempty"`
	PerHead bool      `json:"per_head,omitempty"`
}

const maxRationLines = 20

// decodeRation checks ration lines: item in the org, qty > 0, unit convertible to the item's unit.
func decodeRation(ctx context.Context, q db.Querier, org uuid.UUID, raw json.RawMessage) (any, string, error) {
	var ls []rationLine
	if json.Unmarshal(raw, &ls) != nil || ls == nil || len(ls) > maxRationLines {
		return nil, "invalid", nil
	}
	for _, l := range ls {
		if l.Qty <= 0 || l.Qty > 1e9 || l.ItemID == uuid.Nil || len(l.Unit) > 10 {
			return nil, "invalid", nil
		}
		var ok bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM items WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, l.ItemID, org).Scan(&ok); err != nil {
			return nil, "", err
		}
		if !ok {
			return nil, "invalid", nil
		}
		if _, err := stock.Convert(ctx, q, org, l.ItemID, 1, l.Unit); errors.Is(err, stock.ErrUnitMismatch) {
			return nil, "invalid", nil
		} else if err != nil {
			return nil, "", err
		}
	}
	b, _ := json.Marshal(ls)
	return string(b), "", nil
}

// groupHeads is the group's head count: animals kept one by one that are still there, else the flock count.
func groupHeads(ctx context.Context, q db.Querier, group uuid.UUID) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT CASE WHEN EXISTS(SELECT 1 FROM animals WHERE group_id=$1 AND deleted_at IS NULL)
			THEN (SELECT count(*) FROM animals WHERE group_id=$1 AND deleted_at IS NULL AND status NOT IN ('sold','dead','culled'))
			ELSE (SELECT coalesce(head_count,0) FROM animal_groups WHERE id=$1) END`, group).Scan(&n)
	return n, err
}

// addRation gives a generated activity its schedule's ration lines as inputs.
func addRation(ctx context.Context, q db.Querier, schedule, activity uuid.UUID) error {
	var org, by uuid.UUID
	var group *uuid.UUID
	var ls []rationLine
	if err := q.QueryRow(ctx, `SELECT org_id, coalesce(created_by, '00000000-0000-0000-0000-000000000000'), animal_group_id, ration
		FROM schedules WHERE id=$1`, schedule).Scan(&org, &by, &group, &ls); err != nil {
		return err
	}
	heads := -1
	for _, l := range ls {
		qty := l.Qty
		if l.PerHead && group != nil {
			if heads < 0 {
				var err error
				if heads, err = groupHeads(ctx, q, *group); err != nil {
					return err
				}
			}
			qty *= float64(heads)
		}
		if qty <= 0 { // an empty group gets no feed line
			continue
		}
		if _, err := stock.InsertInput(ctx, q, org, by, activity, l.ItemID, qty, l.Unit); err != nil {
			return err
		}
	}
	return nil
}

// checkGroupFarm: an activity or schedule on a group is on the group's farm.
func checkGroupFarm(ctx context.Context, q db.Querier, vals map[string]any, farm uuid.UUID) error {
	g, ok := vals["animal_group_id"].(uuid.UUID)
	if !ok {
		return nil
	}
	var gf uuid.UUID
	if err := q.QueryRow(ctx, `SELECT farm_id FROM animal_groups WHERE id=$1`, g).Scan(&gf); err != nil {
		return err
	}
	if gf != farm {
		return validation(map[string]string{"animal_group_id": "other_farm"})
	}
	return nil
}

// grazingPlace: exactly one of field_id (a place) and feature_id (a pasture) on create.
func grazingPlace(in map[string]json.RawMessage) error {
	given := func(k string) bool { raw, ok := in[k]; return ok && string(raw) != "null" }
	switch f, p := given("field_id"), given("feature_id"); {
	case f && p:
		return validation(map[string]string{"feature_id": "one_place"})
	case !f && !p:
		return validation(map[string]string{"feature_id": "required"})
	}
	return nil
}

// checkGrazing runs before a grazing move is written.
func checkGrazing(c fiber.Ctx, q db.Querier, id *uuid.UUID, farm uuid.UUID, vals map[string]any) error {
	if id != nil {
		for _, k := range []string{"group_id", "feature_id"} {
			if _, ok := vals[k]; ok {
				return validation(map[string]string{k: "immutable"})
			}
		}
		var group uuid.UUID
		var in string
		var out *string
		if err := q.QueryRow(c, `SELECT group_id, in_on::text, out_on::text FROM grazing_moves WHERE id=$1`, *id).Scan(&group, &in, &out); err != nil {
			return err
		}
		if v, ok := vals["in_on"]; ok {
			in = v.(string)
		}
		if v, ok := vals["out_on"]; ok {
			if v == nil {
				out = nil
				var other bool
				if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM grazing_moves WHERE group_id=$1 AND id<>$2 AND out_on IS NULL
					AND deleted_at IS NULL)`, group, *id).Scan(&other); err != nil {
					return err
				}
				if other {
					return httpx.Err(409, "already_grazing", "This group is already on another pasture")
				}
			} else {
				s := v.(string)
				out = &s
			}
		}
		if out != nil && *out < in {
			return validation(map[string]string{"out_on": "before_in"})
		}
		return nil
	}
	group := vals["group_id"].(uuid.UUID)
	var gf uuid.UUID
	if err := q.QueryRow(c, `SELECT farm_id FROM animal_groups WHERE id=$1`, group).Scan(&gf); err != nil {
		return err
	}
	if gf != farm {
		return validation(map[string]string{"group_id": "other_farm"})
	}
	if f, ok := vals["feature_id"].(uuid.UUID); ok {
		var ff uuid.UUID
		var code string
		if err := q.QueryRow(c, `SELECT f.farm_id, lv.code FROM features f JOIN lookup_values lv ON lv.id=f.type WHERE f.id=$1`, f).
			Scan(&ff, &code); err != nil {
			return err
		}
		if ff != farm {
			return validation(map[string]string{"feature_id": "other_farm"})
		}
		if code != "pasture" {
			return validation(map[string]string{"feature_id": "not_pasture"})
		}
	}
	in := vals["in_on"].(string)
	if out, ok := vals["out_on"].(string); ok && out < in {
		return validation(map[string]string{"out_on": "before_in"})
	}
	if _, ok := vals["head_count"]; !ok {
		n, err := groupHeads(c, q, group)
		if err != nil {
			return err
		}
		vals["head_count"] = n
	}
	if out, ok := vals["out_on"]; ok && out != nil {
		return nil // a past stay: the group's current pasture is unchanged
	}
	// A new open move takes the group off the pasture it is on.
	var openID uuid.UUID
	var openIn string
	err := q.QueryRow(c, `SELECT id, in_on::text FROM grazing_moves WHERE group_id=$1 AND out_on IS NULL AND deleted_at IS NULL FOR UPDATE`, group).
		Scan(&openID, &openIn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if in < openIn {
		return validation(map[string]string{"in_on": "before_current"})
	}
	_, err = q.Exec(c, `UPDATE grazing_moves SET out_on=$2::date, version=version+1, updated_by=$3 WHERE id=$1`, openID, in, httpx.UserID(c))
	return err
}

// pastures lists the farm's pastures (pasture features and fields that have been grazed): which groups are on
// them now, when the last group left and the rest days since (RULES §16 "pasture rest days").
func (m *Module) pastures(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	args := []any{org}
	cond := "TRUE"
	if f := c.Query("farm_id"); f != "" {
		id, err := uuid.Parse(f)
		if err != nil {
			return validation(map[string]string{"farm_id": "invalid"})
		}
		args = append(args, id)
		cond = "p.farm_id = $2"
	}
	sc, sargs := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "p.farm_id"}, len(args)+1)
	if sc != "" {
		cond += " AND " + sc
		args = append(args, sargs...)
	}
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `WITH p AS (
			SELECT 'feature' AS kind, f.id, f.name, f.farm_id FROM features f JOIN lookup_values lv ON lv.id=f.type
			WHERE f.org_id=$1 AND f.deleted_at IS NULL AND lv.code='pasture'
			UNION
			SELECT 'field', fl.id, fl.name, fl.farm_id FROM fields fl
			WHERE fl.org_id=$1 AND fl.deleted_at IS NULL
			  AND EXISTS(SELECT 1 FROM grazing_moves g WHERE g.field_id=fl.id AND g.deleted_at IS NULL)
		), s AS (
			SELECT p.*, (SELECT name FROM farms WHERE id=p.farm_id) AS farm_name,
				(SELECT coalesce(jsonb_agg(jsonb_build_object('move_id', g.id, 'group_id', g.group_id, 'group_name', ag.name,
					'in_on', g.in_on, 'head_count', g.head_count) ORDER BY g.in_on), '[]') FROM grazing_moves g JOIN animal_groups ag ON ag.id=g.group_id
					WHERE (g.field_id=p.id OR g.feature_id=p.id) AND g.out_on IS NULL AND g.deleted_at IS NULL) AS on_now,
				(SELECT max(g.out_on) FROM grazing_moves g WHERE (g.field_id=p.id OR g.feature_id=p.id) AND g.deleted_at IS NULL) AS last_out_on
			FROM p WHERE `+cond+`
		)
		SELECT coalesce(jsonb_agg(jsonb_build_object('kind', kind, 'id', id, 'name', name, 'farm_id', farm_id, 'farm_name', farm_name,
			'on_now', on_now, 'last_out_on', last_out_on,
			'rest_days', CASE WHEN jsonb_array_length(on_now) = 0 AND last_out_on IS NOT NULL THEN org_today($1) - last_out_on END)
			ORDER BY jsonb_array_length(on_now) > 0, last_out_on NULLS FIRST, name), '[]') FROM s`, args...).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}
