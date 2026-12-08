package work

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/stock"
)

// Health & breeding (M12-B2, RULES §16).
//
// Withdrawal: a vaccination / deworming / treatment event takes the milk (also eggs) and meat withdrawal days from
// measures.milk_withdrawal_days / meat_withdrawal_days, else from its item's label, and stores date + days in
// withdrawal_*_until (0 days = none). The animal or group keeps the latest of its live events in *_withheld_until;
// an animal's product is withheld until the later of its own and its group's date. Selling or culling an animal on
// or before its meat date needs withdrawal_override (a reason, kept in the history).
//
// Next dose: next_due_on defaults to date + the item's repeat_days; `filter[due]=true` lists the latest dose per
// animal/group, kind and item that has a next date (the farm's vaccination / deworming schedule).
//
// Breeding: service (AI or bull; females) gets expected_on = date + the species' gestation (incubation for birds).
// The animal's status and expected_birth_on follow its latest pregnancy check / birth / dry-off: pregnant check →
// pregnant (expected = the check's expected_on, else the latest service's), open check or birth → active, dry-off
// → dry. Only animals on the farm (active/dry/pregnant) change. A birth on an animal creates the offspring listed in
// measures.offspring [{tag, sex, name, breed_id}] in the dam's group with dam and sire (latest service) filled in;
// deleting the birth removes them unless they have their own records.
//
// Stock: an event with item_id and qty issues qty of the item (FIFO cost); editing or deleting it returns what was
// issued and issues again. What was issued is stamped in measures (_issued_item, _issued_qty, _issued_cost).

var (
	withdrawKinds = []string{"vaccination", "deworming", "treatment"}
	reproKinds    = []string{"pregnancy_check", "birth", "dry_off"}
	femaleKinds   = []string{"service", "pregnancy_check", "birth", "dry_off"}
)

// DueSQL (alias t = animal_events; also used by the dose_due alert): the event is the latest of its target, kind and item, has a next dose and its target is still on the farm.
const DueSQL = `(t.next_due_on IS NOT NULL AND NOT EXISTS (SELECT 1 FROM animal_events l WHERE l.deleted_at IS NULL
	AND l.kind=t.kind AND l.item_id IS NOT DISTINCT FROM t.item_id AND l.animal_id IS NOT DISTINCT FROM t.animal_id
	AND l.group_id IS NOT DISTINCT FROM t.group_id AND (l.date > t.date OR (l.date = t.date AND l.created_at > t.created_at)))
	AND (t.animal_id IS NULL OR EXISTS (SELECT 1 FROM animals a WHERE a.id=t.animal_id AND a.deleted_at IS NULL
		AND a.status NOT IN ('sold','dead','culled')))
	AND (t.group_id IS NULL OR EXISTS (SELECT 1 FROM animal_groups g WHERE g.id=t.group_id AND g.deleted_at IS NULL
		AND g.closed_on IS NULL)))`

// intMeasure validates measures[k] as a whole number in [lo, hi] when present.
func intMeasure(m map[string]any, k string, lo, hi int) (int, bool, error) {
	v, ok := m[k]
	if !ok || v == nil {
		return 0, false, nil
	}
	f, isNum := v.(float64)
	if !isNum || f < float64(lo) || f > float64(hi) || f != float64(int(f)) {
		return 0, false, validation(map[string]string{"measures." + k: "invalid"})
	}
	return int(f), true, nil
}

func checkHealthMeasures(m map[string]any) error {
	for _, k := range []string{"milk_withdrawal_days", "meat_withdrawal_days"} {
		if _, _, err := intMeasure(m, k, 0, 365); err != nil {
			return err
		}
	}
	if v, ok := m["method"]; ok && v != nil && !slices.Contains([]string{"ai", "bull"}, str(v)) {
		return validation(map[string]string{"measures.method": "invalid"})
	}
	if v, ok := m["sire_text"]; ok && v != nil {
		if t, isStr := v.(string); !isStr || len([]rune(t)) > 80 {
			return validation(map[string]string{"measures.sire_text": "invalid"})
		}
	}
	return nil
}

func addDays(date string, n int) string {
	d, _ := time.Parse("2006-01-02", date)
	return d.AddDate(0, 0, n).Format("2006-01-02")
}

