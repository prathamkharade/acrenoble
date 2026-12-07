// Package ask is "Ask your farm" (M10c-B8): a question in plain words answered by the Claude API from the org's
// own data. Server-side only; opt-in per org; off when ANTHROPIC_API_KEY is empty.
//
//	GET  /v1/ask/settings  reports.view   {available, enabled, enabled_at, used_today, daily_limit}
//	PUT  /v1/ask/settings  settings.edit  {enabled}
//	POST /v1/ask           reports.view   {question, history?:[{q,a}]} → {answer, tools:[…], model, ai:true}
//
// The model can only read: its tools are whitelisted GET endpoints of this API, run in-process with the
// asker's own token, so permissions, farm scope and see_money apply exactly as in the app. Endpoints that
// mainly hold people's personal data (people, members, attendance, worker money, parties, sales, /me) are not
// offered. Questions and answers are not stored; ask_usage keeps daily counts only.
package ask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/gofiber/fiber/v3"

	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/perm"
)

// Caller runs GET /v1+path inside the API with the given Authorization header.
type Caller func(ctx context.Context, path, authorization string) (status int, body []byte, err error)

const (
	maxQuestion  = 1000
	maxTurns     = 6
	maxAnswer    = 4000
	maxRounds    = 8        // model ↔ tools round trips per question
	maxToolBytes = 24 << 10 // per tool result sent to the model
)

var (
	errOff      = httpx.Err(403, "ask_disabled", "Ask your farm is off for this farm. An admin can turn it on in Settings.")
	errNoKey    = httpx.Err(503, "ask_unavailable", "Ask your farm is not set up on this server.")
	errLimit    = httpx.Err(429, "ask_limit", "Today's questions for this farm are used up. Try again tomorrow.")
	errUpstream = httpx.Err(502, "ask_failed", "The assistant could not answer just now. Try again.")
	errRefused  = httpx.Err(422, "ask_refused", "The assistant cannot answer that question.")
)

type Module struct {
	d      *kit.Deps
	call   Caller
	client *anthropic.Client // nil = no key
}

func Register(r fiber.Router, d *kit.Deps, call Caller) {
	m := &Module{d: d, call: call}
	if d.Cfg.AnthropicKey != "" {
		c := anthropic.NewClient(option.WithAPIKey(d.Cfg.AnthropicKey), option.WithBaseURL(d.Cfg.AnthropicEndpoint),
			option.WithRequestTimeout(90*time.Second), option.WithMaxRetries(2))
		m.client = &c
	}
	r.Get("/settings", perm.Require("reports.view"), m.getSettings)
	r.Put("/settings", perm.Require("settings.edit"), m.putSettings)
	r.Post("/", perm.Require("reports.view"), m.ask)
}

