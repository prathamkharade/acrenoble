package work

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/approvals"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
	"app/internal/stock"
)

// Chemical safety (RULES §2, §6): an activity whose chem names a product is a chemical
// application. On every write the server checks the product (visible, not banned, a
// crop-protection kind), the dose against the catalogue maximum, PPE before it is done,
// that no harvest is planned inside its PHI, and asks for approval when a
// chemical_application rule applies. A harvest is blocked while a done spray's PHI runs
// on an overlapping place; other work is blocked while its REI runs. Each block says why.

var chemKinds = []string{"pesticide", "fungicide", "herbicide", "bio_input", "fertilizer"}

// overlap: two rows' places overlap when one is an ancestor of (or equal to) the other.
// Multi-place records compare every place of each (activity_places: the row's own place + activity_targets).
const overlap = `EXISTS (SELECT 1 FROM activity_places sp, activity_places hp WHERE sp.activity_id = s.id AND hp.activity_id = h.id
	AND sp.farm_id = hp.farm_id AND (sp.block_id IS NULL OR hp.block_id IS NULL OR sp.block_id = hp.block_id)
	AND (sp.field_id IS NULL OR hp.field_id IS NULL OR sp.field_id = hp.field_id)
	AND (sp.plot_id IS NULL OR hp.plot_id IS NULL OR sp.plot_id = hp.plot_id)
	AND (sp.plant_id IS NULL OR hp.plant_id IS NULL OR sp.plant_id = hp.plant_id))`

func blocked(code, msg string, fields map[string]string) error {
	return &httpx.APIError{Status: 422, Code: code, Message: msg, Fields: fields}
}

// afterActivity runs the chemical checks, approval request and stock issue for an
// activity just written in tx. chemChanged: the write set chem (or created the row).
func afterActivity(ctx context.Context, tx pgx.Tx, a *perm.Access, org, id uuid.UUID, chemChanged bool) error {
	var typ, status, approval string
	var chemRaw []byte
	var whenAt time.Time
	err := tx.QueryRow(ctx, `SELECT lv.code, t.status, t.approval_status, t.chem, coalesce(t.done_at, t.due_at, now())
		FROM activities t JOIN lookup_values lv ON lv.id=t.type WHERE t.id=$1 AND t.org_id=$2`, id, org).
		Scan(&typ, &status, &approval, &chemRaw, &whenAt)
	if err != nil {
		return err
	}
	var chem map[string]any
	_ = json.Unmarshal(chemRaw, &chem)
	_, isSpray := chem["product_id"]
	if isSpray && status != "cancelled" {
		if err := checkChem(ctx, tx, a, org, id, chem, status, approval, chemChanged); err != nil {
			return err
		}
	}
	if typ == "harvest" && status != "cancelled" {
		if err := checkPHI(ctx, tx, org, id, whenAt); err != nil {
			return err
		}
	}
	if !isSpray && (status == "in_progress" || status == "done") {
		if err := checkREI(ctx, tx, org, id, whenAt); err != nil {
			return err
		}
	}
	if err := stock.SyncActivity(ctx, tx, org, id, a.UserID); err != nil {
		return err
	}
	return syncLines(ctx, tx, org, a.UserID, id, false)
}