// gestationDays: the species' gestation (or incubation) days for an animal; 0 when unknown.
func gestationDays(c fiber.Ctx, q db.Querier, animal uuid.UUID) (int, error) {
	var n *int
	err := q.QueryRow(c, `SELECT coalesce((s.attrs->>'gestation_days')::int, (s.attrs->>'incubation_days')::int)
		FROM animals a JOIN catalog_items s ON s.id=a.species_id WHERE a.id=$1`, animal).Scan(&n)
	if err != nil || n == nil {
		return 0, err
	}
	return *n, nil
}

type offspringIn struct {
	Tag     string     `json:"tag"`
	Sex     string     `json:"sex"`
	Name    string     `json:"name"`
	BreedID *uuid.UUID `json:"breed_id"`
}

// parseOffspring validates measures.offspring of a birth (at most 20 young per birth).
func parseOffspring(c fiber.Ctx, q db.Querier, org uuid.UUID, m map[string]any) ([]offspringIn, error) {
	raw, ok := m["offspring"]
	if !ok || raw == nil {
		return nil, nil
	}
	b, _ := json.Marshal(raw)
	var list []offspringIn
	if json.Unmarshal(b, &list) != nil || len(list) > 20 {
		return nil, validation(map[string]string{"measures.offspring": "invalid"})
	}
	seen := map[string]bool{}
	for i := range list {
		o := &list[i]
		o.Tag, o.Name = strings.TrimSpace(o.Tag), strings.TrimSpace(o.Name)
		if o.Tag == "" || len([]rune(o.Tag)) > 40 || len([]rune(o.Name)) > 120 || !slices.Contains([]string{"f", "m"}, o.Sex) ||
			seen[strings.ToLower(o.Tag)] {
			return nil, validation(map[string]string{"measures.offspring": "invalid"})
		}
		seen[strings.ToLower(o.Tag)] = true
		if o.BreedID != nil {
			var ok bool
			if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM catalog_items WHERE id=$1 AND kind='breed' AND merged_into IS NULL
				AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending'))))`, *o.BreedID, org).Scan(&ok); err != nil {
				return nil, err
			}
			if !ok {
				return nil, validation(map[string]string{"measures.offspring": "invalid"})
			}
		}
	}
	return list, nil
}

