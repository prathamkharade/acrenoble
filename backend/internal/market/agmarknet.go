package market

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Agmarknet daily prices from data.gov.in ("Current daily price of various commodities from various markets
// (Mandi)"). The job runs hourly and does real work at most once every 20 hours: for every state an org is in, it
// reads the day's records, keeps the commodities that match a shared catalogue crop by name (or attrs.agmarknet),
// and upserts them as shared rows (org NULL, source api, ₹ per quintal). The key rides in the query string, so the
// request URL is never logged.

const agmarknetResource = "9ef84268-d588-465a-a308-a864a43d0070"

type Agmarknet struct {
	Key, Endpoint string
	HTTP          *http.Client
}

// NewAgmarknet returns nil when there is no key (the job then does nothing).
func NewAgmarknet(key, endpoint string) *Agmarknet {
	if key == "" {
		return nil
	}
	return &Agmarknet{Key: key, Endpoint: strings.TrimRight(endpoint, "/"), HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// num accepts a JSON number or a numeric string (the API sends both).
type num struct {
	V  float64
	OK bool
}

func (n *num) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" || s == "NR" {
		return nil
	}
	x, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	if err != nil {
		return nil // a bad price drops that row, not the page
	}
	n.V, n.OK = x, true
	return nil
}

type agRecord struct {
	State       string `json:"state"`
	District    string `json:"district"`
	Market      string `json:"market"`
	Commodity   string `json:"commodity"`
	Variety     string `json:"variety"`
	Grade       string `json:"grade"`
	ArrivalDate string `json:"arrival_date"`
	Min         num    `json:"min_price"`
	Max         num    `json:"max_price"`
	Modal       num    `json:"modal_price"`
}

type agPage struct {
	Records []agRecord `json:"records"`
	Total   int        `json:"total"`
}

// Page reads one page of a state's records.
func (a *Agmarknet) Page(ctx context.Context, state string, offset, limit int) (agPage, error) {
	q := url.Values{"api-key": {a.Key}, "format": {"json"}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limit)},
		"filters[state]": {state}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Endpoint+"/resource/"+agmarknetResource+"?"+q.Encode(), nil)
	if err != nil {
		return agPage{}, err
	}
	res, err := a.HTTP.Do(req)
	if err != nil {
		return agPage{}, fmt.Errorf("agmarknet: request failed") // the URL holds the key: never wrap it
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return agPage{}, fmt.Errorf("agmarknet: status %d", res.StatusCode)
	}
	var p agPage
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 16<<20)).Decode(&p); err != nil {
		return agPage{}, fmt.Errorf("agmarknet: bad response")
	}
	return p, nil
}

const (
	agPageSize = 500
	agMaxPages = 40
)

// Job is the hourly worker entry; it fetches when the last api row is older than 20 hours.
func Job(pool *pgxpool.Pool, a *Agmarknet) func(context.Context) error {
	return func(ctx context.Context) error {
		if a == nil {
			return nil
		}
		var fresh bool
		if err := pool.QueryRow(ctx, `SELECT coalesce(max(updated_at) > now() - interval '20 hours', false) FROM market_prices
			WHERE source='api'`).Scan(&fresh); err != nil || fresh {
			return err
		}
		_, err := Fetch(ctx, pool, a)
		return err
	}
}

// Fetch pulls every org state's prices and returns how many rows it wrote.
func Fetch(ctx context.Context, pool *pgxpool.Pool, a *Agmarknet) (int, error) {
	rows, err := pool.Query(ctx, `SELECT DISTINCT r.name FROM orgs o JOIN regions r ON r.id = o.region_id WHERE r.level = 'state' ORDER BY 1`)
	if err != nil {
		return 0, err
	}
	var states []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return 0, err
		}
		states = append(states, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	crops := map[string]*uuid.UUID{}
	n := 0
	for _, st := range states {
		for page := 0; page < agMaxPages; page++ {
			p, err := a.Page(ctx, st, page*agPageSize, agPageSize)
			if err != nil {
				return n, err
			}
			w, err := store(ctx, pool, crops, p.Records)
			n += w
			if err != nil {
				return n, err
			}
			if len(p.Records) < agPageSize || (page+1)*agPageSize >= p.Total {
				break
			}
		}
	}
	return n, nil
}

// store upserts one page in a transaction; unknown commodities and unpriced rows are skipped.
func store(ctx context.Context, pool *pgxpool.Pool, crops map[string]*uuid.UUID, recs []agRecord) (int, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	n := 0
	for _, r := range recs {
		name := strings.ToLower(strings.TrimSpace(r.Commodity))
		if _, ok := crops[name]; !ok {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM catalog_items WHERE kind='crop' AND status='approved' AND merged_into IS NULL
				AND (lower(name) = $1 OR lower(attrs->>'agmarknet') = $1) ORDER BY id LIMIT 1`, name).Scan(&id)
			crops[name] = nil
			if err == nil {
				crops[name] = &id
			}
		}
		date, ok := parseDate(r.ArrivalDate)
		if crops[name] == nil || !ok || !r.Modal.OK {
			continue
		}
		in := priceIn{CropID: crops[name], Market: trimTo(r.Market, 120), State: trimTo(r.State, 80), Variety: trimTo(r.Variety, 80),
			Grade: trimTo(r.Grade, 40), Date: date, Unit: "quintal"}
		m := r.Modal.V
		in.Modal = &m
		if r.Min.OK && r.Min.V <= m {
			x := r.Min.V
			in.Min = &x
		}
		if r.Max.OK && r.Max.V >= m {
			x := r.Max.V
			in.Max = &x
		}
		if in.Market == "" || badNum(in.Modal) || badNum(in.Min) || badNum(in.Max) {
			continue
		}
		if _, _, err := upsert(ctx, tx, nil, nil, "api", &in); err != nil {
			return 0, err
		}
		n++
	}
	return n, tx.Commit(ctx)
}

func trimTo(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}