func num(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

func checkChem(ctx context.Context, tx pgx.Tx, a *perm.Access, org, id uuid.UUID, chem map[string]any, status, approval string, changed bool) error {
	pid, err := uuid.Parse(fmt.Sprint(chem["product_id"]))
	if err != nil {
		return validation(map[string]string{"chem.product_id": "invalid"})
	}
	var name, regStatus string
	var attrsRaw []byte
	err = tx.QueryRow(ctx, `SELECT name, reg_status, attrs FROM catalog_items WHERE id=$1 AND kind = ANY($3) AND merged_into IS NULL
		AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending')))`, pid, org, chemKinds).Scan(&name, &regStatus, &attrsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return validation(map[string]string{"chem.product_id": "invalid"})
	}
	if err != nil {
		return err
	}
	if regStatus == "banned" {
		return blocked("product_banned", name+" is banned and cannot be applied", map[string]string{"chem.product_id": "banned"})
	}
	var attrs map[string]any
	_ = json.Unmarshal(attrsRaw, &attrs)
	if dose, ok := num(chem["dose"]); ok {
		if dose <= 0 {
			return validation(map[string]string{"chem.dose": "invalid"})
		}
		if max, ok := num(attrs["dose_max"]); ok && dose > max {
			return blocked("dose_above_max", fmt.Sprintf("Dose %g is above the label maximum %g %v for %s", dose, max, attrs["dose_unit"], name),
				map[string]string{"chem.dose": "above_max"})
		}
	}
	// Label PHI/REI are copied onto the record so later label edits don't rewrite history.
	fill := map[string]any{}
	for _, k := range []string{"phi_days", "rei_hours"} {
		if _, ok := chem[k]; !ok {
			if v, ok := num(attrs[k]); ok {
				fill[k] = v
				chem[k] = v
			}
		}
	}
	if len(fill) > 0 {
		b, _ := json.Marshal(fill)
		if _, err := tx.Exec(ctx, `UPDATE activities SET chem = chem || $2::jsonb WHERE id=$1`, id, b); err != nil {
			return err
		}
	}
	if status == "done" && chem["ppe_confirmed"] != true {
		return blocked("ppe_required", "Confirm protective gear (PPE) was worn before marking this spray done",
			map[string]string{"chem.ppe_confirmed": "required"})
	}
	// A harvest planned (open) on an overlapping place inside the PHI window.
	if phi, ok := num(chem["phi_days"]); ok && phi > 0 {
		var hdue time.Time
		var sprayAt time.Time
		err := tx.QueryRow(ctx, `SELECT h.due_at, coalesce(s.done_at, s.due_at, now()) FROM activities s, activities h
			JOIN lookup_values lv ON lv.id=h.type
			WHERE s.id=$1 AND h.org_id=$2 AND h.id<>s.id AND h.deleted_at IS NULL AND lv.code='harvest'
			  AND h.status IN ('todo','in_progress','blocked') AND h.due_at IS NOT NULL
			  AND h.due_at >= coalesce(s.done_at, s.due_at, now()) AND h.due_at < coalesce(s.done_at, s.due_at, now()) + make_interval(days => $3::int)
			  AND `+overlap+` ORDER BY h.due_at LIMIT 1`, id, org, int(phi)).Scan(&hdue, &sprayAt)
		if err == nil {
			return blocked("harvest_in_phi", fmt.Sprintf("A harvest is planned on %s, inside the %d-day waiting period (PHI) of %s. Move the harvest to %s or later, or choose another product.",
				hdue.Format("2006-01-02"), int(phi), name, sprayAt.AddDate(0, 0, int(phi)).Format("2006-01-02")),
				map[string]string{"chem.product_id": "harvest_in_phi", "safe_from": sprayAt.AddDate(0, 0, int(phi)).Format("2006-01-02")})
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if changed && approval != "approved" {
		pending, err := approvals.Request(ctx, tx, a, approvals.Req{Kind: "chemical_application", EntityType: "activities", EntityID: id,
			Summary: "Spray: " + name})
		if err != nil {
			return err
		}
		approval = "none"
		if pending {
			approval = "pending"
		}
		if _, err := tx.Exec(ctx, `UPDATE activities SET approval_status=$2 WHERE id=$1`, id, approval); err != nil {
			return err
		}
	}
	if (status == "done" || status == "in_progress") && (approval == "pending" || approval == "rejected") {
		return blocked("approval_pending", "This spray needs approval before it can start", map[string]string{"status": "approval_pending"})
	}
	return nil
}

// checkPHI blocks a harvest while a done spray's PHI runs on an overlapping place.
func checkPHI(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, at time.Time) error {
	var product string
	var sprayed time.Time
	var phi int
	err := tx.QueryRow(ctx, `SELECT coalesce(ci.name, 'a chemical'), s.done_at AT TIME ZONE z.tz, (s.chem->>'phi_days')::numeric::int
		FROM (SELECT co.timezone AS tz FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$2) z,
		  activities h, activities s LEFT JOIN catalog_items ci ON ci.id = (s.chem->>'product_id')::uuid
		WHERE h.id=$1 AND s.org_id=$2 AND s.id<>h.id AND s.deleted_at IS NULL AND s.status='done' AND s.done_at IS NOT NULL
		  AND s.chem ? 'product_id' AND jsonb_typeof(s.chem->'phi_days')='number'
		  -- in org-local days (a harvest planned for today at 18:00 is inside the PHI of a spray done today at 19:00)
		  AND (s.done_at AT TIME ZONE z.tz)::date <= ($3::timestamptz AT TIME ZONE z.tz)::date
		  AND ($3::timestamptz AT TIME ZONE z.tz)::date < (s.done_at AT TIME ZONE z.tz)::date + (s.chem->>'phi_days')::numeric::int
		  AND `+overlap+`
		ORDER BY s.done_at + make_interval(days => (s.chem->>'phi_days')::numeric::int) DESC LIMIT 1`, id, org, at).Scan(&product, &sprayed, &phi)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	safe := sprayed.AddDate(0, 0, phi).Format("2006-01-02")
	return blocked("phi_active", fmt.Sprintf("Sprayed %s on %s; its waiting period (PHI) is %d days. Harvest from %s.",
		product, sprayed.Format("2006-01-02"), phi, safe),
		map[string]string{"due_at": "phi_active", "safe_from": safe, "product": product, "sprayed_on": sprayed.Format("2006-01-02")})
}

// checkREI blocks other work on an overlapping place before the spray's re-entry interval ends. A task on an
// animal group with no field-level place is not in the field (RULES §3).
func checkREI(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, at time.Time) error {
	var product string
	var until time.Time
	err := tx.QueryRow(ctx, `SELECT coalesce(ci.name, 'a chemical'), s.done_at + make_interval(hours => (s.chem->>'rei_hours')::numeric::int)
		FROM activities h, activities s LEFT JOIN catalog_items ci ON ci.id = (s.chem->>'product_id')::uuid
		WHERE h.id=$1 AND s.org_id=$2 AND s.id<>h.id AND s.deleted_at IS NULL AND s.status='done' AND s.done_at IS NOT NULL
		  AND s.chem ? 'product_id' AND jsonb_typeof(s.chem->'rei_hours')='number'
		  -- work on an animal group placed only at farm level happens at the group's shed or pasture, not in the
		  -- sprayed field (M13-B1 e2e: feeding the herd was refused for 24 h after any spray on the farm)
		  AND NOT (h.animal_group_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM activity_places hp WHERE hp.activity_id = h.id
		      AND (hp.block_id IS NOT NULL OR hp.field_id IS NOT NULL OR hp.plot_id IS NOT NULL OR hp.plant_id IS NOT NULL)))
		  AND s.done_at <= $3 AND $3 < s.done_at + make_interval(hours => (s.chem->>'rei_hours')::numeric::int)
		  AND `+overlap+` ORDER BY 2 DESC LIMIT 1`, id, org, at).Scan(&product, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return blocked("rei_active", fmt.Sprintf("%s was sprayed here; nobody should enter before %s (re-entry interval).", product, until.Format("2006-01-02 15:04")),
		map[string]string{"status": "rei_active", "safe_from": until.Format(time.RFC3339)})
}

// decideActivity is the approval applier for chemical applications.
func decideActivity(ctx context.Context, tx pgx.Tx, org, id, by uuid.UUID, approved bool) error {
	st := "rejected"
	if approved {
		st = "approved"
	}
	_, err := tx.Exec(ctx, `UPDATE activities SET approval_status=$3, version=version+1, updated_by=$4 WHERE id=$1 AND org_id=$2`, id, org, st, by)
	return err
}
