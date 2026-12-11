package market

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
)

// CSV import (POST /market-prices/import, body {"csv": "..."}): a header row names the columns (any order, case
// ignored): crop*, market*, date* (YYYY-MM-DD or DD/MM/YYYY), modal*, min, max, unit (default quintal), variety,
// grade, state. The crop is a catalogue crop name the org can use (or its id). Good rows become the org's own rows
// (source import; the same crop/market/variety/grade/day is updated); bad rows come back as errors with their
// line number. At most 5,000 rows and 1 MB.

const (
	importMaxRows  = 5000
	importMaxBytes = 1 << 20
)

type ImportError struct {
	Line  int    `json:"line"`
	Field string `json:"field"`
	Code  string `json:"code"`
}

// cropByName resolves a crop name (or id) to a catalogue crop the org can use; ok=false when none matches.
func cropByName(ctx context.Context, q db.Querier, org uuid.UUID, name string) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM catalog_items WHERE kind='crop' AND merged_into IS NULL
			AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending')))
			AND (lower(name) = lower($1) OR id::text = lower($1))
		ORDER BY origin_org_id = $2 DESC NULLS LAST, status = 'approved' DESC, id LIMIT 1`, strings.TrimSpace(name), org).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, false, nil
	}
	return id, err == nil, err
}

// parseDate accepts 2006-01-02 and 02/01/2006 (Agmarknet and Indian spreadsheets).
func parseDate(s string) (string, bool) {
	s = strings.TrimSpace(s)
	for _, f := range []string{"2006-01-02", "02/01/2006", "2/1/2006", "02-01-2006"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.Format("2006-01-02"), true
		}
	}
	return "", false
}

func parseNum(s string) (*float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if s == "" {
		return nil, true
	}
	x, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, false
	}
	return &x, true
}

// upsert writes one checked row (org rows: manual/import; shared rows: api with org nil) and reports whether it
// was new.
func upsert(ctx context.Context, tx pgx.Tx, org *uuid.UUID, by *uuid.UUID, source string, in *priceIn) (uuid.UUID, bool, error) {
	v := in.values()
	var id uuid.UUID
	var created bool
	err := tx.QueryRow(ctx, `INSERT INTO market_prices(org_id, crop_id, variety, grade, market, state, date, min, max, modal, unit, source,
			created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)
		ON CONFLICT (coalesce(org_id, '00000000-0000-0000-0000-000000000000'::uuid), crop_id, lower(market), variety, grade, date)
			WHERE deleted_at IS NULL
		DO UPDATE SET min=EXCLUDED.min, max=EXCLUDED.max, modal=EXCLUDED.modal, unit=EXCLUDED.unit, state=EXCLUDED.state,
			source=EXCLUDED.source, version=market_prices.version+1, updated_by=EXCLUDED.updated_by
		RETURNING id, xmax = 0`,
		org, v["crop_id"], v["variety"], v["grade"], v["market"], v["state"], v["date"], v["min"], v["max"], v["modal"], v["unit"],
		source, by).Scan(&id, &created)
	return id, created, err
}

func (m *Module) importCSV(c fiber.Ctx) error {
	var body struct {
		CSV string `json:"csv"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	if strings.TrimSpace(body.CSV) == "" {
		return validation(map[string]string{"csv": "required"})
	}
	if len(body.CSV) > importMaxBytes {
		return validation(map[string]string{"csv": "too_large"})
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(body.CSV, "\ufeff")))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	head, err := r.Read()
	if err != nil {
		return validation(map[string]string{"csv": "invalid"})
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	for _, need := range []string{"crop", "market", "date", "modal"} {
		if _, ok := col[need]; !ok {
			return validation(map[string]string{"csv": "missing_" + need})
		}
	}
	cell := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	crops := map[string]*uuid.UUID{}
	errs := []ImportError{}
	created, updated, line := 0, 0, 1
	for {
		rec, err := r.Read()
		line++
		if err == io.EOF {
			break
		}
		if err != nil {
			errs = append(errs, ImportError{Line: line, Field: "csv", Code: "invalid"})
			continue
		}
		if strings.TrimSpace(strings.Join(rec, "")) == "" {
			continue
		}
		if created+updated+len(errs) >= importMaxRows {
			return validation(map[string]string{"csv": "too_many_rows"})
		}
		in := priceIn{Market: cell(rec, "market"), Variety: cell(rec, "variety"), Grade: cell(rec, "grade"), State: cell(rec, "state"),
			Unit: strings.ToLower(cell(rec, "unit"))}
		name := strings.ToLower(cell(rec, "crop"))
		if _, ok := crops[name]; !ok {
			id, found, err := cropByName(c, tx, org, name)
			if err != nil {
				return err
			}
			crops[name] = nil
			if found {
				crops[name] = &id
			}
		}
		in.CropID = crops[name]
		bad := ""
		if in.CropID == nil {
			bad = "crop"
		}
		if d, ok := parseDate(cell(rec, "date")); ok {
			in.Date = d
		} else if bad == "" {
			bad = "date"
		}
		var ok bool
		for _, n := range []struct {
			key string
			dst **float64
		}{{"modal", &in.Modal}, {"min", &in.Min}, {"max", &in.Max}} {
			if *n.dst, ok = parseNum(cell(rec, n.key)); !ok && bad == "" {
				bad = n.key
			}
		}
		if bad != "" {
			errs = append(errs, ImportError{Line: line, Field: bad, Code: "invalid"})
			continue
		}
		f, err := check(c, tx, org, &in)
		if err != nil {
			return err
		}
		if len(f) > 0 {
			for _, k := range []string{"crop_id", "market", "date", "modal", "min", "max", "unit", "variety", "grade", "state"} {
				if code, ok := f[k]; ok {
					errs = append(errs, ImportError{Line: line, Field: strings.TrimSuffix(k, "_id"), Code: code})
					break
				}
			}
			continue
		}
		id, isNew, err := upsert(c, tx, &org, &by, "import", &in)
		if err != nil {
			return err
		}
		op := "update"
		if isNew {
			op = "create"
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "market_prices", EntityID: id, Op: op, By: by, Diff: in.values()}); err != nil {
			return err
		}
		if isNew {
			created++
		} else {
			updated++
		}
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"created": created, "updated": updated, "errors": errs})
}
