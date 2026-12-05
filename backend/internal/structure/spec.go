package structure

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"app/internal/platform/db"
	"app/internal/platform/perm"
	"app/internal/platform/refs"
)

// typ says how a JSON value is checked and bound. Column names come only from the
// specs below, never from requests; values are always bound as parameters.
type typ int

const (
	tText     typ = iota // string, max len
	tNum                 // number > 0 (areas, m²) or null
	tInt                 // integer
	tDate                // "YYYY-MM-DD" or null
	tLookup              // lookup_values id of list, or null
	tLookups             // lookup_values ids of list
	tShape               // [[x,y],…] in canvas units, or null
	tObject              // small JSON object
	tUnit                // units.code of kind area
	tDistrict            // regions id, level district
	tFeature             // features id in the same org and farm
	tChild               // blocks/fields/plots id in the same org and farm (features only)
)

type col struct {
	name string // JSON key = SQL column
	t    typ
	list string // lookup list key / referenced table for tChild
	max  int    // text length / object bytes
}

type entity struct {
	table    string
	parent   string   // parent id column, "" for farms
	ptable   string   // parent table
	inherit  []string // ancestor id columns copied from the parent row
	cols     []col
	required []string          // JSON keys needed on create (besides parent)
	defaults map[string]string // lookup defaults by code: column → code
	sorts    []string          // allowed list sorts
	filters  map[string]typ    // allowed list filters (tLookup/tChild → uuid, tText → text)
	children []string          // tables soft-deleted with this row (they hold <table singular>_id)
}

var shapeCol = col{name: "shape", t: tShape}

var entities = map[string]*entity{
	"farms": {
		table: "farms",
		cols: []col{{"name", tText, "", 120}, {"code", tText, "", 20}, {"total_area_m2", tNum, "", 0},
			{"cultivated_area_m2", tNum, "", 0}, {"area_unit", tUnit, "", 0}, {"ownership", tLookup, "ownership", 0},
			{"established_on", tDate, "", 0}, {"canvas", tObject, "", 200}, {"district_id", tDistrict, "", 0},
			{"place_text", tText, "", 120}, {"notes", tText, "", 4000}},
		required: []string{"name"},
		sorts:    []string{"name", "created_at"},
		children: []string{"blocks", "fields", "plots", "features", "plants"},
	},
	"blocks": {
		table: "blocks", parent: "farm_id", ptable: "farms",
		cols: []col{{"name", tText, "", 120}, {"code", tText, "", 20}, {"area_m2", tNum, "", 0}, shapeCol,
			{"colour", tText, "", 9}, {"sort", tInt, "", 0}, {"notes", tText, "", 4000}},
		required: []string{"name"},
		sorts:    []string{"sort", "name", "created_at"},
		filters:  map[string]typ{"farm_id": tChild},
		children: []string{"fields", "plots", "features", "plants"},
	},
	"fields": {
		table: "fields", parent: "block_id", ptable: "blocks", inherit: []string{"farm_id"},
		cols: []col{{"name", tText, "", 120}, {"code", tText, "", 20}, {"area_m2", tNum, "", 0},
			{"soil_type", tLookup, "soil_type", 0}, {"slope", tLookup, "slope", 0}, {"drainage", tLookup, "drainage", 0},
			{"irrigation_method", tLookup, "irrigation_method", 0}, {"water_source_id", tFeature, "", 0},
			{"status", tLookup, "field_status", 0}, {"conservation_practices", tLookups, "conservation_practice", 0},
			shapeCol, {"sort", tInt, "", 0}, {"notes", tText, "", 4000}},
		required: []string{"name"},
		defaults: map[string]string{"status": "active"},
		sorts:    []string{"sort", "name", "created_at"},
		filters:  map[string]typ{"farm_id": tChild, "block_id": tChild, "status": tLookup, "soil_type": tLookup},
		children: []string{"plots", "features", "plants"},
	},
	"plots": {
		table: "plots", parent: "field_id", ptable: "fields", inherit: []string{"farm_id", "block_id"},
		cols: []col{{"name", tText, "", 120}, {"code", tText, "", 20}, {"area_m2", tNum, "", 0}, shapeCol,
			{"sort", tInt, "", 0}, {"notes", tText, "", 4000}},
		required: []string{"name"},
		sorts:    []string{"sort", "name", "created_at"},
		filters:  map[string]typ{"farm_id": tChild, "block_id": tChild, "field_id": tChild},
		children: []string{"features", "plants"},
	},
	"features": {
		table: "features", parent: "farm_id", ptable: "farms",
		cols: []col{{"name", tText, "", 120}, {"type", tLookup, "feature_type", 0}, shapeCol, {"attrs", tObject, "", 4000},
			{"block_id", tChild, "blocks", 0}, {"field_id", tChild, "fields", 0}, {"plot_id", tChild, "plots", 0},
			{"notes", tText, "", 4000}},
		required: []string{"name", "type"},
		sorts:    []string{"name", "created_at"},
		filters:  map[string]typ{"farm_id": tChild, "type": tLookup},
	},
}

