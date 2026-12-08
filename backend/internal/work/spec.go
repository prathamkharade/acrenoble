package work

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"app/internal/platform/db"
	"app/internal/platform/refs"
)

// typ says how a JSON value is checked and bound. Column names come only from the
// specs below, never from requests; values are always bound as parameters.
type typ int

const (
	tText     typ = iota // string, max len
	tNum                 // number ≥ 0 or null
	tInt                 // integer in [min,max] or null
	tDate                // "YYYY-MM-DD" or null
	tTime                // RFC 3339 or null
	tBool                // true/false
	tEnum                // one of opts
	tLookup              // lookup_values id of list
	tCatalog             // catalog_items id visible to the org, kind in opts
	tObject              // small JSON object
	tUser                // users id of an active member of the org
	tBatch               // crop_batches id in the org
	tActivity            // activities id in the org
	tSOP                 // knowledge id (SOP/protocol) in the org
	tFeature             // features id in the org (shed / coop / pasture)
	tGroup               // animal_groups id in the org
	tAnimal              // animals id in the org
	tParty               // parties id in the org
	tItem                // items id in the org (drug / vaccine / semen)
	tRation              // ration lines [{item_id, qty, unit, per_head}] (schedules on a group)
)

type col struct {
	name     string // JSON key = SQL column
	t        typ
	list     string   // lookup list key
	opts     []string // enum values / catalogue kinds
	min, max int      // int range; text length / object bytes
}

// placeCols are the target columns every work row carries (farm required, the rest derived).
var placeCols = []string{"farm_id", "block_id", "field_id", "plot_id", "plant_id"}

type entity struct {
	table    string
	module   string // perm module
	parent   string // "batch_id" for rows under a crop batch, else ""
	target   string // lowest place level required: "farm" (any place), "field" (field or plot), "" = optional (defaults to parent's farm)
	maxLevel string // most specific place allowed ("farm" for crop_batches)
	cols     []col
	required []string
	todayCol string // date column defaulted to the org's today
	sorts    map[string]sortDef
	defSort  string
	filters  map[string]filterDef
	search   bool     // has a `search` tsvector
	fuzzy    string   // trigram column
	owners   []string // visibility=assigned: rows where one of these columns is me
	children []string // tables soft-deleted with this row (they hold batch_id)
}

type sortDef struct {
	expr string
	kind int // 0 text, 1 time, 2 int
}

type filterDef struct {
	col  string
	kind int // 0 text, 1 uuid, 2 time, 3 bool, 4 int
}

var (
	priorities = []string{"low", "normal", "high", "urgent"}
	sources    = []string{"measured", "estimated", "sensor", "import", "calculated"}
	notesCol   = col{name: "notes", t: tText, max: 4000}
	sourceCol  = col{name: "source", t: tEnum, opts: sources}
	placeFilt  = map[string]filterDef{"farm_id": {"t.farm_id", 1}, "block_id": {"t.block_id", 1}, "field_id": {"t.field_id", 1},
		"plot_id": {"t.plot_id", 1}, "plant_id": {"t.plant_id", 1}}
)

