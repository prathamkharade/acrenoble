package costs

// BatchImpactCond selects incident impacts (t, incident i) of crop batch $2 in org $1: on the batch itself, or on a
// field/plot of its areas when the incident's days overlap the batch's season. Shared with the money API.
const BatchImpactCond = `(t.target_type='crop_batch' AND t.target_id=$2 OR EXISTS (SELECT 1 FROM batch_areas ba JOIN crop_batches b ON b.id=ba.batch_id
	WHERE ba.batch_id=$2 AND ba.org_id=$1 AND ba.deleted_at IS NULL AND b.deleted_at IS NULL
	  AND coalesce(i.start_on, i.date) <= coalesce(b.end_date, 'infinity'::date) AND coalesce(i.end_on, i.date) >= b.start_date
	  AND (t.target_type='field' AND t.target_id=ba.field_id
	    OR t.target_type='plot' AND (t.target_id=ba.plot_id OR ba.plot_id IS NULL AND EXISTS (SELECT 1 FROM plots p WHERE p.id=t.target_id AND p.field_id=ba.field_id)))))`