func init() {
	for t, cs := range map[string][]string{"farms": {"ownership"}, "fields": {"soil_type", "slope", "drainage", "irrigation_method", "status"},
		"features": {"type"}, "plants": {"blocked_reason"}} {
		for _, c := range cs {
			refs.Declare(refs.Lookup, refs.Column{Table: t, Column: c})
		}
	}
	refs.Declare(refs.Lookup, refs.Column{Table: "fields", Column: "conservation_practices", Array: true})
	refs.Declare(refs.Catalog, refs.Column{Table: "plants", Column: "variety_id"})
	refs.Declare(refs.Catalog, refs.Column{Table: "plants", Column: "rootstock_id"})
}

func (e *entity) col(name string) (col, bool) {
	for _, c := range e.cols {
		if c.name == name {
			return c, true
		}
	}
	return col{}, false
}

// scopeCols names the columns of each table for perm.ScopeSQL.
func scopeCols(table string) perm.ScopeCols {
	switch table {
	case "farms":
		return perm.ScopeCols{Farm: "t.id"}
	case "blocks":
		return perm.ScopeCols{Farm: "t.farm_id", Block: "t.id"}
	case "fields":
		return perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.id"}
	default:
		return perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"}
	}
}

// scopeWhere limits rows to the member's scope. For reads, a scoped member also
// sees the farms and blocks that contain their scope (map breadcrumb); writes need
// the row itself in scope. Returns "TRUE" when unrestricted.
func scopeWhere(a *perm.Access, table string, read bool, next int) (string, []any) {
	if a == nil || a.IsOwner || a.Scope == nil {
		return "TRUE", nil
	}
	if read && (table == "farms" || table == "blocks") {
		s := a.Scope
		args := []any{nonNil(s.Farms), nonNil(s.Blocks), nonNil(s.Fields)}
		f, b, fl := ph(next), ph(next+1), ph(next+2)
		if table == "farms" {
			return "(t.id = ANY(" + f + ") OR t.id IN (SELECT farm_id FROM blocks WHERE id = ANY(" + b + ")) OR t.id IN (SELECT farm_id FROM fields WHERE id = ANY(" + fl + ")))", args
		}
		return "(t.farm_id = ANY(" + f + ") OR t.id = ANY(" + b + ") OR t.id IN (SELECT block_id FROM fields WHERE id = ANY(" + fl + ")))", args
	}
	sql, args := perm.ScopeSQL(a, scopeCols(table), next)
	if sql == "" {
		return "TRUE", nil
	}
	return sql, args
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// ------------------------------------------------------------------ value checks

var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// decode converts one raw JSON value to a bindable Go value. fieldErr is a short
// reason ("invalid", "too_long", …) when the value is unacceptable.
func decode(ctx context.Context, q db.Querier, org, farm uuid.UUID, c col, raw json.RawMessage) (any, string, error) {
	isNull := string(raw) == "null"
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
		if c.name == "name" && s == "" {
			return nil, "required", nil
		}
		return s, "", nil
	case tNum:
		if isNull {
			return nil, "", nil
		}
		var f float64
		if json.Unmarshal(raw, &f) != nil || f < 0 || (f == 0 && c.name != "cultivated_area_m2") || math.IsInf(f, 0) || f > 1e10 {
			return nil, "invalid", nil
		}
		return f, "", nil
	case tInt:
		var n int
		if json.Unmarshal(raw, &n) != nil || n < -1e6 || n > 1e6 {
			return nil, "invalid", nil
		}
		return n, "", nil
	case tDate:
		if isNull {
			return nil, "", nil
		}
		var s string
		if json.Unmarshal(raw, &s) != nil || !dateRe.MatchString(s) {
			return nil, "invalid", nil
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return nil, "invalid", nil
		}
		return s, "", nil
	case tShape:
		if isNull {
			return nil, "", nil
		}
		var pts [][]float64
		if json.Unmarshal(raw, &pts) != nil || len(pts) == 0 || len(pts) > 400 {
			return nil, "invalid", nil
		}
		for _, p := range pts {
			if len(p) != 2 || p[0] < 0 || p[1] < 0 || p[0] > 1e5 || p[1] > 1e5 {
				return nil, "invalid", nil
			}
		}
		b, _ := json.Marshal(pts)
		return string(b), "", nil
	case tObject:
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil || m == nil || len(raw) > c.max {
			return nil, "invalid", nil
		}
		if c.name == "canvas" {
			for _, k := range []string{"w", "h", "grid"} {
				v, ok := m[k].(float64)
				if !ok || v <= 0 || v > 1e5 {
					return nil, "invalid", nil
				}
			}
		}
		b, _ := json.Marshal(m)
		return string(b), "", nil
	case tLookups:
		var ids []uuid.UUID
		if json.Unmarshal(raw, &ids) != nil || len(ids) > 30 {
			return nil, "invalid", nil
		}
		if ids == nil {
			ids = []uuid.UUID{}
		}
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM lookup_values WHERE id = ANY($1) AND list_key=$2 AND active AND merged_into IS NULL`,
			ids, c.list).Scan(&n); err != nil {
			return nil, "", err
		}
		if n != len(ids) {
			return nil, "invalid", nil
		}
		return ids, "", nil
	}
	// remaining types are a single id/code or null
	if isNull {
		if c.name == "status" || c.name == "type" {
			return nil, "required", nil
		}
		return nil, "", nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, "invalid", nil
	}
	var ok bool
	var err error
	if c.t == tUnit {
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM units WHERE code=$1 AND kind='area' AND active)`, s).Scan(&ok)
		if err != nil || !ok {
			return nil, "invalid", err
		}
		return s, "", nil
	}
	id, perr := uuid.Parse(s)
	if perr != nil {
		return nil, "invalid", nil
	}
	switch c.t {
	case tLookup:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM lookup_values WHERE id=$1 AND list_key=$2 AND active AND merged_into IS NULL)`, id, c.list).Scan(&ok)
	case tDistrict:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM regions WHERE id=$1 AND level='district')`, id).Scan(&ok)
	case tFeature:
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM features WHERE id=$1 AND org_id=$2 AND farm_id=$3 AND deleted_at IS NULL)`, id, org, farm).Scan(&ok)
	case tChild: // c.list is a code constant (blocks/fields/plots)
		err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+c.list+` WHERE id=$1 AND org_id=$2 AND farm_id=$3 AND deleted_at IS NULL)`, id, org, farm).Scan(&ok)
	}
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "invalid", nil
	}
	return id, "", nil
}

// lookupByCode resolves a default lookup value (e.g. field_status=active).
func lookupByCode(ctx context.Context, q db.Querier, list, code string) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id)
	return id, err
}
