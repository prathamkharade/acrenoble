package work

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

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
// an animal must live on its group's farm, exits get a date, and events drive the animal or flock they are about.
//
// Events with an effect (weight, move, death on an animal; birth/death counts on a group) never write the effect
// blindly: on create, edit and delete the animal is recomputed from its remaining events, and a flock's head_count
// is moved by the difference between the old and the new count. To restore an animal when its last such event goes,
// the server stamps the state it replaced into the event's measures (keys starting with "_", never taken from
// clients): _from_group_id, _prev_weight_kg, _prev_status, _prev_exit_on.

func isLivestock(e *entity) bool { return e.module == "livestock" }

// effectKinds are the animal event kinds that change the animal.
var effectKinds = []string{"weight", "move", "death"}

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
	case "animal_events", "production_records":
		keys = []string{"animal_id", "group_id"}
	case "grazing_moves":
		keys = []string{"group_id"}
	case "activities", "schedules":
		keys = []string{"animal_group_id"}
	default:
		return nil
	}
	for _, k := range keys {
		var id uuid.UUID
		raw, ok := in[k]
		if !ok || json.Unmarshal(raw, &id) != nil {
			continue
		}
		table := map[string]string{"animal_id": "animals", "group_id": "animal_groups", "animal_group_id": "animal_groups"}[k]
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

// eventRow is an animal event as the effect logic needs it.
type eventRow struct {
	Animal, Group *uuid.UUID
	Kind          string
	Measures      map[string]any
	Deleted       bool
}

func loadEvent(c fiber.Ctx, q db.Querier, id uuid.UUID) (*eventRow, error) {
	var r eventRow
	err := q.QueryRow(c, `SELECT animal_id, group_id, kind, measures, deleted_at IS NOT NULL FROM animal_events WHERE id=$1`, id).
		Scan(&r.Animal, &r.Group, &r.Kind, &r.Measures, &r.Deleted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return &r, err
}

// checkTargetGroup: a move's target group must be in the org and in the member's write scope (a move can change farm).
func checkTargetGroup(c fiber.Ctx, q db.Querier, to uuid.UUID, field string) error {
	sc, sargs := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, 3)
	if sc == "" {
		sc = "TRUE"
	}
	var ok bool
	if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM animal_groups t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc+`)`,
		append([]any{to, httpx.OrgID(c)}, sargs...)...).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return validation(map[string]string{field: "invalid"})
	}
	return nil
}

func measuresOf(vals map[string]any) (map[string]any, bool) {
	s, ok := vals["measures"].(string)
	if !ok {
		return nil, false
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(s), &m)
	if m == nil {
		m = map[string]any{}
	}
	return m, true
}

// clientMeasures drops server keys ("_…") a client sent.
func clientMeasures(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	for k := range m {
		if strings.HasPrefix(k, "_") {
			delete(m, k)
		}
	}
	return m
}

