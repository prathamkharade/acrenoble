package orgs

import (
	"regexp"
	"slices"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"app/internal/platform/audit"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Format is the org's effective display settings: country defaults with the
// org's overrides applied. Clients format every number, amount, date and area with it.
type Format struct {
	Currency       string `json:"currency"`
	CurrencySymbol string `json:"currency_symbol"`
	Locale         string `json:"locale"`
	DateFormat     string `json:"date_format"`
	TimeFormat     int    `json:"time_format"`
	WeekStart      int    `json:"week_start"`
	AreaUnit       string `json:"area_unit"`
	WeightUnit     string `json:"weight_unit"`
	VolumeUnit     string `json:"volume_unit"`
	TaxName        string `json:"tax_name"`
}

// Overrides an owner may set (stored in orgs.overrides). Absent = country default.
type Overrides struct {
	Currency       *string `json:"currency,omitempty" validate:"omitempty,len=3,uppercase"`
	CurrencySymbol *string `json:"currency_symbol,omitempty" validate:"omitempty,max=4"`
	DateFormat     *string `json:"date_format,omitempty" validate:"omitempty,oneof=dd/MM/yyyy MM/dd/yyyy yyyy-MM-dd dd-MM-yyyy dd.MM.yyyy"`
	TimeFormat     *int    `json:"time_format,omitempty" validate:"omitempty,oneof=12 24"`
	WeekStart      *int    `json:"week_start,omitempty" validate:"omitempty,min=1,max=7"`
	AreaUnit       *string `json:"area_unit,omitempty"`
}

var reCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

func (m *orgModule) orgInfo(c fiber.Ctx) error {
	var o struct {
		ID          uuid.UUID  `json:"id"`
		Code        string     `json:"code"`
		Name        string     `json:"name"`
		CountryCode string     `json:"country_code"`
		RegionID    uuid.UUID  `json:"region_id"`
		DistrictID  *uuid.UUID `json:"district_id"`
		Language    string     `json:"language"`
		Overrides   Overrides  `json:"overrides"`
		Format      Format     `json:"format"`
		Approval    bool       `json:"approval_enabled"`
		ModulesOn   []string   `json:"modules_on"` // optional modules switched on (perm.Optional)
		Version     int        `json:"version"`
		// DeletionPurgeAt: the owner asked to delete the farm; everything is erased at this time unless cancelled.
		DeletionPurgeAt *time.Time `json:"deletion_purge_at"`
		Plan            struct {
			Name       *string    `json:"name"`
			MaxMembers *int       `json:"max_members"`
			Members    int        `json:"members"`
			ExpiresAt  *time.Time `json:"expires_at"`
		} `json:"plan"`
	}
	f := &o.Format
	err := m.d.DB.QueryRow(c, `SELECT o.id, o.code, o.name, o.country_code, o.region_id, o.district_id, o.language, o.overrides,
			o.approval_enabled, o.modules_on, o.version, o.deletion_requested_at + make_interval(secs => $2),
			coalesce(o.overrides->>'currency', k.currency), coalesce(o.overrides->>'currency_symbol', k.currency_symbol),
			k.locale, coalesce(o.overrides->>'date_format', k.date_format),
			coalesce((o.overrides->>'time_format')::int, k.time_format), coalesce((o.overrides->>'week_start')::int, k.week_start),
			coalesce(o.overrides->>'area_unit', k.default_area_unit), k.weight_unit, k.volume_unit, k.tax_name,
			p.name, p.max_members, o.plan_expires_at,
			(SELECT count(*) FROM memberships ms WHERE ms.org_id=o.id AND ms.deleted_at IS NULL)::int
		FROM orgs o JOIN countries k ON k.code=o.country_code LEFT JOIN plans p ON p.id=o.plan_id
		WHERE o.id=$1`, httpx.OrgID(c), m.d.Cfg.DeletionGrace.Seconds()).Scan(&o.ID, &o.Code, &o.Name, &o.CountryCode, &o.RegionID, &o.DistrictID,
		&o.Language, &o.Overrides, &o.Approval, &o.ModulesOn, &o.Version, &o.DeletionPurgeAt,
		&f.Currency, &f.CurrencySymbol, &f.Locale, &f.DateFormat, &f.TimeFormat, &f.WeekStart, &f.AreaUnit,
		&f.WeightUnit, &f.VolumeUnit, &f.TaxName, &o.Plan.Name, &o.Plan.MaxMembers, &o.Plan.ExpiresAt, &o.Plan.Members)
	if err != nil {
		return err
	}
	return c.JSON(o)
}

// updateSettings (settings.edit): language, approvals switch and display overrides.
// "overrides" replaces the stored object; send {} to fall back to country defaults.
func (m *orgModule) updateSettings(c fiber.Ctx) error {
	var in struct {
		Language        *string    `json:"language" validate:"omitempty,oneof=en hi"`
		ApprovalEnabled *bool      `json:"approval_enabled"`
		Overrides       *Overrides `json:"overrides"`
		ModulesOn       *[]string  `json:"modules_on"` // replaces the list; only perm.Optional keys
		Version         int        `json:"version" validate:"required"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Overrides != nil {
		if err := httpx.Validate(in.Overrides); err != nil {
			return err
		}
		if in.Overrides.Currency != nil && !reCurrency.MatchString(*in.Overrides.Currency) {
			return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Currency: 3-letter ISO code", Fields: map[string]string{"overrides.currency": "format"}}
		}
		if u := in.Overrides.AreaUnit; u != nil {
			var ok bool
			if err := m.d.DB.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM units u JOIN orgs o ON o.id=$2
				WHERE u.code=$1 AND u.kind='area' AND u.active AND (u.country_code IS NULL OR u.country_code=o.country_code))`,
				*u, httpx.OrgID(c)).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Unknown area unit", Fields: map[string]string{"overrides.area_unit": "invalid"}}
			}
		}
	}
	var modules []string
	if in.ModulesOn != nil {
		modules = []string{}
		for _, k := range *in.ModulesOn {
			if !perm.IsOptional(k) {
				return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Unknown module", Fields: map[string]string{"modules_on": "invalid"}}
			}
			if !slices.Contains(modules, k) {
				modules = append(modules, k)
			}
		}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tag, err := m.d.DB.Exec(c, `UPDATE orgs SET language=coalesce($3,language), approval_enabled=coalesce($4,approval_enabled),
		overrides=coalesce($5::jsonb,overrides), modules_on=coalesce($7::text[],modules_on), version=version+1, updated_by=$6
		WHERE id=$1 AND version=$2`,
		org, in.Version, in.Language, in.ApprovalEnabled, in.Overrides, by, modules)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrConflict
	}
	_ = history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "orgs", EntityID: org, Op: "update", By: by,
		Diff: map[string]any{"language": in.Language, "approval_enabled": in.ApprovalEnabled, "overrides": in.Overrides, "modules_on": in.ModulesOn}})
	audit.Log(c, m.d.DB, m.d.Log, by, audit.OrgSettingsChanged, m.d.IPHash(c), map[string]any{"org_id": org})
	return m.orgInfo(c)
}
