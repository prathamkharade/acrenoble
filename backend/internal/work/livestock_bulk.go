package work

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
	"app/internal/stock"
)

// Animal by animal at any size (RULES §16): a flock of 20,000 hens can be kept per bird like plants in a plot. One
// request works on many animals of one group with set-based SQL, the way the plot grid's bulk mark does for plants:
//
//	POST /v1/animal-bulk/:group_id {action: add | event | status, …}
//
// add: numbered tags prefix + zero-padded number (width = digits of the last number, at least 3), one INSERT.
// event: one event per selected animal (animal_ids, or every animal still on the farm in the group when omitted);
// move and death change the animals by the same rules as single events. status: sold / culled / missing / back on
// the farm (death goes through an event so it stays in the history). Each call is one history entry on the group.

// maxBulk guards one request (memory and statement time), not the flock: send several requests for more.
const maxBulk = 1_000_000

var bulkEventKinds = []string{"heat", "pregnancy_check", "dry_off", "vaccination", "deworming", "treatment", "illness",
	"injury", "vet_visit", "move", "death", "note"}

var bulkStatuses = []string{"active", "dry", "pregnant", "sold", "culled", "missing"}

type bulkCtl struct {
	Action     string      `json:"action"`
	AnimalIDs  []uuid.UUID `json:"animal_ids"`
	Prefix     string      `json:"prefix"`
	First      int64       `json:"first"`
	Count      int64       `json:"count"`
	Width      int         `json:"width"` // digits of the number part; at least those of the last number (and 3)
	DeviceTime *time.Time  `json:"device_time"`
}

func (m *Module) animalBulk(c fiber.Ctx) error {
	gid, err := idParam(c)
	if err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := c.Bind().Body(&raw); err != nil || raw == nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	var in bulkCtl
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &in); err != nil {
		return validation(map[string]string{"action": "invalid"})
	}
	a := perm.FromCtx(c)
	if in.Action == "status" && !a.Can("livestock.edit") {
		return perm.ErrDenied
	}
	if in.AnimalIDs != nil && (len(in.AnimalIDs) == 0 || len(in.AnimalIDs) > maxBulk) {
		return validation(map[string]string{"animal_ids": "invalid"})
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	gj, err := m.fetch(c, tx, entities["animal_groups"], gid, false) // in the org and the member's write scope
	if err != nil {
		return err
	}
	var g struct {
		FarmID    uuid.UUID `json:"farm_id"`
		SpeciesID uuid.UUID `json:"species_id"`
	}
	_ = json.Unmarshal(gj, &g)
	// Only the fields of each action are decoded by the entity specs; control keys are left out.
	pick := func(keys ...string) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		for _, k := range keys {
			if v, ok := raw[k]; ok {
				out[k] = v
			}
		}
		return out
	}
	known := map[string][]string{
		"add":    {"species_id", "breed_id", "sex", "born_on", "born_on_est", "origin"},
		"event":  {"kind", "date", "measures", "qty", "party_id", "result", "notes", "item_id", "next_due_on"},
		"status": {"status", "exit_on", "exit_reason", "withdrawal_override"},
	}
	fields, ok := known[in.Action]
	if !ok {
		return validation(map[string]string{"action": "invalid"})
	}
	ctl := []string{"action", "animal_ids", "prefix", "first", "count", "width", "device_time", "version"}
	for k := range raw {
		if !slices.Contains(fields, k) && !slices.Contains(ctl, k) {
			return validation(map[string]string{k: "unknown"})
		}
	}
	var (
		n    int64
		diff = map[string]any{"bulk": in.Action}
	)
	switch in.Action {
	case "add":
		vals, err := m.values(c, tx, entities["animals"], pick(fields...), true)
		if err != nil {
			return err
		}
		n, err = bulkAdd(c, tx, org, by, gid, g.FarmID, g.SpeciesID, in, vals, diff)
		if err != nil {
			return err
		}
	case "event":
		vals, err := m.values(c, tx, entities["animal_events"], pick(fields...), true)
		if err != nil {
			return err
		}
		n, err = bulkEvent(c, tx, org, by, gid, in, vals, diff)
		if err != nil {
			return err
		}
	case "status":
		vals, err := m.values(c, tx, entities["animals"], pick(fields...), true)
		if err != nil {
			return err
		}
		n, err = bulkStatus(c, tx, org, by, gid, in, vals, diff)
		if err != nil {
			return err
		}
	}
	diff["count"] = n
	if in.AnimalIDs != nil && len(in.AnimalIDs) <= 500 {
		diff["animal_ids"] = in.AnimalIDs
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "animal_groups", EntityID: gid, Op: "update", By: by,
		Diff: diff, DeviceTime: in.DeviceTime}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	out := fiber.Map{"changed": n}
	for _, k := range []string{"first_tag", "last_tag"} {
		if v, ok := diff[k]; ok {
			out[k] = v
		}
	}
	return c.JSON(out)
}