// checkLivestock runs after the values are decoded, before the write. farm is the row's farm; id is nil on create.
// For an event edit it returns the event as it was (for the head-count difference).
func checkLivestock(c fiber.Ctx, q db.Querier, e *entity, id *uuid.UUID, farm uuid.UUID, vals map[string]any, statusBefore string) (*eventRow, error) {
	switch e.table {
	case "animals":
		if g, ok := vals["group_id"].(uuid.UUID); ok {
			var gf uuid.UUID
			if err := q.QueryRow(c, `SELECT farm_id FROM animal_groups WHERE id=$1`, g).Scan(&gf); err != nil {
				return nil, err
			}
			if gf != farm {
				return nil, validation(map[string]string{"group_id": "other_farm"})
			}
		}
		for _, k := range []string{"dam_id", "sire_id"} {
			if p, ok := vals[k].(uuid.UUID); ok && id != nil && p == *id {
				return nil, validation(map[string]string{k: "invalid"})
			}
		}
		if st, ok := vals["status"].(string); ok && st != statusBefore && slices.Contains(exitStatuses, st) {
			if _, given := vals["exit_on"]; !given {
				today, err := orgToday(c, q, httpx.OrgID(c))
				if err != nil {
					return nil, err
				}
				vals["exit_on"] = today
			}
			if id != nil {
				if err := meatWithdrawalCheck(c, q, *id, vals); err != nil {
					return nil, err
				}
			}
		}
	case "production_records":
		return nil, checkProduction(c, q, id, farm, vals)
	case "grazing_moves":
		return nil, checkGrazing(c, q, id, farm, vals)
	case "animal_events":
		if id != nil {
			if err := soldThroughSale(c, q, *id); err != nil {
				return nil, err
			}
			return checkEventEdit(c, q, *id, vals)
		}
		animal, hasAnimal := vals["animal_id"].(uuid.UUID)
		_, hasGroup := vals["group_id"].(uuid.UUID)
		if !hasAnimal && !hasGroup {
			return nil, validation(map[string]string{"animal_id": "required"})
		}
		if hasAnimal && hasGroup {
			return nil, validation(map[string]string{"group_id": "not_with_animal"})
		}
		kind, _ := vals["kind"].(string)
		if kind == "sale" && hasAnimal {
			return nil, validation(map[string]string{"kind": "group_only"}) // an animal is sold through POST /v1/animal-sale
		}
		m, _ := measuresOf(vals)
		m = clientMeasures(m)
		if kind == "move" {
			to, err := uuid.Parse(str(m["to_group_id"]))
			if err != nil || !hasAnimal {
				return nil, validation(map[string]string{"measures.to_group_id": "required"})
			}
			if err := checkTargetGroup(c, q, to, "measures.to_group_id"); err != nil {
				return nil, err
			}
		}
		var ap *uuid.UUID
		if hasAnimal {
			ap = &animal
		}
		if err := prepEvent(c, q, kind, ap, vals, m); err != nil {
			return nil, err
		}
		if hasAnimal && slices.Contains(reproKinds, kind) {
			if err := stampRepro(c, q, animal, m); err != nil {
				return nil, err
			}
		}
		if hasAnimal && slices.Contains(effectKinds, kind) {
			// What this event replaces: restored when the animal's last event of this kind goes.
			var (
				g      *uuid.UUID
				w      *float64
				st     string
				exitOn *string
			)
			if err := q.QueryRow(c, `SELECT group_id, last_weight_kg::float8, status, exit_on::text FROM animals WHERE id=$1`, animal).
				Scan(&g, &w, &st, &exitOn); err != nil {
				return nil, err
			}
			switch kind {
			case "move":
				m["_from_group_id"] = g
			case "weight":
				m["_prev_weight_kg"] = w
			case "death":
				if st == "dead" { // already dead (an earlier death event or a status edit): nothing to restore to
					st = "active"
				}
				m["_prev_status"], m["_prev_exit_on"] = st, exitOn
			}
		}
		b, _ := json.Marshal(m)
		vals["measures"] = string(b)
	}
	return nil, nil
}

// checkEventEdit: kind and target are fixed after create (delete and record again to change them); server keys in
// measures are kept; a move's new target is checked like on create.
func checkEventEdit(c fiber.Ctx, q db.Querier, id uuid.UUID, vals map[string]any) (*eventRow, error) {
	old, err := loadEvent(c, q, id)
	if err != nil {
		return nil, err
	}
	if err := checkHealthEdit(c, q, id, old, vals); err != nil {
		return nil, err
	}
	for _, k := range []string{"kind", "animal_id", "group_id"} {
		if _, ok := vals[k]; ok {
			cur := map[string]any{"kind": old.Kind, "animal_id": old.Animal, "group_id": old.Group}[k]
			if !sameValue(cur, vals[k]) {
				return nil, validation(map[string]string{k: "immutable"})
			}
			delete(vals, k)
		}
	}
	if m, ok := measuresOf(vals); ok {
		m = clientMeasures(m)
		for k, v := range old.Measures {
			if strings.HasPrefix(k, "_") {
				m[k] = v
			}
		}
		if old.Kind == "move" {
			to, err := uuid.Parse(str(m["to_group_id"]))
			if err != nil {
				return nil, validation(map[string]string{"measures.to_group_id": "required"})
			}
			if err := checkTargetGroup(c, q, to, "measures.to_group_id"); err != nil {
				return nil, err
			}
		}
		b, _ := json.Marshal(m)
		vals["measures"] = string(b)
	}
	return old, nil
}

func sameValue(cur, v any) bool {
	switch x := cur.(type) {
	case string:
		s, _ := v.(string)
		return x == s
	case *uuid.UUID:
		u, ok := v.(uuid.UUID)
		return x != nil && ok && *x == u
	}
	return false
}

// soldThroughSale: a count sale made by POST /v1/animal-sale belongs to its sale: cancel the sale instead.
func soldThroughSale(c fiber.Ctx, q db.Querier, id uuid.UUID) error {
	var sold bool
	if err := q.QueryRow(c, `SELECT sale_id IS NOT NULL FROM animal_events WHERE id=$1`, id).Scan(&sold); err != nil {
		return err
	}
	if sold {
		return httpx.Err(409, "sold_through_sale", "This sale was recorded with money: cancel the sale instead")
	}
	return nil
}

func str(v any) string { s, _ := v.(string); return s }

func count(m map[string]any) int {
	f, ok := m["count"].(float64)
	if !ok || f < 0 || f != float64(int(f)) {
		return 0
	}
	return int(f)
}

