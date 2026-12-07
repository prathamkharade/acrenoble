package refdata

import (
	"errors"
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"app/internal/platform/audit"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/refs"
)

// Admin editing of reference data (super_admin, catalog_editor). Records store
// lookup ids, so a rename shows everywhere; a merge re-points references in a job.

type adminModule struct{ d *kit.Deps }

func (m *adminModule) send(c fiber.Ctx, sql string, args ...any) error {
	return (&Module{m.d}).send(c, sql, args...)
}

// RegisterAdmin mounts /v1/admin/{lookups,lookup-values,countries,regions,units}.
func RegisterAdmin(r fiber.Router, d *kit.Deps) {
	m := &adminModule{d}
	role := httpx.RequireRole("super_admin", "catalog_editor")
	l := r.Group("/lookups", role)
	l.Post("/", m.createList)
	l.Post("/:key/values", m.createValue)
	v := r.Group("/lookup-values", role)
	v.Patch("/:id", m.updateValue)
	v.Post("/:id/merge", m.mergeValue)
	k := r.Group("/countries", role)
	k.Post("/", m.createCountry)
	k.Patch("/:code", m.updateCountry)
	g := r.Group("/regions", role)
	g.Post("/", m.createRegion)
	g.Patch("/:id", m.updateRegion)
	g.Delete("/:id", m.deleteRegion)
	u := r.Group("/units", role)
	u.Post("/", m.createUnit)
	u.Patch("/:code", m.updateUnit)
}

var (
	reKey     = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)
	reCountry = regexp.MustCompile(`^[A-Z]{2}$`)
	reCode    = regexp.MustCompile(`^[a-z0-9][a-z0-9_\-]{0,40}$`)
)

func pgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func invalid(field, rule, msg string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: msg, Fields: map[string]string{field: rule}}
}

// labels must carry an English label; other languages are optional.
func checkLabels(field string, l map[string]string) error {
	if l["en"] == "" {
		return invalid(field+".en", "required", "An English label is required")
	}
	for lang, s := range l {
		if len(lang) != 2 || len([]rune(s)) > 120 {
			return invalid(field+"."+lang, "invalid", "Labels: 2-letter language code, at most 120 characters")
		}
	}
	return nil
}

func (m *adminModule) changed(c fiber.Ctx, what string, meta map[string]any) {
	meta["what"] = what
	audit.Log(c, m.d.DB, m.d.Log, httpx.UserID(c), audit.RefDataChanged, m.d.IPHash(c), meta)
}

// ---- lookups ----------------------------------------------------------------