func (m *Module) getSettings(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	var enabled bool
	var at *time.Time
	var used int
	err := m.d.DB.QueryRow(c, `SELECT o.ask_enabled, o.ask_enabled_at, coalesce((SELECT u.questions FROM ask_usage u
			WHERE u.org_id=o.id AND u.day=(now() AT TIME ZONE co.timezone)::date), 0)
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&enabled, &at, &used)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"available": m.client != nil, "enabled": enabled, "enabled_at": at, "used_today": used,
		"daily_limit": m.d.Cfg.AskDailyLimit, "model": m.d.Cfg.AskModel})
}

func (m *Module) putSettings(c fiber.Ctx) error {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil || in.Enabled == nil {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "enabled is required", Fields: map[string]string{"enabled": "required"}}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := tx.Exec(c, `UPDATE orgs SET ask_enabled=$2, ask_enabled_at=CASE WHEN $2 THEN now() END WHERE id=$1`, org, *in.Enabled); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "orgs", EntityID: org, Op: "update", By: by,
		Diff: map[string]any{"ask_enabled": *in.Enabled}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return m.getSettings(c)
}

type turn struct {
	Q string `json:"q"`
	A string `json:"a"`
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (m *Module) ask(c fiber.Ctx) error {
	var in struct {
		Question string `json:"question"`
		History  []turn `json:"history"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return httpx.Err(400, "bad_request", "Invalid JSON")
	}
	q := strings.TrimSpace(in.Question)
	if q == "" || len([]rune(q)) > maxQuestion || len(in.History) > maxTurns {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Ask a question of up to 1000 characters", Fields: map[string]string{"question": "invalid"}}
	}
	if m.client == nil {
		return errNoKey
	}
	org := httpx.OrgID(c)
	var enabled bool
	var lang, tz, orgName string
	if err := m.d.DB.QueryRow(c, `SELECT o.ask_enabled, o.language, co.timezone, o.name FROM orgs o JOIN countries co ON co.code=o.country_code
		WHERE o.id=$1`, org).Scan(&enabled, &lang, &tz, &orgName); err != nil {
		return err
	}
	if !enabled {
		return errOff
	}
	// count the question first (a failed answer still used the API); refuse past the daily limit
	var used int
	if err := m.d.DB.QueryRow(c, `INSERT INTO ask_usage(org_id, day, questions)
		SELECT $1, (now() AT TIME ZONE $2)::date, 1
		ON CONFLICT (org_id, day) DO UPDATE SET questions=ask_usage.questions+1 RETURNING questions`, org, tz).Scan(&used); err != nil {
		return err
	}
	if used > m.d.Cfg.AskDailyLimit {
		_, _ = m.d.DB.Exec(c, `UPDATE ask_usage SET questions=questions-1 WHERE org_id=$1 AND day=(now() AT TIME ZONE $2)::date`, org, tz)
		return errLimit
	}

	msgs := make([]anthropic.MessageParam, 0, 2*len(in.History)+1)
	for _, t := range in.History {
		if a, b := clip(t.Q, maxQuestion), clip(t.A, maxAnswer); a != "" && b != "" {
			msgs = append(msgs, anthropic.NewUserMessage(anthropic.NewTextBlock(a)), anthropic.NewAssistantMessage(anthropic.NewTextBlock(b)))
		}
	}
	msgs = append(msgs, anthropic.NewUserMessage(anthropic.NewTextBlock(q)))

	ctx, cancel := context.WithTimeout(c, 3*time.Minute)
	defer cancel()
	auth := c.Get(fiber.HeaderAuthorization)
	loc, _ := time.LoadLocation(tz)
	if loc == nil {
		loc = time.UTC
	}
	system := []anthropic.TextBlockParam{
		{Text: systemPrompt, CacheControl: anthropic.NewCacheControlEphemeralParam()},
		{Text: fmt.Sprintf("Farm: %s. Today is %s (time zone %s). Answer in the language with code %q unless the question is in another language.",
			orgName, time.Now().In(loc).Format("Monday 2 January 2006"), tz, lang)},
	}
	var toolsUsed []string
	var inTok, outTok int64
	defer func() {
		// usage only; never the question or answer
		_, _ = m.d.DB.Exec(context.Background(), `UPDATE ask_usage SET input_tokens=input_tokens+$3, output_tokens=output_tokens+$4
			WHERE org_id=$1 AND day=(now() AT TIME ZONE $2)::date`, org, tz, inTok, outTok)
	}()
	model := m.d.Cfg.AskModel
	for round := 0; round < maxRounds; round++ {
		resp, err := m.client.Messages.New(ctx, anthropic.MessageNewParams{
			Model:     anthropic.Model(model),
			MaxTokens: 16000,
			System:    system,
			Tools:     toolParams,
			Messages:  msgs,
		})
		if err != nil {
			var apiErr *anthropic.Error
			if errors.As(err, &apiErr) {
				m.d.Log.Warn("ask: claude api error", "status", apiErr.StatusCode)
			} else {
				m.d.Log.Warn("ask: claude api unreachable")
			}
			return errUpstream
		}
		inTok += resp.Usage.InputTokens + resp.Usage.CacheReadInputTokens + resp.Usage.CacheCreationInputTokens
		outTok += resp.Usage.OutputTokens
		switch resp.StopReason {
		case anthropic.StopReasonRefusal:
			// fallback: ask the same conversation once more on the fallback model, then give up
			if fb := m.d.Cfg.AskFallbackModel; fb != "" && fb != model {
				m.d.Log.Info("ask: refused, trying the fallback model")
				model = fb
				continue
			}
			return errRefused
		case anthropic.StopReasonToolUse:
		default: // end_turn, max_tokens, stop_sequence
			var b strings.Builder
			for _, blk := range resp.Content {
				if t, ok := blk.AsAny().(anthropic.TextBlock); ok {
					b.WriteString(t.Text)
				}
			}
			ans := strings.TrimSpace(b.String())
			if ans == "" {
				return errUpstream
			}
			if toolsUsed == nil {
				toolsUsed = []string{}
			}
			return c.JSON(fiber.Map{"answer": ans, "tools": toolsUsed, "model": model, "ai": true})
		}
		msgs = append(msgs, resp.ToParam())
		var results []anthropic.ContentBlockParamUnion
		for _, blk := range resp.Content {
			tu, ok := blk.AsAny().(anthropic.ToolUseBlock)
			if !ok {
				continue
			}
			out, isErr := m.runTool(ctx, tu.Name, []byte(tu.JSON.Input.Raw()), auth)
			toolsUsed = append(toolsUsed, tu.Name)
			results = append(results, anthropic.NewToolResultBlock(tu.ID, out, isErr))
		}
		msgs = append(msgs, anthropic.NewUserMessage(results...))
	}
	return errUpstream
}

