package work

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Livestock (M12, RULES §16) rides on the table-driven CRUD: animal_groups, animals and animal_events are farm-level
// rows. This file holds what differs: the farm is taken from the animal/group when the client leaves it out,
// an animal must live on its group's farm, exits get a date, and events update the animal they are about.

func isLivestock(e *entity) bool { return e.module == "livestock" }

// livestockFarm fills farm_id from the group (animals) or the animal/group (events) when the body has none, so the
// usual place check (org + member scope) runs on it.
func livestockFarm(c fiber.Ctx, q db.Querier, e *entity, in map[string]json.RawMessage) error {
	if raw, ok := in["farm_id"]; ok && string(raw) != "null" {
		return nil
	}
	var keys []string
	switch e.table {
	case "animals":
		keys = []string{"group_id"}
	case "animal_events":
		keys = []string{"animal_id", "group_id"}
	default:
		return nil
	}
	for _, k := range keys {
		var id uuid.UUID
		raw, ok := in[k]
		if !ok || json.Unmarshal(raw, &id) != nil {
			continue
		}
		table := map[string]string{"animal_id": "animals", "group_id": "animal_groups"}[k]
		var farm uuid.UUID
		err := q.QueryRow(c, `SELECT farm_id FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&farm)
		if errors.Is(err, pgx.ErrNoRows) {
			return validation(map[string]string{k: "invalid"})
		}
		if err != nil {
			return err
		}
		in["farm_id"], _ = json.Marshal(farm)
		return nil
	}
	return nil
}

// checkLivestock runs after the values are decoded, before the write. farm is the row's farm.
func checkLivestock(c fiber.Ctx, q db.Querier, e *entity, id *uuid.UUID, farm uuid.UUID, vals map[string]any, statusBefore string) error {
	switch e.table {
	case "animals":
		if g, ok := vals["group_id"].(uuid.UUID); ok {
			var gf uuid.UUID
			if err := q.QueryRow(c, `SELECT farm_id FROM animal_groups WHERE id=$1`, g).Scan(&gf); err != nil {
				return err
			}
			if gf != farm {
				return validation(map[string]string{"group_id": "other_farm"})
			}
		}
		for _, k := range []string{"dam_id", "sire_id"} {
			if p, ok := vals[k].(uuid.UUID); ok && id != nil && p == *id {
				return validation(map[string]string{k: "invalid"})
			}
		}
		if st, ok := vals["status"].(string); ok && st != statusBefore && slices.Contains(exitStatuses, st) {
			if _, given := vals["exit_on"]; !given {
				today, err := orgToday(c, q, httpx.OrgID(c))
				if err != nil {
					return err
				}
				vals["exit_on"] = today
			}
		}
	case "animal_events":
		_, hasAnimal := vals["animal_id"]
		_, hasGroup := vals["group_id"]
		if id == nil && !hasAnimal && !hasGroup {
			return validation(map[string]string{"animal_id": "required"})
		}
		if kind, _ := vals["kind"].(string); kind == "move" && id == nil {
			var m struct {
				To *uuid.UUID `json:"to_group_id"`
			}
			s, _ := vals["measures"].(string)
			if json.Unmarshal([]byte(s), &m) != nil || m.To == nil || !hasAnimal {
				return validation(map[string]string{"measures.to_group_id": "required"})
			}
			// The target group must be in the org and in the member's write scope (a move can change the farm).
			sc, sargs := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, 3)
			if sc == "" {
				sc = "TRUE"
			}
			var ok bool
			if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM animal_groups t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc+`)`,
				append([]any{*m.To, httpx.OrgID(c)}, sargs...)...).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return validation(map[string]string{"measures.to_group_id": "invalid"})
			}
		}
	}
	return nil
}

// afterAnimalEvent applies a new event to its animal or group: weight → last weight, move → group (and farm),
// death → exit, birth/death counts on a flock → head_count. Each change is in record_history.
func afterAnimalEvent(c fiber.Ctx, q db.Querier, org, by uuid.UUID, id uuid.UUID) error {
	var (
		animal, group *uuid.UUID
		kind, date    string
		measures      map[string]any
	)
	if err := q.QueryRow(c, `SELECT animal_id, group_id, kind, date::text, measures FROM animal_events WHERE id=$1`, id).
		Scan(&animal, &group, &kind, &date, &measures); err != nil {
		return err
	}
	num := func(k string) (float64, bool) { f, ok := measures[k].(float64); return f, ok }
	set := func(table string, rid uuid.UUID, sql string, diff map[string]any, args ...any) error {
		tag, err := q.Exec(c, `UPDATE `+table+` SET `+sql+`, version=version+1, updated_by=$2 WHERE id=$1 AND deleted_at IS NULL`,
			append([]any{rid, by}, args...)...)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return history.Record(c, q, history.Entry{OrgID: org, Entity: table, EntityID: rid, Op: "update", By: by,
			Diff: diff, Source: "calculated"})
	}
	if animal != nil {
		switch kind {
		case "weight":
			if w, ok := num("weight_kg"); ok && w >= 0 {
				return set("animals", *animal, "last_weight_kg=$3", map[string]any{"last_weight_kg": w}, w)
			}
		case "move":
			s, _ := measures["to_group_id"].(string)
			to, err := uuid.Parse(s)
			if err != nil {
				return nil
			}
			return set("animals", *animal, "group_id=$3, farm_id=(SELECT farm_id FROM animal_groups WHERE id=$3)",
				map[string]any{"group_id": to}, to)
		case "death":
			return set("animals", *animal, "status='dead', exit_on=$3::date", map[string]any{"status": "dead", "exit_on": date}, date)
		}
		return nil
	}
	if n, ok := num("count"); ok && n > 0 && n == float64(int(n)) {
		switch kind {
		case "birth":
			return set("animal_groups", *group, "head_count=coalesce(head_count,0)+$3", map[string]any{"head_count": "+" + strconv.Itoa(int(n))}, int(n))
		case "death":
			return set("animal_groups", *group, "head_count=greatest(coalesce(head_count,0)-$3,0)", map[string]any{"head_count": "-" + strconv.Itoa(int(n))}, int(n))
		}
	}
	return nil
}

// groupInUse blocks deleting a group that still has animals on the farm.
func groupInUse(c fiber.Ctx, q db.Querier, id uuid.UUID) error {
	var n int
	if err := q.QueryRow(c, `SELECT count(*) FROM animals WHERE group_id=$1 AND deleted_at IS NULL
		AND status NOT IN ('sold','dead','culled')`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return httpx.Err(409, "group_not_empty", "Move or remove the animals in this group first")
	}
	return nil
}