func (m *adminModule) createList(c fiber.Ctx) error {
	var in struct {
		Key         string            `json:"key" validate:"required"`
		Names       map[string]string `json:"names" validate:"required"`
		Description string            `json:"description" validate:"max=300"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if !reKey.MatchString(in.Key) {
		return invalid("key", "format", "Key: lowercase letters, digits, underscore")
	}
	if err := checkLabels("names", in.Names); err != nil {
		return err
	}
	_, err := m.d.DB.Exec(c, `INSERT INTO lookup_lists(key, names, description) VALUES ($1,$2,$3)`, in.Key, in.Names, in.Description)
	if pgCode(err) == "23505" {
		return &httpx.APIError{Status: 409, Code: "lookup_key_taken", Message: "This list already exists", Fields: map[string]string{"key": "unique"}}
	}
	if err != nil {
		return err
	}
	m.changed(c, "lookup_list", map[string]any{"key": in.Key})
	return m.send(c, `SELECT key, names, version FROM lookup_lists WHERE key=$1`, in.Key)
}

type valueInput struct {
	Code   *string           `json:"code"`
	Labels map[string]string `json:"labels"`
	Sort   *int              `json:"sort"`
	Active *bool             `json:"active"`
	Attrs  map[string]any    `json:"attrs"`
}

const valueCols = `id::text AS id, list_key, code, labels, sort, active, merged_into::text AS merged_into, attrs`

func (m *adminModule) createValue(c fiber.Ctx) error {
	var in valueInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	key := c.Params("key")
	if in.Code == nil || !reCode.MatchString(*in.Code) {
		return invalid("code", "format", "Code: lowercase letters, digits, - or _")
	}
	if err := checkLabels("labels", in.Labels); err != nil {
		return err
	}
	if in.Attrs == nil {
		in.Attrs = map[string]any{}
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	tag, err := tx.Exec(c, `UPDATE lookup_lists SET version=version+1, updated_at=now() WHERE key=$1`, key)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	var id uuid.UUID
	err = tx.QueryRow(c, `INSERT INTO lookup_values(list_key, code, labels, sort, active, attrs)
		VALUES ($1,$2,$3,coalesce($4,(SELECT coalesce(max(sort),0)+1 FROM lookup_values WHERE list_key=$1)),coalesce($5,true),$6) RETURNING id`,
		key, *in.Code, in.Labels, in.Sort, in.Active, in.Attrs).Scan(&id)
	if pgCode(err) == "23505" {
		return &httpx.APIError{Status: 409, Code: "lookup_code_taken", Message: "This code already exists in the list", Fields: map[string]string{"code": "unique"}}
	}
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{Entity: "lookup_values", EntityID: id, Op: "create", By: httpx.UserID(c),
		Diff: map[string]any{"list": key, "code": *in.Code}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	c.Status(201)
	return m.one(c, id)
}

func (m *adminModule) one(c fiber.Ctx, id uuid.UUID) error {
	rows, err := m.d.DB.Query(c, `SELECT `+valueCols+` FROM lookup_values WHERE id=$1`, id)
	if err != nil {
		return err
	}
	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowToMap)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	return c.JSON(v)
}

// updateValue renames, reorders, (de)activates or edits attrs. The code is fixed (clients may key on it).
func (m *adminModule) updateValue(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	var in valueInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Code != nil {
		return invalid("code", "immutable", "A value's code cannot change; rename its labels instead")
	}
	if in.Labels != nil {
		if err := checkLabels("labels", in.Labels); err != nil {
			return err
		}
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	var key string
	var merged *uuid.UUID
	err = tx.QueryRow(c, `SELECT list_key, merged_into FROM lookup_values WHERE id=$1 FOR UPDATE`, id).Scan(&key, &merged)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	if merged != nil && in.Active != nil && *in.Active {
		return httpx.Err(409, "invalid_state", "A merged value cannot be reactivated")
	}
	if _, err := tx.Exec(c, `UPDATE lookup_values SET labels=coalesce($2,labels), sort=coalesce($3,sort),
		active=coalesce($4,active), attrs=coalesce($5,attrs) WHERE id=$1`, id, in.Labels, in.Sort, in.Active, in.Attrs); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE lookup_lists SET version=version+1, updated_at=now() WHERE key=$1`, key); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{Entity: "lookup_values", EntityID: id, Op: "update", By: httpx.UserID(c),
		Diff: map[string]any{"labels": in.Labels, "sort": in.Sort, "active": in.Active}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return m.one(c, id)
}

// mergeValue folds a duplicate into another active value of the same list.
func (m *adminModule) mergeValue(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	var in struct {
		Into uuid.UUID `json:"into" validate:"required"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Into == id {
		return invalid("into", "same", "Choose a different value")
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	var srcKey, dstKey string
	var srcMerged, dstMerged *uuid.UUID
	err = tx.QueryRow(c, `SELECT list_key, merged_into FROM lookup_values WHERE id=$1 FOR UPDATE`, id).Scan(&srcKey, &srcMerged)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	err = tx.QueryRow(c, `SELECT list_key, merged_into FROM lookup_values WHERE id=$1`, in.Into).Scan(&dstKey, &dstMerged)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (dstKey != srcKey || dstMerged != nil)) {
		return invalid("into", "invalid", "Merge into an unmerged value of the same list")
	}
	if err != nil {
		return err
	}
	if srcMerged != nil {
		return httpx.Err(409, "invalid_state", "This value is already merged")
	}
	if _, err := tx.Exec(c, `UPDATE lookup_values SET merged_into=$2, merged_at=now(), active=false WHERE id=$1`, id, in.Into); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE lookup_values SET merged_into=$2 WHERE merged_into=$1`, id, in.Into); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE lookup_lists SET version=version+1, updated_at=now() WHERE key=$1`, srcKey); err != nil {
		return err
	}
	if err := refs.Enqueue(c, tx, refs.Lookup, id, in.Into); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{Entity: "lookup_values", EntityID: id, Op: "merge", By: httpx.UserID(c),
		Diff: map[string]any{"merged_into": in.Into}}); err != nil {
		return err
	}
	audit.Log(c, tx, m.d.Log, httpx.UserID(c), audit.LookupChanged, m.d.IPHash(c), map[string]any{"from": id, "into": in.Into})
	if err := tx.Commit(c); err != nil {
		return err
	}
	return m.one(c, id)
}

// ---- countries, regions, units ---------------------------------------------

type countryInput struct {
	Code            string   `json:"code"`
	Name            *string  `json:"name" validate:"omitempty,min=2,max=80"`
	Currency        *string  `json:"currency" validate:"omitempty,len=3,uppercase"`
	CurrencySymbol  *string  `json:"currency_symbol" validate:"omitempty,max=4"`
	Locale          *string  `json:"locale" validate:"omitempty,min=2,max=10"`
	DateFormat      *string  `json:"date_format" validate:"omitempty,oneof=dd/MM/yyyy MM/dd/yyyy yyyy-MM-dd dd-MM-yyyy dd.MM.yyyy"`
	TimeFormat      *int     `json:"time_format" validate:"omitempty,oneof=12 24"`
	WeekStart       *int     `json:"week_start" validate:"omitempty,min=1,max=7"`
	DefaultAreaUnit *string  `json:"default_area_unit"`
	WeightUnit      *string  `json:"weight_unit"`
	VolumeUnit      *string  `json:"volume_unit"`
	TaxName         *string  `json:"tax_name" validate:"omitempty,max=20"`
	Languages       []string `json:"languages" validate:"omitempty,dive,len=2"`
}

const countryCols = `code, name, currency, currency_symbol, locale, date_format, time_format, week_start,
	default_area_unit, weight_unit, volume_unit, tax_name, languages`

func (m *adminModule) createCountry(c fiber.Ctx) error {
	var in countryInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if !reCountry.MatchString(in.Code) || in.Name == nil || in.Currency == nil || in.Locale == nil {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Code (ISO 3166-1 alpha-2), name, currency and locale are required",
			Fields: map[string]string{"code": "required", "name": "required", "currency": "required", "locale": "required"}}
	}
	_, err := m.d.DB.Exec(c, `INSERT INTO countries(code, name, currency, locale) VALUES ($1,$2,$3,$4)`,
		in.Code, *in.Name, *in.Currency, *in.Locale)
	if pgCode(err) == "23505" {
		return &httpx.APIError{Status: 409, Code: "country_exists", Message: "This country already exists", Fields: map[string]string{"code": "unique"}}
	}
	if err != nil {
		return err
	}
	return m.patchCountry(c, in.Code, in, 201)
}

func (m *adminModule) updateCountry(c fiber.Ctx) error {
	var in countryInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	return m.patchCountry(c, c.Params("code"), in, 200)
}

func (m *adminModule) patchCountry(c fiber.Ctx, code string, in countryInput, status int) error {
	tag, err := m.d.DB.Exec(c, `UPDATE countries SET name=coalesce($2,name), currency=coalesce($3,currency),
		currency_symbol=coalesce($4,currency_symbol), locale=coalesce($5,locale), date_format=coalesce($6,date_format),
		time_format=coalesce($7,time_format), week_start=coalesce($8,week_start),
		default_area_unit=coalesce($9,default_area_unit), weight_unit=coalesce($10,weight_unit),
		volume_unit=coalesce($11,volume_unit), tax_name=coalesce($12,tax_name), languages=coalesce($13,languages)
		WHERE code=$1`, code, in.Name, in.Currency, in.CurrencySymbol, in.Locale, in.DateFormat, in.TimeFormat, in.WeekStart,
		in.DefaultAreaUnit, in.WeightUnit, in.VolumeUnit, in.TaxName, in.Languages)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	m.changed(c, "country", map[string]any{"code": code})
	c.Status(status)
	return m.send(c, `SELECT `+countryCols+` FROM countries WHERE code=$1`, code)
}

func (m *adminModule) createRegion(c fiber.Ctx) error {
	var in struct {
		CountryCode string            `json:"country_code" validate:"required,len=2"`
		ParentID    *uuid.UUID        `json:"parent_id"`
		Level       string            `json:"level" validate:"required,oneof=state district"`
		Code        string            `json:"code" validate:"required,max=20"`
		Name        string            `json:"name" validate:"required,max=80"`
		Names       map[string]string `json:"names"`
		ForecastLat *float64          `json:"forecast_lat" validate:"omitempty,min=-90,max=90"`
		ForecastLon *float64          `json:"forecast_lon" validate:"omitempty,min=-180,max=180"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if (in.Level == "district") != (in.ParentID != nil) {
		return invalid("parent_id", "invalid", "A district needs its state as parent; a state has no parent")
	}
	if in.ParentID != nil {
		var ok bool
		if err := m.d.DB.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM regions WHERE id=$1 AND level='state' AND country_code=$2)`,
			*in.ParentID, in.CountryCode).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return invalid("parent_id", "invalid", "Parent must be a state of the same country")
		}
	}
	if in.Names == nil {
		in.Names = map[string]string{}
	}
	var id uuid.UUID
	err := m.d.DB.QueryRow(c, `INSERT INTO regions(country_code, parent_id, level, code, name, names, forecast_lat, forecast_lon)
		VALUES ($1,$2,$3,$4,$5,$6,round($7::numeric,3),round($8::numeric,3)) RETURNING id`,
		in.CountryCode, in.ParentID, in.Level, in.Code, in.Name, in.Names, in.ForecastLat, in.ForecastLon).Scan(&id)
	switch pgCode(err) {
	case "23505":
		return &httpx.APIError{Status: 409, Code: "region_exists", Message: "This region code already exists", Fields: map[string]string{"code": "unique"}}
	case "23503":
		return invalid("country_code", "invalid", "Unknown country")
	}
	if err != nil {
		return err
	}
	m.changed(c, "region", map[string]any{"id": id})
	c.Status(201)
	return m.send(c, `SELECT id::text AS id, parent_id::text AS parent_id, level, code, name, names FROM regions WHERE id=$1`, id)
}

// updateRegion renames a state/district (name, names) or moves its forecast point; code, level and parent stay.
func (m *adminModule) updateRegion(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	var in struct {
		Name        *string           `json:"name" validate:"omitempty,min=1,max=80"`
		Names       map[string]string `json:"names"`
		ForecastLat *float64          `json:"forecast_lat" validate:"omitempty,min=-90,max=90"`
		ForecastLon *float64          `json:"forecast_lon" validate:"omitempty,min=-180,max=180"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		return invalid("name", "required", "Name is required")
	}
	for k, v := range in.Names {
		if len(k) > 5 || len([]rune(v)) > 80 {
			return invalid("names", "invalid", "Names are a language code and up to 80 characters")
		}
	}
	tag, err := m.d.DB.Exec(c, `UPDATE regions SET name=coalesce($2, name), names=coalesce($3, names),
		forecast_lat=coalesce(round($4::numeric,3), forecast_lat), forecast_lon=coalesce(round($5::numeric,3), forecast_lon) WHERE id=$1`,
		id, in.Name, in.Names, in.ForecastLat, in.ForecastLon)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	m.changed(c, "region", map[string]any{"id": id})
	return m.send(c, `SELECT id::text AS id, parent_id::text AS parent_id, level, code, name, names FROM regions WHERE id=$1`, id)
}

