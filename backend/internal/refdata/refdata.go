// Package refdata serves platform reference data (countries, regions, units,
// lookup lists) to signed-in users. Responses carry an ETag so clients cache
// them offline and revalidate cheaply. Admin editing arrives in M1.
package refdata

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/httpx"
	"app/internal/platform/kit"
)

type Module struct{ d *kit.Deps }

func Register(r fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r.Get("/countries", m.countries)
	r.Get("/regions", m.regions)
	r.Get("/units", m.units)
	r.Get("/lookups", m.lookupLists)
	r.Get("/lookups/:key", m.lookup)
}

// send writes rows as {"items": [...]} with an ETag; 304 when the client copy is current.
func (m *Module) send(c fiber.Ctx, sql string, args ...any) error {
	rows, err := m.d.DB.Query(c, sql, args...)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToMap)
	if err != nil {
		return err
	}
	if items == nil {
		items = []map[string]any{}
	}
	body, err := json.Marshal(fiber.Map{"items": items})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	c.Set(fiber.HeaderETag, etag)
	// no-cache = keep a copy but revalidate every time (ETag → cheap 304), so edits show at once.
	c.Set(fiber.HeaderCacheControl, "private, no-cache")
	if c.Get(fiber.HeaderIfNoneMatch) == etag {
		return c.SendStatus(304)
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(body)
}

func (m *Module) countries(c fiber.Ctx) error {
	return m.send(c, `SELECT code, name, currency, currency_symbol, locale, date_format, time_format, week_start,
		default_area_unit, weight_unit, volume_unit, tax_name, languages FROM countries ORDER BY name`)
}

// regions?country=IN&level=state | ?parent=<state id> (districts of a state)
func (m *Module) regions(c fiber.Ctx) error {
	country := c.Query("country", "IN")
	if len(country) != 2 {
		return httpx.Err(400, "invalid_query", "country must be a 2-letter code")
	}
	var parent any
	if p := c.Query("parent"); p != "" {
		id, err := uuid.Parse(p)
		if err != nil {
			return httpx.Err(400, "invalid_query", "parent must be a region id")
		}
		parent = id
	}
	level := c.Query("level")
	if level != "" && level != "state" && level != "district" {
		return httpx.Err(400, "invalid_query", "level must be state or district")
	}
	return m.send(c, `SELECT id::text AS id, parent_id::text AS parent_id, level, code, name, names FROM regions
		WHERE country_code=$1 AND ($2::uuid IS NULL OR parent_id=$2::uuid) AND ($3='' OR level=$3)
		ORDER BY name`, country, parent, level)
}

func (m *Module) units(c fiber.Ctx) error {
	return m.send(c, `SELECT code, kind, names, to_base::float8 AS to_base, country_code, region_id::text AS region_id FROM units
		WHERE active AND (country_code IS NULL OR country_code=$1) ORDER BY kind, to_base`, c.Query("country", "IN"))
}

func (m *Module) lookupLists(c fiber.Ctx) error {
	return m.send(c, `SELECT key, names, version FROM lookup_lists ORDER BY key`)
}

func (m *Module) lookup(c fiber.Ctx) error {
	var exists bool
	if err := m.d.DB.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM lookup_lists WHERE key=$1)`, c.Params("key")).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.ErrNotFound
	}
	return m.send(c, `SELECT id::text AS id, code, labels, sort, active, merged_into::text AS merged_into, attrs FROM lookup_values
		WHERE list_key=$1 ORDER BY sort, code`, c.Params("key"))
}
