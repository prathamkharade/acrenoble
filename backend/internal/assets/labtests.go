package assets

import (
	"encoding/json"
	"errors"
	"math"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
)

// Soil and water lab tests on a field/plot (soil) or a water source feature (water). results is
// {test_param code: number}; listing by target_id sorted by date gives the year-on-year view.

type labTestIn struct {
	ID              opt[uuid.UUID]          `json:"id"`
	Kind            opt[string]             `json:"kind"`
	TargetType      opt[string]             `json:"target_type"`
	TargetID        opt[uuid.UUID]          `json:"target_id"`
	Date            opt[string]             `json:"date"`
	LabPartyID      opt[uuid.UUID]          `json:"lab_party_id"`
	DepthCM         opt[float64]            `json:"depth_cm"`
	Values          opt[map[string]float64] `json:"results"`
	Recommendations opt[string]             `json:"recommendations"`
	NextDue         opt[string]             `json:"next_due"`
	DeviceTime      opt[string]             `json:"device_time"`
	Notes           opt[string]             `json:"notes"`
	Version         int                     `json:"version"`
}

func (m *Module) checkTest(c fiber.Ctx, in *labTestIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if creating {
		if in.Kind.V != "soil" && in.Kind.V != "water" {
			f["kind"] = "invalid"
		} else {
			v["kind"] = in.Kind.V
		}
		table := map[string]string{"field": "fields", "plot": "plots", "feature": "features"}[in.TargetType.V]
		if table == "" || !in.TargetID.Set || in.TargetID.Null {
			f["target_type"] = "required"
		} else {
			var farm uuid.UUID
			err := q.QueryRow(c, `SELECT farm_id FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.TargetID.V, httpx.OrgID(c)).Scan(&farm)
			if errors.Is(err, pgx.ErrNoRows) {
				f["target_id"] = "invalid"
			} else if err != nil {
				return nil, err
			} else if ok, err := inScope(c, q, "farms", farm); err != nil {
				return nil, err
			} else if !ok {
				f["target_id"] = "out_of_scope"
			} else {
				v["target_type"], v["target_id"], v["farm_id"] = in.TargetType.V, in.TargetID.V, farm
			}
		}
	}
	if err := dateField(c, q, in.Date, creating, "date", f, v); err != nil {
		return nil, err
	}
	if err := ref(c, q, "parties", in.LabPartyID, false, "lab_party_id", f, v); err != nil {
		return nil, err
	}
	nonNeg(in.DepthCM, "depth_cm", 1000, f, v)
	if in.Values.Set {
		vals := map[string]float64{}
		if !in.Values.Null {
			if len(in.Values.V) > 60 {
				f["results"] = "too_long"
			}
			codes := make([]string, 0, len(in.Values.V))
			for k, x := range in.Values.V {
				if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 1e9 {
					f["results"] = "invalid"
				}
				codes = append(codes, k)
				vals[k] = x
			}
			var known int
			if err := q.QueryRow(c, `SELECT count(*) FROM lookup_values WHERE list_key='test_param' AND code = ANY($1) AND active`, codes).Scan(&known); err != nil {
				return nil, err
			}
			if known != len(codes) {
				f["results"] = "unknown_param"
			}
		}
		v["results"] = vals
	}
	text(in.Recommendations, "recommendations", 4000, f, v)
	text(in.Notes, "notes", 2000, f, v)
	optDate(in.NextDue, "next_due", f, v)
	deviceTime(in.DeviceTime, v)
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const testSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('target_name', CASE t.target_type
	WHEN 'field' THEN (SELECT name FROM fields WHERE id=t.target_id) WHEN 'plot' THEN (SELECT name FROM plots WHERE id=t.target_id)
	ELSE (SELECT name FROM features WHERE id=t.target_id) END,
	'lab_name', (SELECT name FROM parties WHERE id=t.lab_party_id))`
const testFrom = ` FROM lab_tests t`

func (m *Module) fetchTest(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, testSel, testFrom, "t.deleted_at IS NULL", id, nil)
}

var testSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"kind": {Column: "t.kind", Type: listquery.Text}, "farm_id": {Column: "t.farm_id", Type: listquery.UUID},
		"target_type": {Column: "t.target_type", Type: listquery.Text}, "target_id": {Column: "t.target_id", Type: listquery.UUID},
		"date": {Column: "t.date", Type: listquery.Time}, "next_due": {Column: "t.next_due", Type: listquery.Time}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listTests(c fiber.Ctx) error {
	return m.page(c, testSpec, testSel, testFrom, "t.org_id = $1 AND t.deleted_at IS NULL", nil)
}

func (m *Module) getTest(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchTest(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createTest(c fiber.Ctx) error {
	var in labTestIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkTest(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "lab_tests", in.ID, v)
		if err != nil {
			return nil, err
		}
		return m.fetchTest(c, tx, id)
	})
}

func (m *Module) updateTest(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in labTestIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkTest(c, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "lab_tests", id)
		if err != nil {
			return nil, err
		}
		if err := updateRow(c, tx, "lab_tests", id, in.Version, cur, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchTest(c, q, id) }); err != nil {
			return nil, err
		}
		return m.fetchTest(c, tx, id)
	}))
}

func (m *Module) deleteTest(c fiber.Ctx) error { return m.softDelete(c, "lab_tests", nil) }