// deleteRegion removes a region nothing points at (no districts, farms, orgs or local units); else 409 region_in_use.
func (m *adminModule) deleteRegion(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	tag, err := m.d.DB.Exec(c, `DELETE FROM regions WHERE id=$1`, id)
	if pgCode(err) == "23503" {
		return httpx.Err(409, "region_in_use", "Districts, farms or units still use this region")
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	m.changed(c, "region", map[string]any{"id": id, "deleted": true})
	return c.SendStatus(204)
}

type unitInput struct {
	Code        string            `json:"code"`
	Kind        *string           `json:"kind" validate:"omitempty,oneof=area weight volume count length energy time"`
	Names       map[string]string `json:"names"`
	ToBase      *float64          `json:"to_base" validate:"omitempty,gt=0"`
	CountryCode *string           `json:"country_code" validate:"omitempty,len=2"`
	RegionID    *uuid.UUID        `json:"region_id"`
	Active      *bool             `json:"active"`
}

const unitCols = `code, kind, names, to_base::float8 AS to_base, country_code, region_id::text AS region_id, active`

func (m *adminModule) createUnit(c fiber.Ctx) error {
	var in unitInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if !reCode.MatchString(in.Code) || in.Kind == nil || in.ToBase == nil {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Code, kind and conversion factor are required",
			Fields: map[string]string{"code": "required", "kind": "required", "to_base": "required"}}
	}
	if err := checkLabels("names", in.Names); err != nil {
		return err
	}
	_, err := m.d.DB.Exec(c, `INSERT INTO units(code, kind, names, to_base, country_code, region_id) VALUES ($1,$2,$3,$4,$5,$6)`,
		in.Code, *in.Kind, in.Names, *in.ToBase, in.CountryCode, in.RegionID)
	switch pgCode(err) {
	case "23505":
		return &httpx.APIError{Status: 409, Code: "unit_exists", Message: "This unit code already exists", Fields: map[string]string{"code": "unique"}}
	case "23503":
		return invalid("region_id", "invalid", "Unknown country or region")
	}
	if err != nil {
		return err
	}
	m.changed(c, "unit", map[string]any{"code": in.Code})
	c.Status(201)
	return m.send(c, `SELECT `+unitCols+` FROM units WHERE code=$1`, in.Code)
}

// updateUnit edits names/active only: changing a conversion factor would silently rewrite every stored quantity.
func (m *adminModule) updateUnit(c fiber.Ctx) error {
	var in unitInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.ToBase != nil || in.Kind != nil {
		return invalid("to_base", "immutable", "Kind and conversion factor cannot change; add a new unit instead")
	}
	if in.Names != nil {
		if err := checkLabels("names", in.Names); err != nil {
			return err
		}
	}
	tag, err := m.d.DB.Exec(c, `UPDATE units SET names=coalesce($2,names), active=coalesce($3,active) WHERE code=$1`,
		c.Params("code"), in.Names, in.Active)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	m.changed(c, "unit", map[string]any{"code": c.Params("code")})
	return m.send(c, `SELECT `+unitCols+` FROM units WHERE code=$1`, c.Params("code"))
}