// afterEvent applies an event that was created (old nil), edited (old = before) or deleted (old = before, the row now
// has deleted_at) to its animal or group.
func afterEvent(c fiber.Ctx, q db.Querier, org, by, id uuid.UUID, old *eventRow) error {
	cur, err := loadEvent(c, q, id)
	if err != nil {
		return err
	}
	if err := afterHealth(c, q, org, by, id, cur, old); err != nil {
		return err
	}
	if cur.Animal != nil {
		if slices.Contains(effectKinds, cur.Kind) {
			return recomputeAnimal(c, q, org, by, *cur.Animal, cur.Kind)
		}
		return nil
	}
	if cur.Group == nil || (cur.Kind != "birth" && cur.Kind != "death" && cur.Kind != "sale") {
		return nil
	}
	n := 0
	if !cur.Deleted {
		n = count(cur.Measures)
	}
	if old != nil && !old.Deleted {
		n -= count(old.Measures)
	}
	if cur.Kind == "death" || cur.Kind == "sale" {
		n = -n
	}
	if n == 0 {
		return nil
	}
	tag, err := q.Exec(c, `UPDATE animal_groups SET head_count=greatest(coalesce(head_count,0)+$3,0), version=version+1, updated_by=$2
		WHERE id=$1 AND deleted_at IS NULL`, *cur.Group, by, n)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return history.Record(c, q, history.Entry{OrgID: org, Entity: "animal_groups", EntityID: *cur.Group, Op: "update", By: by,
		Diff: map[string]any{"head_count_change": n, "event_id": id}, Source: "calculated"})
}

// recomputeAnimal sets what events of kind decide (weight → last_weight_kg, move → group + farm, death → status dead +
// exit_on) from the animal's live events; with none left it restores the state the first such event replaced.
func recomputeAnimal(c fiber.Ctx, q db.Querier, org, by, animal uuid.UUID, kind string) error {
	const latest = ` FROM animal_events WHERE animal_id=$1 AND kind=$2 AND deleted_at IS NULL ORDER BY date DESC, created_at DESC LIMIT 1`
	const first = ` FROM animal_events WHERE animal_id=$1 AND kind=$2 ORDER BY created_at, id LIMIT 1` // incl. deleted: the baseline
	var (
		set  string
		args []any
		diff = map[string]any{}
	)
	pick := func(liveSQL, baseSQL string, dst ...any) (bool, error) {
		err := q.QueryRow(c, `SELECT `+liveSQL+latest, animal, kind).Scan(dst...)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		err = q.QueryRow(c, `SELECT `+baseSQL+first, animal, kind).Scan(dst...)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	switch kind {
	case "weight":
		var w *float64
		if _, err := pick(`(measures->>'weight_kg')::float8`, `(measures->>'_prev_weight_kg')::float8`, &w); err != nil {
			return err
		}
		set, args, diff["last_weight_kg"] = "last_weight_kg=$3", []any{w}, w
	case "move":
		var g *uuid.UUID
		if _, err := pick(`(measures->>'to_group_id')::uuid`, `(measures->>'_from_group_id')::uuid`, &g); err != nil {
			return err
		}
		if g == nil {
			return nil // never had a group: leave as is
		}
		set, args, diff["group_id"] = "group_id=$3, farm_id=(SELECT farm_id FROM animal_groups WHERE id=$3)", []any{*g}, *g
	case "death":
		var (
			date   *string
			status *string
		)
		live, err := pick(`date::text, 'dead'::text`, `measures->>'_prev_exit_on', coalesce(measures->>'_prev_status','active')`, &date, &status)
		if err != nil {
			return err
		}
		if status == nil {
			return nil
		}
		if !live {
			// No death recorded any more: undo only if the animal is still dead (a later sale/edit wins).
			var cur string
			if err := q.QueryRow(c, `SELECT status FROM animals WHERE id=$1`, animal).Scan(&cur); err != nil {
				return err
			}
			if cur != "dead" {
				return nil
			}
		} else {
			// The first death counts when there are several.
			if err := q.QueryRow(c, `SELECT min(date)::text FROM animal_events WHERE animal_id=$1 AND kind='death' AND deleted_at IS NULL`, animal).Scan(&date); err != nil {
				return err
			}
		}
		set, args = "status=$3, exit_on=$4::date", []any{*status, date}
		diff["status"], diff["exit_on"] = *status, date
	default:
		return nil
	}
	tag, err := q.Exec(c, `UPDATE animals SET `+set+`, version=version+1, updated_by=$2 WHERE id=$1 AND deleted_at IS NULL
		AND (`+changedSQL(kind)+`)`, append([]any{animal, by}, args...)...)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return history.Record(c, q, history.Entry{OrgID: org, Entity: "animals", EntityID: animal, Op: "update", By: by,
		Diff: diff, Source: "calculated"})
}

// changedSQL: update (and bump the version) only when the value really changes.
func changedSQL(kind string) string {
	switch kind {
	case "weight":
		return "last_weight_kg IS DISTINCT FROM $3::numeric"
	case "move":
		return "group_id IS DISTINCT FROM $3::uuid"
	}
	return "status IS DISTINCT FROM $3::text OR exit_on IS DISTINCT FROM $4::date"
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