// ---------------------------------------------------------------- tools

const systemPrompt = `You answer questions from the people who run a farm, using only the farm's own records, which you
read with the tools. Every tool is read-only: you cannot change anything, so if asked to do something, say how to
do it in the app instead. Use as few tool calls as answer the question. Amounts are in the farm's currency and
areas in square metres unless a field says otherwise (1 acre = 4046.86 m², 1 hectare = 10000 m²). When a tool
returns not_found or forbidden, this person may not see that part of the farm: say so plainly, and do not guess.
If the records do not hold the answer, say what is missing. Be short and concrete: numbers with units, names of
fields, crops and items as the records spell them. You are an AI assistant; say so if asked. Do not give
pesticide doses or medical advice beyond what the farm's own records and product labels say.`

type tool struct {
	name, desc string
	path       string   // fixed path; {id} is filled from the id input
	query      []string // allowed query keys (copied as given)
}

var tools = []tool{
	{"insights_summary", "Season or year summary: area, yield, revenue, costs, cost of production, per field and crop. Query: year, season, farm_id.", "/insights/summary", []string{"year", "season", "farm_id"}},
	{"insights_months", "One figure by month this year with last year (e.g. yield, revenue, expenses, water). Query: year, metric.", "/insights/months", []string{"year", "metric", "farm_id"}},
	{"insights_year_on_year", "Year-on-year comparison of the main figures. Query: year.", "/insights/yoy", []string{"year", "farm_id"}},
	{"insights_batch", "Figures for one crop batch (cost per kg, yield, inputs). Needs id.", "/insights/batches/{id}", nil},
	{"insights_field", "Figures for one field. Needs id.", "/insights/fields/{id}", nil},
	{"alerts", "Open alerts (low stock, overdue tasks, budget, sensors, expiries...). Query: status (live|all).", "/alerts", []string{"status", "limit"}},
	{"search", "Find things by name across the farm (fields, plots, crops, items, assets...). Query: q.", "/search", []string{"q"}},
	{"farms", "Farms with areas.", "/farms", []string{"q", "limit"}},
	{"fields", "Fields with areas and status. Query: filter[farm_id], q.", "/fields", []string{"q", "filter[farm_id]", "limit"}},
	{"plots", "Plots. Query: filter[field_id], q.", "/plots", []string{"q", "filter[field_id]", "limit"}},
	{"crop_batches", "Crop batches (crop, variety, season, sowing, status). Query: filter[status], filter[season], filter[year], q.", "/crop-batches", []string{"q", "filter[status]", "filter[season]", "filter[year]", "filter[field_id]", "limit"}},
	{"tasks", "Tasks and work done (activities). Query: filter[status][in] (todo,doing,done), overdue=true, filter[type], filter[due_at][gte], filter[due_at][lte], filter[done_at][gte], sort, q.", "/activities",
		[]string{"q", "filter[status][in]", "filter[status]", "overdue", "filter[type]", "filter[due_at][gte]", "filter[due_at][lte]", "filter[done_at][gte]", "filter[done_at][lte]", "filter[field_id]", "filter[crop_batch_id]", "sort", "limit"}},
	{"today", "Today's work list.", "/today", nil},
	{"observations", "Pest, disease and crop observations. Query: filter[kind], filter[severity], filter[open], filter[date][gte].", "/observations", []string{"q", "filter[kind]", "filter[severity]", "filter[open]", "filter[date][gte]", "filter[field_id]", "limit"}},
	{"stock_items", "Stock items with balance, low-stock flag and next expiry. Query: low_stock=true, expiring=true, filter[category], q.", "/items", []string{"q", "low_stock", "expiring", "filter[category]", "limit"}},
	{"stock_moves", "Stock movements. Query: filter[item_id], filter[date][gte].", "/stock-moves", []string{"filter[item_id]", "filter[date][gte]", "filter[date][lte]", "limit"}},
	{"harvest_lots", "Harvest lots (crop, quantity, grade, date). Query: filter[date][gte], filter[date][lte], filter[crop_batch_id].", "/lots", []string{"q", "filter[date][gte]", "filter[date][lte]", "filter[crop_batch_id]", "limit"}},
	{"expenses", "Expenses (category, amount, date). Query: filter[date][gte], filter[date][lte], filter[category].", "/expenses", []string{"q", "filter[date][gte]", "filter[date][lte]", "filter[category]", "limit"}},
	{"budgets", "Budgets with spent so far.", "/budgets", []string{"limit"}},
	{"assets", "Machines and assets (hours, value, status).", "/assets", []string{"q", "limit"}},
	{"breakdowns", "Machine breakdowns.", "/breakdowns", []string{"filter[asset_id]", "limit"}},
	{"meters", "Meters (water, energy, sensors) with last value.", "/meters", []string{"q", "filter[kind]", "limit"}},
	{"irrigation", "Irrigation log.", "/irrigation", []string{"filter[date][gte]", "filter[date][lte]", "limit"}},
	{"lab_tests", "Soil, water and leaf lab tests.", "/lab-tests", []string{"q", "limit"}},
	{"devices", "Sensors and controllers with last seen and battery.", "/devices", []string{"q", "limit"}},
	{"weather", "Weather for a farm: recent days and forecast. Query: farm_id.", "/weather", []string{"farm_id"}},
	{"incidents", "Incidents (weather damage, accidents, pests).", "/incidents", []string{"q", "limit"}},
	{"certifications", "Certifications and their expiry.", "/certifications", []string{"limit"}},
}