// selectSQL: the animals a bulk event/status works on ($1 group, $2 org, $3 ids or NULL = all on the farm).
const selectSQL = `a.group_id=$1 AND a.org_id=$2 AND a.deleted_at IS NULL AND a.status NOT IN ('sold','dead','culled')
	AND ($3::uuid[] IS NULL OR a.id = ANY($3))`

func ids(in bulkCtl) any {
	if in.AnimalIDs == nil {
		return nil
	}
	return in.AnimalIDs
}

func bulkAdd(c fiber.Ctx, q db.Querier, org, by, gid, farm, species uuid.UUID, in bulkCtl, vals map[string]any, diff map[string]any) (int64, error) {
	bad := map[string]string{}
	prefix := strings.TrimSpace(in.Prefix)
	if prefix == "" || len([]rune(prefix)) > 30 {
		bad["prefix"] = "invalid"
	}
	if in.Count < 1 || in.Count > maxBulk {
		bad["count"] = "invalid"
	}
	if in.First < 0 || in.First > 1_000_000_000 {
		bad["first"] = "invalid"
	}
	if sx, ok := vals["sex"]; !ok || sx == nil {
		bad["sex"] = "required"
	}
	if len(bad) > 0 {
		return 0, validation(bad)
	}
	last := in.First + in.Count - 1
	if in.Width < 0 || in.Width > 12 {
		return 0, validation(map[string]string{"width": "invalid"})
	}
	width := max(3, len(strconv.FormatInt(last, 10)), in.Width)
	tag := func(n int64) string {
		s := strconv.FormatInt(n, 10)
		return prefix + strings.Repeat("0", width-len(s)) + s
	}
	if len([]rune(tag(last))) > 40 {
		return 0, validation(map[string]string{"prefix": "too_long"})
	}
	if v, ok := vals["species_id"].(uuid.UUID); ok {
		species = v
	}
	origin := "born"
	if v, ok := vals["origin"].(string); ok {
		origin = v
	}
	est, _ := vals["born_on_est"].(bool)
	tagRes, err := q.Exec(c, `INSERT INTO animals(org_id, farm_id, group_id, species_id, breed_id, tag, sex, born_on, born_on_est,
			origin, created_by, updated_by, device_time)
		SELECT $1, $2, $3, $4, $5, $6 || lpad(n::text, $7, '0'), $8, $9::date, $10, $11, $12, $12, $13
		FROM generate_series($14::bigint, $15::bigint) n`,
		org, farm, gid, species, vals["breed_id"], prefix, width, vals["sex"], vals["born_on"], est, origin, by, in.DeviceTime,
		in.First, last)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return 0, httpx.Err(409, "already_exists", "Some of these tags are already used by animals on the farm")
	}
	if err != nil {
		return 0, err
	}
	diff["first_tag"], diff["last_tag"] = tag(in.First), tag(last)
	return tagRes.RowsAffected(), nil
}

