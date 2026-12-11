package records

import (
	"app/internal/platform/listquery"
	"app/internal/platform/refs"
)

var (
	notes   = field{name: "notes", k: kText, max: 2000}
	srcOpts = []string{"measured", "estimated", "sensor", "import", "calculated"}
	tUUID   = listquery.UUID
	tText   = listquery.Text
	tTime   = listquery.Time
	tBool   = listquery.Bool
	updated = listquery.Field{Column: "t.updated_at", Type: tTime}
)

func f(col string, t listquery.Type) listquery.Field { return listquery.Field{Column: col, Type: t} }

// entities: path → spec. Every route is gated by <module>.<action>.
var entities = []*entity{
	{
		path: "documents", table: "documents", module: "documents",
		fields: []field{{name: "title", k: kText, max: 200}, {name: "type", k: kLookup, list: "document_type"},
			{name: "media_id", k: kMedia}, {name: "issued_on", k: kDate}, {name: "expires_on", k: kDate},
			{name: "tags", k: kTags}, {name: "notes", k: kText, max: 4000}},
		required: []string{"title", "type", "media_id"},
		sorts:    map[string]listquery.Field{"updated_at": updated, "title": f("t.title", tText), "expires_on": f("coalesce(t.expires_on, '9999-12-31')", tTime)},
		defSort:  "-updated_at",
		filters:  map[string]listquery.Field{"type": f("t.type", tUUID), "expires_on": f("t.expires_on", tTime), "tags": f("t.tags", listquery.TextArray)},
		search:   true, fuzzy: "t.title",
		extra: `jsonb_build_object('file', (SELECT jsonb_build_object('name', md.original_name, 'content_type', md.content_type,
			'size_bytes', md.size_bytes, 'status', md.status) FROM media md WHERE md.id = t.media_id))`,
		after: documentAfter,
	},
	{
		path: "knowledge", table: "knowledge", module: "knowledge",
		fields: []field{{name: "kind", k: kEnum, opts: []string{"sop", "protocol", "manual", "training", "lesson"}},
			{name: "title", k: kText, max: 200}, {name: "body", k: kText, max: 50000}, {name: "revision", k: kText, max: 20},
			{name: "crops", k: kCatalogs, opts: []string{"crop"}}, {name: "activity_types", k: kLookups, list: "activity_type"},
			{name: "doc_ids", k: kRefs, table: "documents"}, {name: "notes", k: kText, max: 4000}},
		required: []string{"kind", "title"},
		sorts:    map[string]listquery.Field{"updated_at": updated, "title": f("t.title", tText)},
		defSort:  "-updated_at",
		filters:  map[string]listquery.Field{"kind": f("t.kind", tText)},
		search:   true, fuzzy: "t.title",
	},
	{
		path: "training-records", table: "training_records", module: "knowledge",
		fields: []field{{name: "person_id", k: kRef, table: "people"}, {name: "knowledge_id", k: kRef, table: "knowledge"},
			{name: "date", k: kDate}, {name: "trainer", k: kText, max: 120}, notes},
		required: []string{"person_id", "knowledge_id", "date"},
		todayCol: "date",
		sorts:    map[string]listquery.Field{"date": f("t.date", tTime), "updated_at": updated},
		defSort:  "-date",
		filters:  map[string]listquery.Field{"person_id": f("t.person_id", tUUID), "knowledge_id": f("t.knowledge_id", tUUID), "date": f("t.date", tTime)},
		extra: `jsonb_build_object('person_name', (SELECT name FROM people WHERE id=t.person_id),
			'knowledge_title', (SELECT title FROM knowledge WHERE id=t.knowledge_id))`,
	},
	{
		path: "cover-plans", table: "cover_plans", module: "cover",
		fields: []field{{name: "user_id", k: kUser}, {name: "role_id", k: kRef, table: "roles"}, {name: "backups", k: kUsers},
			{name: "duties", k: kText, max: 4000}, {name: "handover_notes", k: kText, max: 4000}, notes},
		createOnly: []string{"user_id", "role_id"},
		sorts:      map[string]listquery.Field{"updated_at": updated},
		defSort:    "-updated_at",
		filters:    map[string]listquery.Field{"user_id": f("t.user_id", tUUID), "role_id": f("t.role_id", tUUID)},
		extra: `jsonb_build_object('user_name', (SELECT name FROM users WHERE id=t.user_id), 'role_name', (SELECT name FROM roles WHERE id=t.role_id),
			'backup_names', (SELECT coalesce(jsonb_agg(u.name ORDER BY b.n), '[]') FROM unnest(t.backups) WITH ORDINALITY b(id, n) JOIN users u ON u.id=b.id))`,
		after: coverPlanAfter,
	},
	{
		path: "absences", table: "absences", module: "cover",
		fields: []field{{name: "user_id", k: kUser}, {name: "from_date", k: kDate}, {name: "to_date", k: kDate},
			{name: "reason", k: kLookup, list: "absence_reason"}, {name: "cover_user_id", k: kUser}, notes},
		required:   []string{"user_id", "from_date", "to_date"},
		createOnly: []string{"user_id"},
		sorts:      map[string]listquery.Field{"from_date": f("t.from_date", tTime), "updated_at": updated},
		defSort:    "-from_date",
		filters: map[string]listquery.Field{"user_id": f("t.user_id", tUUID), "cover_user_id": f("t.cover_user_id", tUUID),
			"from_date": f("t.from_date", tTime), "to_date": f("t.to_date", tTime)},
		extra: `jsonb_build_object('user_name', (SELECT name FROM users WHERE id=t.user_id),
			'cover_name', (SELECT name FROM users WHERE id=t.cover_user_id))`,
		after:        absenceAfter,
		beforeDelete: absenceDelete,
	},
	{
		path: "waste-records", table: "waste_records", module: "waste", place: true, assigned: true,
		fields: []field{{name: "stream", k: kLookup, list: "waste_stream"}, {name: "qty", k: kNum}, {name: "unit", k: kUnit},
			{name: "date", k: kDate}, {name: "method", k: kLookup, list: "waste_method"}, {name: "destination", k: kText, max: 200},
			{name: "source", k: kEnum, opts: srcOpts}, notes},
		required: []string{"stream", "qty", "unit", "date", "method"},
		todayCol: "date",
		sorts:    map[string]listquery.Field{"date": f("t.date", tTime), "updated_at": updated},
		defSort:  "-date",
		filters:  map[string]listquery.Field{"stream": f("t.stream", tUUID), "method": f("t.method", tUUID), "date": f("t.date", tTime)},
		// burning crop residue is flagged (RULES: waste method burn ⚑)
		extra: `jsonb_build_object('flagged', (SELECT code='burn' FROM lookup_values WHERE id=t.method))`,
	},
	{
		path: "ecology-records", table: "ecology_records", module: "ecology", place: true, assigned: true,
		fields: []field{{name: "kind", k: kEnum, opts: []string{"pollinator", "beehive", "beneficial", "wildlife", "tree_planting", "habitat", "conservation"}},
			{name: "subject_id", k: kCatalog}, {name: "count", k: kInt, min: 0, max: 100_000_000}, {name: "date", k: kDate},
			{name: "source", k: kEnum, opts: srcOpts}, notes},
		required: []string{"kind", "date"},
		todayCol: "date",
		sorts:    map[string]listquery.Field{"date": f("t.date", tTime), "updated_at": updated},
		defSort:  "-date",
		filters:  map[string]listquery.Field{"kind": f("t.kind", tText), "date": f("t.date", tTime)},
	},
	{
		path: "certifications", table: "certifications", module: "compliance",
		fields: []field{{name: "type", k: kLookup, list: "cert_type"}, {name: "body", k: kText, max: 200}, {name: "number", k: kText, max: 80},
			{name: "valid_from", k: kDate}, {name: "valid_to", k: kDate}, {name: "scope", k: kText, max: 2000},
			{name: "document_id", k: kRef, table: "documents"}, notes},
		required: []string{"type"},
		sorts:    map[string]listquery.Field{"valid_to": f("coalesce(t.valid_to, '9999-12-31')", tTime), "updated_at": updated},
		defSort:  "valid_to",
		filters:  map[string]listquery.Field{"type": f("t.type", tUUID), "valid_to": f("t.valid_to", tTime)},
		after:    datesAfter("certifications", "valid_from", "valid_to"),
	},
	{
		path: "inspections", table: "inspections", module: "compliance",
		fields: []field{{name: "certification_id", k: kRef, table: "certifications"}, {name: "date", k: kDate},
			{name: "authority", k: kText, max: 200}, {name: "findings", k: kText, max: 4000},
			{name: "corrective_ids", k: kRefs, table: "activities"}, {name: "closed", k: kBool}, notes},
		required: []string{"date"},
		todayCol: "date",
		sorts:    map[string]listquery.Field{"date": f("t.date", tTime), "updated_at": updated},
		defSort:  "-date",
		filters:  map[string]listquery.Field{"certification_id": f("t.certification_id", tUUID), "closed": f("t.closed", tBool), "date": f("t.date", tTime)},
		extra: `jsonb_build_object('corrective_open', (SELECT count(*) FROM activities a WHERE a.id = ANY(t.corrective_ids)
			AND a.deleted_at IS NULL AND a.status IN ('todo','in_progress','blocked')))`,
	},
	{ // structured inspection findings (TODO 29): one non-compliance each, with its own corrective task
		path: "inspection-findings", table: "inspection_findings", module: "compliance",
		fields: []field{{name: "inspection_id", k: kRef, table: "inspections"}, {name: "clause", k: kText, max: 120},
			{name: "severity", k: kEnum, opts: []string{"observation", "minor", "major", "critical"}},
			{name: "description", k: kText, max: 2000}, {name: "due_date", k: kDate},
			{name: "corrective_id", k: kRef, table: "activities"}, {name: "closed", k: kBool}},
		required:   []string{"inspection_id", "description"},
		createOnly: []string{"inspection_id"},
		sorts:      map[string]listquery.Field{"created_at": f("t.created_at", tTime), "updated_at": updated},
		defSort:    "created_at",
		filters: map[string]listquery.Field{"inspection_id": f("t.inspection_id", tUUID), "closed": f("t.closed", tBool),
			"severity": f("t.severity", tText)},
		extra: `jsonb_build_object('corrective_status', (SELECT a.status FROM activities a WHERE a.id = t.corrective_id AND a.deleted_at IS NULL))`,
	},
	{
		path: "risks", table: "risks", module: "risks",
		fields: []field{{name: "description", k: kText, max: 2000}, {name: "probability", k: kInt, min: 1, max: 5},
			{name: "impact", k: kInt, min: 1, max: 5}, {name: "asset_id", k: kRef, table: "assets"}, {name: "mitigation", k: kText, max: 4000},
			{name: "owner_id", k: kUser}, {name: "review_on", k: kDate}, notes},
		required: []string{"description"},
		sorts: map[string]listquery.Field{"updated_at": updated, "score": f("coalesce(t.probability * t.impact, 0)", listquery.Int),
			"review_on": f("coalesce(t.review_on, '9999-12-31')", tTime)},
		defSort: "-score",
		filters: map[string]listquery.Field{"owner_id": f("t.owner_id", tUUID), "asset_id": f("t.asset_id", tUUID), "review_on": f("t.review_on", tTime)},
		extra:   `jsonb_build_object('score', t.probability * t.impact)`,
	},
	{
		path: "incidents", table: "incidents", module: "risks", place: true, assigned: true,
		fields: []field{{name: "date", k: kDate},
			{name: "kind", k: kEnum, opts: []string{"accident", "theft", "fire", "flood", "weather", "spill", "outbreak", "power", "other"}},
			{name: "severity", k: kEnum, opts: []string{"low", "medium", "high", "critical"}}, {name: "description", k: kText, max: 4000},
			{name: "loss", k: kNum}, {name: "actions", k: kText, max: 4000}, {name: "asset_id", k: kRef, table: "assets"},
			{name: "risk_id", k: kRef, table: "risks"}, {name: "closed", k: kBool},
			// M13-B5 weather damage: the event and the days it covered (weather_daily); impacts via /incidents/:id/impacts
			{name: "event", k: kEnum, opts: []string{"frost", "hail", "heat", "cold", "flood", "drought", "wind", "cyclone", "lightning", "heavy_rain"}},
			{name: "start_on", k: kDate}, {name: "end_on", k: kDate}},
		required: []string{"date", "kind"},
		todayCol: "date",
		sorts:    map[string]listquery.Field{"date": f("t.date", tTime), "updated_at": updated},
		defSort:  "-date",
		filters: map[string]listquery.Field{"kind": f("t.kind", tText), "severity": f("t.severity", tText), "closed": f("t.closed", tBool),
			"date": f("t.date", tTime), "asset_id": f("t.asset_id", tUUID), "event": f("t.event", tText)},
		money: []string{"loss", "impact_loss"},
		extra: `jsonb_build_object('impact_count', (SELECT count(*) FROM incident_impacts x WHERE x.incident_id=t.id AND x.deleted_at IS NULL),
			'impact_loss', (SELECT sum(x.est_loss) FROM incident_impacts x WHERE x.incident_id=t.id AND x.deleted_at IS NULL))`,
		after: incidentAfter,
	},
	{ // M13-B7 visitor register: gate check-in/out, "on site now" (?on_site=true), overstay; purged a year after check-in
		path: "visits", table: "visits", module: "visitors", place: true, phone: true,
		fields: []field{{name: "name", k: kText, max: 120}, {name: "organisation", k: kText, max: 120},
			{name: "purpose", k: kLookup, list: "visit_purpose"}, {name: "host_user_id", k: kUser},
			{name: "host_person_id", k: kRef, table: "people"}, {name: "vehicle_no", k: kText, max: 20},
			{name: "people_count", k: kInt, min: 1, max: 500}, {name: "in_at", k: kTime}, {name: "out_at", k: kTime},
			{name: "material_in", k: kText, max: 500}, {name: "material_out", k: kText, max: 500},
			{name: "checklist", k: kChecks}, {name: "ack", k: kBool}, notes},
		required: []string{"name", "purpose", "farm_id"},
		sorts:    map[string]listquery.Field{"in_at": f("t.in_at", tTime), "updated_at": updated},
		defSort:  "-in_at",
		filters: map[string]listquery.Field{"on_site": f("(t.out_at IS NULL)", tBool), "purpose": f("t.purpose", tUUID),
			"host_user_id": f("t.host_user_id", tUUID), "in_at": f("t.in_at", tTime)},
		search: true, fuzzy: "t.name",
		extra: `jsonb_build_object('farm_name', (SELECT name FROM farms WHERE id=t.farm_id),
			'host_name', coalesce((SELECT name FROM users WHERE id=t.host_user_id), (SELECT name FROM people WHERE id=t.host_person_id)),
			'overstay', visit_overstay(t.org_id, t.in_at, t.out_at))`,
		after: visitAfter,
	},
}

func init() {
	for t, cs := range map[string][]string{"documents": {"type"}, "absences": {"reason"}, "waste_records": {"stream", "method"},
		"certifications": {"type"}, "visits": {"purpose"}} {
		for _, c := range cs {
			refs.Declare(refs.Lookup, refs.Column{Table: t, Column: c})
		}
	}
	refs.Declare(refs.Catalog, refs.Column{Table: "ecology_records", Column: "subject_id"})
	refs.Declare(refs.Lookup, refs.Column{Table: "knowledge", Column: "activity_types", Array: true})
	refs.Declare(refs.Catalog, refs.Column{Table: "knowledge", Column: "crops", Array: true})
}