var (
	byName     = map[string]tool{}
	toolParams []anthropic.ToolUnionParam
	idRe       = regexp.MustCompile(`^[0-9a-f-]{36}$`)
)

func init() {
	for i := range tools {
		t := tools[i]
		byName[t.name] = t
		props := map[string]any{}
		if strings.Contains(t.path, "{id}") {
			props["id"] = map[string]any{"type": "string", "description": "uuid"}
		}
		for _, k := range t.query {
			props[k] = map[string]any{"type": "string"}
		}
		p := anthropic.ToolParam{Name: t.name, Description: anthropic.String(t.desc),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: props}}
		toolParams = append(toolParams, anthropic.ToolUnionParam{OfTool: &p})
	}
}

// BuildPath turns a tool call into an API path; only the tool's own query keys pass.
func BuildPath(name string, input []byte) (string, error) {
	t, ok := byName[name]
	if !ok {
		return "", errors.New("unknown tool")
	}
	in := map[string]any{}
	if len(input) > 0 {
		if err := json.Unmarshal(input, &in); err != nil {
			return "", errors.New("input is not a JSON object")
		}
	}
	p := t.path
	if strings.Contains(p, "{id}") {
		id, _ := in["id"].(string)
		if !idRe.MatchString(id) {
			return "", errors.New("id must be a uuid")
		}
		p = strings.Replace(p, "{id}", id, 1)
	}
	v := url.Values{}
	for _, k := range t.query {
		switch x := in[k].(type) {
		case string:
			if x != "" {
				v.Set(k, clip(x, 200))
			}
		case float64, bool:
			v.Set(k, fmt.Sprint(x))
		}
	}
	if v.Get("limit") == "" && strings.Contains(strings.Join(t.query, ","), "limit") {
		v.Set("limit", "50")
	}
	if len(v) > 0 {
		p += "?" + v.Encode()
	}
	return p, nil
}

func (m *Module) runTool(ctx context.Context, name string, input []byte, auth string) (string, bool) {
	p, err := BuildPath(name, input)
	if err != nil {
		return `{"error":"` + err.Error() + `"}`, true
	}
	status, body, err := m.call(ctx, p, auth)
	if err != nil {
		return `{"error":"internal"}`, true
	}
	switch {
	case status == 404:
		return `{"error":"not_found"}`, true
	case status == 403:
		return `{"error":"forbidden"}`, true
	case status >= 400:
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &e)
		b, _ := json.Marshal(map[string]any{"error": e.Code, "message": e.Message, "status": status})
		return string(b), true
	}
	if len(body) > maxToolBytes {
		return string(body[:maxToolBytes]) + "\n[truncated: ask with narrower filters]", false
	}
	return string(body), false
}