// anyPlace is withPlace for activities: a place filter matches any place of a multi-place record
// (activity_places = the row's own place + activity_targets), not only the first.
func anyPlace(m map[string]filterDef) map[string]filterDef {
	out := map[string]filterDef{}
	for k := range placeFilt {
		out[k] = filterDef{"ARRAY(SELECT ap." + k + " FROM activity_places ap WHERE ap.activity_id = t.id)", 5}
	}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func withPlace(m map[string]filterDef) map[string]filterDef {
	out := map[string]filterDef{}
	for k, v := range placeFilt {
		out[k] = v
	}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// priorityRank sorts priorities by weight, not alphabetically.
const priorityRank = `array_position(ARRAY['low','normal','high','urgent'], t.priority)`

// dueSort puts undated tasks last.
const dueSort = `coalesce(t.due_at, '9999-12-31T00:00:00Z'::timestamptz)`

var entities = map[string]*entity{
	"crop_batches": {
		table: "crop_batches", module: "crops", target: "farm", maxLevel: "farm",
		cols: []col{{name: "name", t: tText, max: 120}, {name: "crop_id", t: tCatalog, opts: []string{"crop"}},
			{name: "variety_id", t: tCatalog, opts: []string{"variety"}}, {name: "season", t: tLookup, list: "season"},
			{name: "year", t: tInt, min: 1950, max: 2200}, {name: "start_date", t: tDate},
			{name: "planting_method", t: tLookup, list: "planting_method"}, {name: "expected_harvest", t: tDate},
			{name: "end_date", t: tDate}, {name: "status", t: tEnum, opts: []string{"planned", "active", "harvesting", "closed"}},
			{name: "perennial", t: tBool}, {name: "planting_material", t: tObject, max: 2000},
			{name: "expected_yield_kg", t: tNum}, {name: "target_yield_kg", t: tNum}, {name: "fodder_item_id", t: tItem}, notesCol},
		required: []string{"crop_id"},
		todayCol: "start_date",
		sorts:    map[string]sortDef{"start_date": {"t.start_date", 1}, "name": {"t.name", 0}, "updated_at": {"t.updated_at", 1}},
		defSort:  "-start_date",
		filters: map[string]filterDef{"farm_id": {"t.farm_id", 1}, "crop_id": {"t.crop_id", 1}, "variety_id": {"t.variety_id", 1},
			"season": {"t.season", 1}, "year": {"t.year", 4}, "status": {"t.status", 0}, "fodder": {"(t.fodder_item_id IS NOT NULL)", 3}},
		search:   true,
		fuzzy:    "t.name",
		children: []string{"batch_areas", "stage_logs"},
	},
	"batch_areas": {
		table: "batch_areas", module: "crops", parent: "batch_id", target: "field", maxLevel: "plot",
		cols:    []col{{name: "area_m2", t: tNum}, {name: "plant_count", t: tInt, min: 0, max: 10_000_000}},
		sorts:   map[string]sortDef{"created_at": {"t.created_at", 1}},
		defSort: "created_at",
		filters: withPlace(map[string]filterDef{"batch_id": {"t.batch_id", 1}}),
	},
	"stage_logs": {
		table: "stage_logs", module: "crops", parent: "batch_id", target: "", maxLevel: "plant",
		cols: []col{{name: "stage", t: tLookup, list: "growth_stage"}, {name: "date", t: tDate},
			{name: "condition", t: tInt, min: 0, max: 4}, {name: "measures", t: tObject, max: 2000}, sourceCol, notesCol},
		required: []string{"stage"},
		todayCol: "date",
		sorts:    map[string]sortDef{"date": {"t.date", 1}, "updated_at": {"t.updated_at", 1}},
		defSort:  "-date",
		filters:  withPlace(map[string]filterDef{"batch_id": {"t.batch_id", 1}, "stage": {"t.stage", 1}, "date": {"t.date", 2}}),
		owners:   []string{"created_by"},
	},
	"schedules": {
		table: "schedules", module: "activities", target: "farm", maxLevel: "plant",
		cols: []col{{name: "title", t: tText, max: 200}, {name: "type", t: tLookup, list: "activity_type"},
			{name: "priority", t: tEnum, opts: priorities}, {name: "assignee_id", t: tUser}, {name: "crop_batch_id", t: tBatch},
			{name: "rrule", t: tObject, max: 500}, {name: "next_run", t: tDate}, {name: "until_date", t: tDate},
			{name: "active", t: tBool}, {name: "animal_group_id", t: tGroup}, {name: "ration", t: tRation}, notesCol},
		required: []string{"title", "type", "rrule"},
		todayCol: "next_run",
		sorts:    map[string]sortDef{"title": {"t.title", 0}, "next_run": {"t.next_run", 1}, "updated_at": {"t.updated_at", 1}},
		defSort:  "next_run",
		filters: withPlace(map[string]filterDef{"type": {"t.type", 1}, "assignee_id": {"t.assignee_id", 1}, "active": {"t.active", 3},
			"animal_group_id": {"t.animal_group_id", 1}}),
		search: true,
		fuzzy:  "t.title",
		owners: []string{"assignee_id", "created_by"},
	},
	"activities": {
		table: "activities", module: "activities", target: "farm", maxLevel: "plant",
		cols: []col{{name: "type", t: tLookup, list: "activity_type"}, {name: "title", t: tText, max: 200},
			{name: "crop_batch_id", t: tBatch}, {name: "assignee_id", t: tUser}, {name: "priority", t: tEnum, opts: priorities},
			{name: "due_at", t: tTime}, {name: "status", t: tEnum, opts: []string{"todo", "in_progress", "done", "cancelled", "blocked"}},
			{name: "done_at", t: tTime}, {name: "chem", t: tObject, max: 4000}, {name: "sop_id", t: tSOP},
			{name: "animal_group_id", t: tGroup}, sourceCol, notesCol},
		required: []string{"type"},
		sorts: map[string]sortDef{"due_at": {dueSort, 1}, "priority": {priorityRank, 2}, "updated_at": {"t.updated_at", 1},
			"created_at": {"t.created_at", 1}},
		defSort: "due_at",
		filters: anyPlace(map[string]filterDef{"status": {"t.status", 0}, "type": {"t.type", 1}, "assignee_id": {"t.assignee_id", 1},
			"priority": {"t.priority", 0}, "due_at": {"t.due_at", 2}, "crop_batch_id": {"t.crop_batch_id", 1},
			"schedule_id": {"t.schedule_id", 1}, "done_at": {"t.done_at", 2}, "animal_group_id": {"t.animal_group_id", 1}}),
		search: true,
		fuzzy:  "t.title",
		owners: []string{"assignee_id", "created_by"},
	},
	"observations": {
		table: "observations", module: "observations", target: "farm", maxLevel: "plant",
		cols: []col{{name: "date", t: tDate},
			{name: "kind", t: tEnum, opts: []string{"pest", "disease", "weed", "nutrient", "health", "growth", "flowering", "fruit", "damage", "weather"}},
			{name: "subject_id", t: tCatalog, opts: []string{"pest", "disease", "weed"}}, {name: "severity", t: tInt, min: 0, max: 4},
			{name: "count", t: tInt, min: 0, max: 100_000_000}, {name: "measures", t: tObject, max: 2000},
			{name: "crop_batch_id", t: tBatch}, {name: "follow_up_id", t: tActivity}, {name: "open", t: tBool}, sourceCol, notesCol},
		required: []string{"kind"},
		todayCol: "date",
		sorts:    map[string]sortDef{"date": {"t.date", 1}, "updated_at": {"t.updated_at", 1}},
		defSort:  "-date",
		filters: withPlace(map[string]filterDef{"kind": {"t.kind", 0}, "subject_id": {"t.subject_id", 1}, "severity": {"t.severity", 4},
			"date": {"t.date", 2}, "open": {"t.open", 3}, "crop_batch_id": {"t.crop_batch_id", 1}}),
		search: true,
		owners: []string{"created_by"},
	},
	// ---- livestock (M12, RULES §16): farm-level rows, reference data for every member who can view the module.
	"animal_groups": {
		table: "animal_groups", module: "livestock", target: "farm", maxLevel: "farm",
		cols: []col{{name: "kind", t: tEnum, opts: []string{"herd", "flock", "pen", "batch"}},
			{name: "species_id", t: tCatalog, opts: []string{"species"}}, {name: "name", t: tText, max: 120},
			{name: "purpose", t: tLookup, list: "animal_purpose"}, {name: "feature_id", t: tFeature},
			{name: "started_on", t: tDate}, {name: "closed_on", t: tDate},
			{name: "head_count", t: tInt, min: 0, max: 10_000_000}, notesCol},
		required: []string{"kind", "species_id", "name"},
		todayCol: "started_on",
		sorts:    map[string]sortDef{"name": {"t.name", 0}, "started_on": {"t.started_on", 1}, "updated_at": {"t.updated_at", 1}},
		defSort:  "name",
		filters: map[string]filterDef{"farm_id": {"t.farm_id", 1}, "species_id": {"t.species_id", 1}, "purpose": {"t.purpose", 1},
			"kind": {"t.kind", 0}, "feature_id": {"t.feature_id", 1}, "open": {"(t.closed_on IS NULL)", 3}},
		search: true,
		fuzzy:  "t.name",
	},
	"animals": {
		table: "animals", module: "livestock", target: "farm", maxLevel: "farm",
		cols: []col{{name: "group_id", t: tGroup}, {name: "species_id", t: tCatalog, opts: []string{"species"}},
			{name: "breed_id", t: tCatalog, opts: []string{"breed"}}, {name: "tag", t: tText, max: 40},
			{name: "name", t: tText, max: 120}, {name: "sex", t: tEnum, opts: []string{"f", "m"}},
			{name: "born_on", t: tDate}, {name: "born_on_est", t: tBool}, {name: "dam_id", t: tAnimal}, {name: "sire_id", t: tAnimal},
			{name: "sire_text", t: tText, max: 80}, {name: "origin", t: tEnum, opts: []string{"born", "bought", "gift"}},
			{name: "entry_party_id", t: tParty}, {name: "entry_price", t: tNum},
			{name: "status", t: tEnum, opts: animalStatuses}, {name: "exit_on", t: tDate},
			{name: "exit_reason", t: tLookup, list: "animal_exit_reason"}, {name: "last_weight_kg", t: tNum},
			{name: "withdrawal_override", t: tText, max: 300}, notesCol},
		required: []string{"tag", "sex", "species_id"},
		sorts: map[string]sortDef{"tag": {"t.tag", 0}, "name": {"t.name", 0}, "born_on": {"t.born_on", 1},
			"updated_at": {"t.updated_at", 1}, "expected_birth_on": {"t.expected_birth_on", 1}},
		defSort: "tag",
		filters: map[string]filterDef{"farm_id": {"t.farm_id", 1}, "species_id": {"t.species_id", 1}, "breed_id": {"t.breed_id", 1},
			"group_id": {"t.group_id", 1}, "status": {"t.status", 0}, "sex": {"t.sex", 0}, "born_on": {"t.born_on", 2},
			"dam_id": {"t.dam_id", 1}, "expected_birth_on": {"t.expected_birth_on", 2}},
		search: true,
		fuzzy:  "t.tag",
	},
	"animal_events": {
		table: "animal_events", module: "livestock", target: "farm", maxLevel: "farm",
		cols: []col{{name: "animal_id", t: tAnimal}, {name: "group_id", t: tGroup}, {name: "date", t: tDate},
			{name: "kind", t: tEnum, opts: eventKinds}, {name: "measures", t: tObject, max: 2000}, {name: "qty", t: tNum},
			{name: "party_id", t: tParty}, {name: "result", t: tText, max: 200}, {name: "activity_id", t: tActivity},
			{name: "item_id", t: tItem}, {name: "expected_on", t: tDate}, {name: "next_due_on", t: tDate}, notesCol},
		required: []string{"kind"},
		todayCol: "date",
		sorts: map[string]sortDef{"date": {"t.date", 1}, "updated_at": {"t.updated_at", 1},
			"next_due_on": {"t.next_due_on", 1}},
		defSort: "-date",
		filters: map[string]filterDef{"farm_id": {"t.farm_id", 1}, "animal_id": {"t.animal_id", 1}, "group_id": {"t.group_id", 1},
			"kind": {"t.kind", 0}, "date": {"t.date", 2}, "item_id": {"t.item_id", 1}, "next_due_on": {"t.next_due_on", 2},
			"due": {dueSQL, 3}},
		search: true,
	},
}

// production_records (M12-B3): target, date and product are fixed once recorded; withheld and lot_id are the server's.
func init() {
	entities["production_records"] = &entity{
		table: "production_records", module: "livestock", target: "farm", maxLevel: "farm",
		cols: []col{{name: "animal_id", t: tAnimal}, {name: "group_id", t: tGroup}, {name: "date", t: tDate},
			{name: "session", t: tEnum, opts: []string{"am", "pm", "day"}},
			{name: "product", t: tEnum, opts: []string{"milk", "eggs", "meat", "wool", "manure"}},
			{name: "qty", t: tNum}, {name: "unit", t: tText, max: 10}, {name: "rejected", t: tNum},
			{name: "quality", t: tObject, max: 2000}, notesCol},
		required: []string{"product", "qty"},
		todayCol: "date",
		sorts:    map[string]sortDef{"date": {"t.date", 1}, "updated_at": {"t.updated_at", 1}},
		defSort:  "-date",
		filters: map[string]filterDef{"farm_id": {"t.farm_id", 1}, "animal_id": {"t.animal_id", 1}, "group_id": {"t.group_id", 1},
			"product": {"t.product", 0}, "session": {"t.session", 0}, "date": {"t.date", 2}, "lot_id": {"t.lot_id", 1},
			"withheld": {"t.withheld", 3}},
		search: true,
	}
}

// grazing_moves (M12-B4): a group on a field (place) or a pasture feature; group and place are fixed once recorded.
func init() {
	entities["grazing_moves"] = &entity{
		table: "grazing_moves", module: "livestock", target: "farm", maxLevel: "field",
		cols: []col{{name: "group_id", t: tGroup}, {name: "feature_id", t: tFeature}, {name: "in_on", t: tDate},
			{name: "out_on", t: tDate}, {name: "head_count", t: tInt, min: 0, max: 10_000_000}, notesCol},
		required: []string{"group_id"},
		todayCol: "in_on",
		sorts:    map[string]sortDef{"in_on": {"t.in_on", 1}, "updated_at": {"t.updated_at", 1}},
		defSort:  "-in_on",
		filters: map[string]filterDef{"farm_id": {"t.farm_id", 1}, "group_id": {"t.group_id", 1}, "field_id": {"t.field_id", 1},
			"feature_id": {"t.feature_id", 1}, "in_on": {"t.in_on", 2}, "open": {"(t.out_on IS NULL)", 3}},
		search: true,
	}
}

var (
	animalStatuses = []string{"active", "dry", "pregnant", "sold", "dead", "culled", "missing"}
	exitStatuses   = []string{"sold", "dead", "culled"}
	eventKinds     = []string{"weight", "heat", "service", "pregnancy_check", "birth", "dry_off", "vaccination", "deworming",
		"treatment", "illness", "injury", "vet_visit", "move", "death", "note", "sale"}
)

func init() {
	for t, cs := range map[string][]string{"crop_batches": {"season", "planting_method"}, "stage_logs": {"stage"},
		"schedules": {"type"}, "activities": {"type"}, "animal_groups": {"purpose"}, "animals": {"exit_reason"}} {
		for _, c := range cs {
			refs.Declare(refs.Lookup, refs.Column{Table: t, Column: c})
		}
	}
	for t, cs := range map[string][]string{"crop_batches": {"crop_id", "variety_id"}, "observations": {"subject_id"},
		"animal_groups": {"species_id"}, "animals": {"species_id", "breed_id"}} {
		for _, c := range cs {
			refs.Declare(refs.Catalog, refs.Column{Table: t, Column: c})
		}
	}
}

func (e *entity) col(name string) (col, bool) {
	for _, c := range e.cols {
		if c.name == name {
			return c, true
		}
	}
	return col{}, false
}

var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// decode converts one raw JSON value to a bindable Go value. The string result is a
// short reason ("invalid", "too_long", "required") when the value is unacceptable.
func decode(ctx context.Context, q db.Querier, org uuid.UUID, c col, raw json.RawMessage) (any, string, error) {
	if string(raw) == "null" {
		switch c.t {
		case tText, tEnum, tBool, tObject, tRation:
			return nil, "invalid", nil
		case tLookup:
			if c.name == "type" || c.name == "stage" {
				return nil, "required", nil
			}
		case tCatalog:
			if c.name == "crop_id" || c.name == "species_id" {
				return nil, "required", nil
			}
		}
		return nil, "", nil
	}
	switch c.t {
	case tText:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, "invalid", nil
		}
		s = strings.TrimSpace(s)
		if len([]rune(s)) > c.max {
			return nil, "too_long", nil
		}
		return s, "", nil
	case tNum:
		var f float64
		if json.Unmarshal(raw, &f) != nil || f < 0 || math.IsInf(f, 0) || f > 1e12 || (c.name == "area_m2" && f == 0) {
			return nil, "invalid", nil
		}
		return f, "", nil
	case tInt:
		var n int
		if json.Unmarshal(raw, &n) != nil || n < c.min || n > c.max {
			return nil, "invalid", nil
		}
		return n, "", nil
	case tDate:
		var s string
		if json.Unmarshal(raw, &s) != nil || !dateRe.MatchString(s) {
			return nil, "invalid", nil
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return nil, "invalid", nil
		}
		return s, "", nil
	case tTime:
		var t time.Time
		if json.Unmarshal(raw, &t) != nil || t.Year() < 1950 || t.Year() > 2200 {
			return nil, "invalid", nil
		}
		return t, "", nil
	case tBool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return nil, "invalid", nil
		}
		return b, "", nil
	case tEnum:
		var s string
		if json.Unmarshal(raw, &s) != nil || !slices.Contains(c.opts, s) {
			return nil, "invalid", nil
		}
		return s, "", nil
	case tObject:
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil || m == nil || len(raw) > c.max {
			return nil, "invalid", nil
		}
		if c.name == "rrule" {
			if _, err := parseRule(m); err != nil {
				return nil, "invalid", nil
			}
		}
		b, _ := json.Marshal(m)
		return string(b), "", nil
	case tRation:
		return decodeRation(ctx, q, org, raw)
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, "invalid", nil
	}
	id, perr := uuid.Parse(s)
	if perr != nil {
		return nil, "invalid", nil
	}
	var ok bool
	var err error
	switch c.t {
	case tLookup:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM lookup_values WHERE id=$1 AND list_key=$2 AND active AND merged_into IS NULL)`, id, c.list).Scan(&ok)
	case tCatalog: // same visibility as GET /v1/catalog: approved, or this org's private/pending items
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM catalog_items WHERE id=$1 AND kind = ANY($3) AND merged_into IS NULL
			AND reg_status <> 'banned' AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending'))))`, id, org, c.opts).Scan(&ok)
	case tUser:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM memberships WHERE user_id=$1 AND org_id=$2 AND active AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tBatch:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM crop_batches WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tActivity:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM activities WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tSOP:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM knowledge WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tFeature:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM features WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tGroup:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM animal_groups WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tAnimal:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM animals WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tItem:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM items WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	case tParty:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM parties WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, id, org).Scan(&ok)
	}
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "invalid", nil
	}
	return id, "", nil
}