func bulkEvent(c fiber.Ctx, q db.Querier, org, by, gid uuid.UUID, in bulkCtl, vals map[string]any, diff map[string]any) (int64, error) {
	kind, _ := vals["kind"].(string)
	if kind == "" {
		return 0, validation(map[string]string{"kind": "required"})
	}
	if !slices.Contains(bulkEventKinds, kind) {
		return 0, validation(map[string]string{"kind": "not_bulk"}) // weight, birth, service: one animal at a time
	}
	if _, ok := vals["date"]; !ok {
		today, err := orgToday(c, q, org)
		if err != nil {
			return 0, err
		}
		vals["date"] = today
	}
	meas, _ := measuresOf(vals)
	meas = clientMeasures(meas)
	if err := prepEvent(c, q, kind, nil, vals, meas); err != nil {
		return 0, err
	}
	// Withdrawal days are the same for every animal of the call (item label unless given in measures).
	var milkDays, meatDays int
	if slices.Contains(withdrawKinds, kind) {
		var lm, lt *int
		if item, ok := vals["item_id"].(uuid.UUID); ok {
			if err := q.QueryRow(c, `SELECT milk_withdrawal_days, meat_withdrawal_days FROM items WHERE id=$1`, item).Scan(&lm, &lt); err != nil {
				return 0, err
			}
		}
		for _, x := range []struct {
			k   string
			lbl *int
			dst *int
		}{{"milk_withdrawal_days", lm, &milkDays}, {"meat_withdrawal_days", lt, &meatDays}} {
			if n, ok, _ := intMeasure(meas, x.k, 0, 365); ok {
				*x.dst = n
			} else if x.lbl != nil {
				*x.dst = *x.lbl
			}
		}
	}
	female := ""
	if slices.Contains(femaleKinds, kind) {
		female = " AND a.sex='f'"
	}
	if kind == "move" {
		t, err := uuid.Parse(str(meas["to_group_id"]))
		if err != nil {
			return 0, validation(map[string]string{"measures.to_group_id": "required"})
		}
		if err := checkTargetGroup(c, q, t, "measures.to_group_id"); err != nil {
			return 0, err
		}
		diff["to_group_id"] = t
	}
	mb, _ := json.Marshal(meas)
	res, _ := vals["result"].(string)
	notes, _ := vals["notes"].(string)
	rows, err := q.Query(c, `INSERT INTO animal_events(org_id, farm_id, animal_id, date, kind, measures, qty, party_id, result, notes,
			created_by, updated_by, device_time, item_id, next_due_on, withdrawal_milk_until, withdrawal_meat_until)
		SELECT $2, a.farm_id, a.id, $4::date, $5, $6::jsonb || CASE
				WHEN $5='move' THEN jsonb_build_object('_from_group_id', a.group_id)
				WHEN $5='death' THEN jsonb_build_object('_prev_status', CASE WHEN a.status='dead' THEN 'active' ELSE a.status END,
					'_prev_exit_on', a.exit_on)
				WHEN $5 IN ('pregnancy_check','birth','dry_off') THEN jsonb_build_object('_prev_status',
					CASE WHEN a.status IN ('active','dry','pregnant') THEN a.status ELSE 'active' END,
					'_prev_expected_birth_on', a.expected_birth_on)
				ELSE '{}'::jsonb END,
			$7, $8, $9, $10, $11, $11, $12, $13, $14::date,
			$4::date + nullif($15::int, 0), $4::date + nullif($16::int, 0)
		FROM animals a WHERE `+selectSQL+female+` RETURNING id, animal_id`,
		gid, org, ids(in), vals["date"], kind, string(mb), vals["qty"], vals["party_id"], res, notes, by, in.DeviceTime,
		vals["item_id"], vals["next_due_on"], milkDays, meatDays)
	if err != nil {
		return 0, err
	}
	var animals, events []uuid.UUID
	for rows.Next() {
		var ev, id uuid.UUID
		if err := rows.Scan(&ev, &id); err != nil {
			rows.Close()
			return 0, err
		}
		events, animals = append(events, ev), append(animals, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	diff["kind"], diff["date"] = kind, vals["date"]
	if err := bulkHealth(c, q, org, by, kind, vals, animals, events, milkDays+meatDays > 0, diff); err != nil {
		return 0, err
	}
	if milkDays > 0 { // milk/eggs already recorded for the group and its animals (B3)
		if err := rewithhold(c, q, org, by, nil, &gid); err != nil {
			return 0, err
		}
	}
	switch kind {
	case "move": // same rule as recomputeAnimal: the latest move by date decides
		_, err = q.Exec(c, `UPDATE animals a SET group_id=l.to_group, farm_id=g.farm_id, version=a.version+1, updated_by=$2
			FROM (SELECT DISTINCT ON (animal_id) animal_id, (measures->>'to_group_id')::uuid AS to_group FROM animal_events
			      WHERE animal_id = ANY($1) AND kind='move' AND deleted_at IS NULL ORDER BY animal_id, date DESC, created_at DESC) l
			JOIN animal_groups g ON g.id=l.to_group
			WHERE a.id=l.animal_id AND a.group_id IS DISTINCT FROM l.to_group`, animals, by)
	case "death": // the first death counts
		_, err = q.Exec(c, `UPDATE animals a SET status='dead', exit_on=d.day, version=a.version+1, updated_by=$2
			FROM (SELECT animal_id, min(date) AS day FROM animal_events WHERE animal_id = ANY($1) AND kind='death'
			      AND deleted_at IS NULL GROUP BY animal_id) d
			WHERE a.id=d.animal_id AND (a.status<>'dead' OR a.exit_on IS DISTINCT FROM d.day)`, animals, by)
	}
	return int64(len(animals)), err
}

func bulkStatus(c fiber.Ctx, q db.Querier, org, by, gid uuid.UUID, in bulkCtl, vals map[string]any, diff map[string]any) (int64, error) {
	st, _ := vals["status"].(string)
	if st == "" {
		return 0, validation(map[string]string{"status": "required"})
	}
	if !slices.Contains(bulkStatuses, st) {
		return 0, validation(map[string]string{"status": "not_bulk"}) // dead: record a death event
	}
	exitOn := vals["exit_on"]
	if slices.Contains(exitStatuses, st) {
		if exitOn == nil {
			today, err := orgToday(c, q, org)
			if err != nil {
				return 0, err
			}
			exitOn = today
		}
	} else {
		exitOn = nil
	}
	// Meat withdrawal (RULES §16): selling / culling animals still inside it needs a reason, kept on each of them.
	override, _ := vals["withdrawal_override"].(string)
	if st == "sold" || st == "culled" {
		var n int64
		if err := q.QueryRow(c, `SELECT count(*) FROM animals a LEFT JOIN animal_groups g ON g.id=a.group_id
			WHERE `+selectSQL+` AND greatest(a.meat_withheld_until, g.meat_withheld_until) >= $4::date`, gid, org, ids(in), exitOn).Scan(&n); err != nil {
			return 0, err
		}
		if n > 0 && override == "" {
			return 0, &httpx.APIError{Status: 422, Code: "meat_withdrawal",
				Message: strconv.FormatInt(n, 10) + " of these animals are in a meat withdrawal period: give a reason to sell or cull them",
				Fields:  map[string]string{"withdrawal_override": "required"}}
		}
		if n > 0 {
			diff["withdrawal_override"], diff["in_withdrawal"] = override, n
		}
	}
	tag, err := q.Exec(c, `UPDATE animals a SET status=$4, exit_on=$5::date, exit_reason=coalesce($6, a.exit_reason),
			withdrawal_override = CASE WHEN $9 <> '' AND greatest(a.meat_withheld_until,
				(SELECT meat_withheld_until FROM animal_groups WHERE id=a.group_id)) >= $5::date THEN $9 ELSE a.withdrawal_override END,
			version=a.version+1, updated_by=$7, device_time=coalesce($8, a.device_time)
		WHERE `+selectSQL, gid, org, ids(in), st, exitOn, vals["exit_reason"], by, in.DeviceTime, override)
	diff["status"], diff["exit_on"] = st, exitOn
	return tag.RowsAffected(), err
}

// bulkHealth applies the B2 effects of one bulk event call: withheld dates, pregnancy / dry status, one stock issue
// for every dose (qty per animal), stamped on each event so a later edit or delete of one event moves only its share.
func bulkHealth(c fiber.Ctx, q db.Querier, org, by uuid.UUID, kind string, vals map[string]any, animals, events []uuid.UUID,
	withdrawal bool, diff map[string]any) error {
	if len(animals) == 0 {
		return nil
	}
	if withdrawal {
		if _, err := q.Exec(c, `UPDATE animals a SET milk_withheld_until=greatest(a.milk_withheld_until, e.withdrawal_milk_until),
				meat_withheld_until=greatest(a.meat_withheld_until, e.withdrawal_meat_until), version=a.version+1, updated_by=$2
			FROM animal_events e WHERE e.id = ANY($1) AND a.id=e.animal_id
			  AND (e.withdrawal_milk_until > coalesce(a.milk_withheld_until, '-infinity') OR e.withdrawal_meat_until > coalesce(a.meat_withheld_until, '-infinity'))`,
			events, by); err != nil {
			return err
		}
	}
	if slices.Contains(reproKinds, kind) {
		if err := recomputeRepro(c, q, org, by, animals); err != nil {
			return err
		}
	}
	item, ok := vals["item_id"].(uuid.UUID)
	qty, _ := vals["qty"].(float64)
	if !ok || qty <= 0 {
		return nil
	}
	date, _ := vals["date"].(string)
	total := qty * float64(len(events))
	unit, err := stock.Post(c, q, org, by, stock.Move{ItemID: item, Kind: "issue", Qty: total, RefEntity: "animal_events",
		RefID: &events[0], Date: date, Notes: "bulk " + strconv.Itoa(len(events))})
	if err != nil {
		return err
	}
	stamp := map[string]any{"_issued_item": item, "_issued_qty": qty}
	if unit != nil {
		stamp["_issued_cost"] = *unit * qty
	}
	b, _ := json.Marshal(stamp)
	diff["issued_qty"] = total
	_, err = q.Exec(c, `UPDATE animal_events SET measures = measures || $2::jsonb WHERE id = ANY($1)`, events, string(b))
	return err
}