// prepEvent checks and fills a new event's health/breeding fields (create path; vals and m are the decoded body).
func prepEvent(c fiber.Ctx, q db.Querier, kind string, animal *uuid.UUID, vals, m map[string]any) error {
	if err := checkHealthMeasures(m); err != nil {
		return err
	}
	date, _ := vals["date"].(string)
	if slices.Contains(femaleKinds, kind) && animal != nil {
		var sex string
		if err := q.QueryRow(c, `SELECT sex FROM animals WHERE id=$1`, *animal).Scan(&sex); err != nil {
			return err
		}
		if sex != "f" {
			return validation(map[string]string{"animal_id": "not_female"})
		}
	}
	switch kind {
	case "service":
		if animal == nil {
			return validation(map[string]string{"animal_id": "required"})
		}
		if s := str(m["sire_id"]); s != "" {
			sid, err := uuid.Parse(s)
			var ok bool
			if err == nil {
				err = q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM animals WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL AND sex='m')`,
					sid, httpx.OrgID(c)).Scan(&ok)
				if err != nil {
					return err
				}
			}
			if !ok || sid == *animal {
				return validation(map[string]string{"measures.sire_id": "invalid"})
			}
		}
		if _, given := vals["expected_on"]; !given && date != "" {
			n, err := gestationDays(c, q, *animal)
			if err != nil {
				return err
			}
			if n > 0 {
				vals["expected_on"] = addDays(date, n)
			}
		}
	case "pregnancy_check":
		if r := str(vals["result"]); r != "pregnant" && r != "open" {
			return validation(map[string]string{"result": "pregnant_or_open"})
		}
	case "birth":
		if animal == nil {
			if _, has := m["offspring"]; has {
				return validation(map[string]string{"measures.offspring": "animal_only"})
			}
			return nil
		}
		if _, err := parseOffspring(c, q, httpx.OrgID(c), m); err != nil {
			return err
		}
	}
	if slices.Contains(withdrawKinds, kind) {
		if _, given := vals["next_due_on"]; !given && date != "" {
			if item, ok := vals["item_id"].(uuid.UUID); ok {
				var rep *int
				if err := q.QueryRow(c, `SELECT repeat_days FROM items WHERE id=$1`, item).Scan(&rep); err != nil {
					return err
				}
				if rep != nil {
					vals["next_due_on"] = addDays(date, *rep)
				}
			}
		}
	}
	return nil
}

// stampRepro records what a pregnancy check / birth / dry-off replaces, for when the animal's last one goes.
func stampRepro(c fiber.Ctx, q db.Querier, animal uuid.UUID, m map[string]any) error {
	var (
		st  string
		exp *string
	)
	if err := q.QueryRow(c, `SELECT status, expected_birth_on::text FROM animals WHERE id=$1`, animal).Scan(&st, &exp); err != nil {
		return err
	}
	if !slices.Contains([]string{"active", "dry", "pregnant"}, st) {
		st = "active"
	}
	m["_prev_status"], m["_prev_expected_birth_on"] = st, exp
	return nil
}

// checkHealthEdit: event edits keep the rules of create (pregnancy result, measures; a service's expected birth
// follows its date unless given).
func checkHealthEdit(c fiber.Ctx, q db.Querier, id uuid.UUID, old *eventRow, vals map[string]any) error {
	if m, ok := measuresOf(vals); ok {
		if err := checkHealthMeasures(m); err != nil {
			return err
		}
	}
	if r, ok := vals["result"]; ok && old.Kind == "pregnancy_check" && str(r) != "pregnant" && str(r) != "open" {
		return validation(map[string]string{"result": "pregnant_or_open"})
	}
	if d, ok := vals["date"].(string); ok && old.Kind == "service" && old.Animal != nil {
		if _, given := vals["expected_on"]; !given {
			n, err := gestationDays(c, q, *old.Animal)
			if err != nil {
				return err
			}
			if n > 0 {
				vals["expected_on"] = addDays(d, n)
			}
		}
	}
	return nil
}

// afterHealth applies the B2 effects of an event created (old nil), edited or deleted.
func afterHealth(c fiber.Ctx, q db.Querier, org, by, id uuid.UUID, cur, old *eventRow) error {
	if slices.Contains(withdrawKinds, cur.Kind) {
		if _, err := q.Exec(c, `UPDATE animal_events e SET
				withdrawal_milk_until = e.date + nullif(coalesce((e.measures->>'milk_withdrawal_days')::int,
					(SELECT milk_withdrawal_days FROM items WHERE id=e.item_id), 0), 0),
				withdrawal_meat_until = e.date + nullif(coalesce((e.measures->>'meat_withdrawal_days')::int,
					(SELECT meat_withdrawal_days FROM items WHERE id=e.item_id), 0), 0)
			WHERE e.id=$1`, id); err != nil {
			return err
		}
		if err := recomputeWithheld(c, q, org, by, cur.Animal, cur.Group); err != nil {
			return err
		}
		if err := rewithhold(c, q, org, by, cur.Animal, cur.Group); err != nil { // milk/eggs already recorded (B3)
			return err
		}
	}
	if err := syncEventStock(c, q, org, by, id); err != nil {
		return err
	}
	if cur.Animal == nil {
		return nil
	}
	if cur.Kind == "birth" {
		switch {
		case old == nil && !cur.Deleted:
			if err := createOffspring(c, q, org, by, id, *cur.Animal); err != nil {
				return err
			}
		case cur.Deleted:
			if err := removeOffspring(c, q, org, by, id); err != nil {
				return err
			}
		}
	}
	if cur.Kind == "service" || slices.Contains(reproKinds, cur.Kind) {
		return recomputeRepro(c, q, org, by, []uuid.UUID{*cur.Animal})
	}
	return nil
}

// recomputeWithheld sets an animal's or group's withheld-until dates from its live events.
func recomputeWithheld(c fiber.Ctx, q db.Querier, org, by uuid.UUID, animal, group *uuid.UUID) error {
	table, col, id := "animals", "animal_id", animal
	if animal == nil {
		table, col, id = "animal_groups", "group_id", group
	}
	if id == nil {
		return nil
	}
	var milk, meat *string
	err := q.QueryRow(c, `UPDATE `+table+` t SET milk_withheld_until=w.milk, meat_withheld_until=w.meat, version=t.version+1, updated_by=$2
		FROM (SELECT max(withdrawal_milk_until) AS milk, max(withdrawal_meat_until) AS meat FROM animal_events
		      WHERE `+col+`=$1 AND deleted_at IS NULL) w
		WHERE t.id=$1 AND (t.milk_withheld_until IS DISTINCT FROM w.milk OR t.meat_withheld_until IS DISTINCT FROM w.meat)
		RETURNING milk_withheld_until::text, meat_withheld_until::text`, *id, by).Scan(&milk, &meat)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return history.Record(c, q, history.Entry{OrgID: org, Entity: table, EntityID: *id, Op: "update", By: by,
		Diff: map[string]any{"milk_withheld_until": milk, "meat_withheld_until": meat}, Source: "calculated"})
}

// reproSQL sets status and expected birth of the animals $1 from their latest live pregnancy check / birth / dry-off.
const reproSQL = `UPDATE animals a SET
		status = CASE l.kind WHEN 'dry_off' THEN 'dry' WHEN 'birth' THEN 'active'
			ELSE CASE WHEN l.result='pregnant' THEN 'pregnant' ELSE 'active' END END,
		expected_birth_on = (SELECT CASE WHEN p.kind='pregnancy_check' AND p.result='pregnant' THEN coalesce(p.expected_on,
				(SELECT s.expected_on FROM animal_events s WHERE s.animal_id=p.animal_id AND s.kind='service' AND s.deleted_at IS NULL
				 AND s.date <= p.date ORDER BY s.date DESC, s.created_at DESC LIMIT 1)) END
			FROM animal_events p WHERE p.animal_id=a.id AND p.kind IN ('pregnancy_check','birth') AND p.deleted_at IS NULL
			ORDER BY p.date DESC, p.created_at DESC LIMIT 1),
		version = a.version+1, updated_by=$2
	FROM (SELECT DISTINCT ON (animal_id) animal_id, kind, result FROM animal_events
	      WHERE animal_id = ANY($1) AND kind IN ('pregnancy_check','birth','dry_off') AND deleted_at IS NULL
	      ORDER BY animal_id, date DESC, created_at DESC) l
	WHERE a.id=l.animal_id AND a.status IN ('active','dry','pregnant')`

// recomputeRepro: animals with a live pregnancy check / birth / dry-off follow the latest (reproSQL); one with none
// left goes back to the state its first such event replaced.
func recomputeRepro(c fiber.Ctx, q db.Querier, org, by uuid.UUID, animals []uuid.UUID) error {
	type before struct {
		status string
		exp    *string
	}
	snap := func() (map[uuid.UUID]before, error) {
		rows, err := q.Query(c, `SELECT id, status, expected_birth_on::text FROM animals WHERE id = ANY($1)`, animals)
		if err != nil {
			return nil, err
		}
		out := map[uuid.UUID]before{}
		for rows.Next() {
			var id uuid.UUID
			var b before
			if err := rows.Scan(&id, &b.status, &b.exp); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = b
		}
		rows.Close()
		return out, rows.Err()
	}
	var was map[uuid.UUID]before
	single := len(animals) == 1
	if single {
		var err error
		if was, err = snap(); err != nil {
			return err
		}
	}
	if _, err := q.Exec(c, reproSQL, animals, by); err != nil {
		return err
	}
	// Baseline for animals with no live repro event (only when one was deleted: a single-animal call).
	if single {
		if _, err := q.Exec(c, `UPDATE animals a SET status=coalesce(f.measures->>'_prev_status','active'),
				expected_birth_on=(f.measures->>'_prev_expected_birth_on')::date, version=a.version+1, updated_by=$2
			FROM (SELECT measures FROM animal_events WHERE animal_id=$1 AND kind IN ('pregnancy_check','birth','dry_off')
			      ORDER BY created_at, id LIMIT 1) f
			WHERE a.id=$1 AND a.status IN ('active','dry','pregnant')
			  AND NOT EXISTS (SELECT 1 FROM animal_events WHERE animal_id=$1 AND kind IN ('pregnancy_check','birth','dry_off')
			                  AND deleted_at IS NULL)
			  AND (a.status IS DISTINCT FROM coalesce(f.measures->>'_prev_status','active')
			       OR a.expected_birth_on IS DISTINCT FROM (f.measures->>'_prev_expected_birth_on')::date)`, animals[0], by); err != nil {
			return err
		}
		now, err := snap()
		if err != nil {
			return err
		}
		for id, b := range now {
			p := was[id]
			if p.status != b.status || !sameDate(p.exp, b.exp) {
				if err := history.Record(c, q, history.Entry{OrgID: org, Entity: "animals", EntityID: id, Op: "update", By: by,
					Diff: map[string]any{"status": b.status, "expected_birth_on": b.exp}, Source: "calculated"}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func sameDate(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// createOffspring adds the young of a birth event to the dam's group.
func createOffspring(c fiber.Ctx, q db.Querier, org, by, event, dam uuid.UUID) error {
	var (
		m    map[string]any
		date string
	)
	if err := q.QueryRow(c, `SELECT measures, date::text FROM animal_events WHERE id=$1`, event).Scan(&m, &date); err != nil {
		return err
	}
	list, err := parseOffspring(c, q, org, m)
	if err != nil || len(list) == 0 {
		return err
	}
	var sire *uuid.UUID
	var sireText string
	sm := map[string]any{}
	var semen *string
	err = q.QueryRow(c, `SELECT e.measures, (SELECT name FROM items WHERE id=e.item_id) FROM animal_events e
		WHERE e.animal_id=$1 AND e.kind='service' AND e.deleted_at IS NULL AND e.date <= $2::date
		ORDER BY e.date DESC, e.created_at DESC LIMIT 1`, dam, date).Scan(&sm, &semen)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if s, e := uuid.Parse(str(sm["sire_id"])); e == nil {
		sire = &s
	}
	sireText = str(sm["sire_text"])
	if sireText == "" && semen != nil && sire == nil {
		sireText = *semen
	}
	ids := make([]uuid.UUID, 0, len(list))
	for _, o := range list {
		var id uuid.UUID
		err := q.QueryRow(c, `INSERT INTO animals(org_id, farm_id, group_id, species_id, breed_id, tag, name, sex, born_on, dam_id,
				sire_id, sire_text, origin, created_by, updated_by)
			SELECT org_id, farm_id, group_id, species_id, coalesce($2, breed_id), $3, $4, $5, $6::date, id, $7, $8, 'born', $9, $9
			FROM animals WHERE id=$1 RETURNING id`, dam, o.BreedID, o.Tag, o.Name, o.Sex, date, sire, sireText, by).Scan(&id)
		if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
			return &httpx.APIError{Status: 409, Code: "already_exists", Message: "Tag " + o.Tag + " is already used by an animal on the farm",
				Fields: map[string]string{"measures.offspring": "tag_taken"}}
		}
		if err != nil {
			return err
		}
		if err := history.Record(c, q, history.Entry{OrgID: org, Entity: "animals", EntityID: id, Op: "create", By: by,
			Diff: map[string]any{"tag": o.Tag, "sex": o.Sex, "dam_id": dam, "birth_event_id": event}, Source: "calculated"}); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	_, err = q.Exec(c, `UPDATE animal_events SET offspring_ids=$2 WHERE id=$1`, event, ids)
	return err
}

// removeOffspring soft-deletes the young a deleted birth created, unless one has records of its own.
func removeOffspring(c fiber.Ctx, q db.Querier, org, by, event uuid.UUID) error {
	var ids []uuid.UUID
	if err := q.QueryRow(c, `SELECT offspring_ids FROM animal_events WHERE id=$1`, event).Scan(&ids); err != nil || len(ids) == 0 {
		return err
	}
	var used bool
	if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM animal_events WHERE animal_id = ANY($1) AND deleted_at IS NULL)
		OR EXISTS(SELECT 1 FROM animals WHERE (dam_id = ANY($1) OR sire_id = ANY($1)) AND deleted_at IS NULL)`, ids).Scan(&used); err != nil {
		return err
	}
	if used {
		return httpx.Err(409, "offspring_in_use", "The young of this birth have records of their own; delete those first")
	}
	if _, err := q.Exec(c, `UPDATE animals SET deleted_at=now(), version=version+1, updated_by=$2 WHERE id = ANY($1) AND deleted_at IS NULL`,
		ids, by); err != nil {
		return err
	}
	for _, id := range ids {
		if err := history.Record(c, q, history.Entry{OrgID: org, Entity: "animals", EntityID: id, Op: "delete", By: by,
			Diff: map[string]any{"birth_event_id": event}, Source: "calculated"}); err != nil {
			return err
		}
	}
	return nil
}

// syncEventStock issues an event's item (qty in the item's unit) and keeps the stock in step with edits/deletes.
func syncEventStock(c fiber.Ctx, q db.Querier, org, by, id uuid.UUID) error {
	var (
		item    *uuid.UUID
		qty     *float64
		date    string
		deleted bool
		m       map[string]any
	)
	if err := q.QueryRow(c, `SELECT item_id, qty::float8, date::text, deleted_at IS NOT NULL, measures FROM animal_events WHERE id=$1`, id).
		Scan(&item, &qty, &date, &deleted, &m); err != nil {
		return err
	}
	var wantItem *uuid.UUID
	var wantQty float64
	if !deleted && item != nil && qty != nil && *qty > 0 {
		wantItem, wantQty = item, *qty
	}
	hadItem, _ := uuid.Parse(str(m["_issued_item"]))
	hadQty, _ := m["_issued_qty"].(float64)
	if wantItem != nil && hadItem == *wantItem && hadQty == wantQty {
		return nil
	}
	if wantItem == nil && hadItem == uuid.Nil {
		return nil
	}
	if hadItem != uuid.Nil && hadQty > 0 {
		var unit *float64
		if cost, ok := m["_issued_cost"].(float64); ok {
			u := cost / hadQty
			unit = &u
		}
		if _, err := stock.Post(c, q, org, by, stock.Move{ItemID: hadItem, Kind: "return", Qty: hadQty, UnitCost: unit,
			RefEntity: "animal_events", RefID: &id, Date: date}); err != nil {
			return err
		}
	}
	stamp := map[string]any{"_issued_item": nil, "_issued_qty": nil, "_issued_cost": nil}
	if wantItem != nil {
		unit, err := stock.Post(c, q, org, by, stock.Move{ItemID: *wantItem, Kind: "issue", Qty: wantQty,
			RefEntity: "animal_events", RefID: &id, Date: date})
		if err != nil {
			return err
		}
		stamp["_issued_item"], stamp["_issued_qty"] = *wantItem, wantQty
		if unit != nil {
			stamp["_issued_cost"] = *unit * wantQty
		}
	}
	b, _ := json.Marshal(stamp)
	_, err := q.Exec(c, `UPDATE animal_events SET measures = jsonb_strip_nulls(measures || $2::jsonb) WHERE id=$1`, id, string(b))
	return err
}

// meatWithdrawalCheck: selling or culling an animal on or before its meat withdrawal date needs a reason.
func meatWithdrawalCheck(c fiber.Ctx, q db.Querier, animal uuid.UUID, vals map[string]any) error {
	st, _ := vals["status"].(string)
	if st != "sold" && st != "culled" {
		return nil
	}
	var until *string
	var reason string
	if err := q.QueryRow(c, `SELECT greatest(a.meat_withheld_until, g.meat_withheld_until)::text, a.withdrawal_override
		FROM animals a LEFT JOIN animal_groups g ON g.id=a.group_id WHERE a.id=$1`, animal).Scan(&until, &reason); err != nil {
		return err
	}
	exitOn, _ := vals["exit_on"].(string)
	if until == nil || exitOn > *until {
		return nil
	}
	if r, ok := vals["withdrawal_override"].(string); ok {
		reason = r
	}
	if reason == "" {
		return &httpx.APIError{Status: 422, Code: "meat_withdrawal",
			Message: "This animal is in a meat withdrawal period until " + *until + ": give a reason to sell or cull it",
			Fields:  map[string]string{"withdrawal_override": "required"}}
	}
	return nil
}
