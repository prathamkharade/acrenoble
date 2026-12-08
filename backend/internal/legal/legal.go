// Package legal renders the public privacy policy and terms pages (/privacy.html, /terms.html) from HTML templates
// and the operator details staff keep in the admin panel (platform_settings key "legal"). A blank detail renders as a
// yellow "FILL-IN" marker, so an unfinished page is visible as such; GET /v1/admin/legal says what is still blank.
package legal

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/audit"
	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
)

//go:embed templates/*.html
var files embed.FS

// Field is one detail the pages need.
type Field struct {
	Key   string `json:"key"`
	Max   int    `json:"max"`
	Pages string `json:"pages"` // privacy, terms or both
}

// Fields in the order the admin form shows them.
var Fields = []Field{
	{"operator_name", 200, "both"},
	{"operator_address", 400, "both"},
	{"privacy_email", 200, "privacy"},
	{"support_email", 200, "terms"},
	{"host_provider", 200, "privacy"},
	{"messaging_providers", 300, "privacy"},
	{"grievance_name", 200, "privacy"},
	{"grievance_email", 200, "privacy"},
	{"grievance_address", 400, "privacy"},
	{"prices_terms", 2000, "terms"},
	{"liability_cap", 100, "terms"},
	{"jurisdiction_city", 100, "terms"},
}

func known(k string) (Field, bool) {
	for _, f := range Fields {
		if f.Key == k {
			return f, true
		}
	}
	return Field{}, false
}

var pages = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for _, name := range []string{"privacy", "terms"} {
		t := template.New(name + ".html").Funcs(template.FuncMap{"fill": func(string, string) template.HTML { return "" }})
		out[name] = template.Must(t.ParseFS(files, "templates/"+name+".html"))
	}
	return out
}()

// Render writes page ("privacy" or "terms") with values; blanks become FILL-IN markers.
func Render(page string, values map[string]string) ([]byte, error) {
	t, ok := pages[page]
	if !ok {
		return nil, errors.New("unknown page")
	}
	t, err := t.Clone()
	if err != nil {
		return nil, err
	}
	t.Funcs(template.FuncMap{"fill": func(key, hint string) template.HTML {
		if v := strings.TrimSpace(values[key]); v != "" {
			return template.HTML(template.HTMLEscapeString(v))
		}
		return template.HTML(`<span class="fill">FILL-IN: ` + template.HTMLEscapeString(hint) + `</span>`)
	}})
	var b bytes.Buffer
	err = t.Execute(&b, nil)
	return b.Bytes(), err
}

type module struct{ d *kit.Deps }

type settings struct {
	Values  map[string]string `json:"values"`
	Version int               `json:"version"`
	Missing []string          `json:"missing"`
	Fields  []Field           `json:"fields"`
}

func load(c fiber.Ctx, q db.Querier) (settings, error) {
	var s settings
	var raw []byte
	err := q.QueryRow(c, `SELECT value, version FROM platform_settings WHERE key='legal'`).Scan(&raw, &s.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		s.Version = 0
	} else if err != nil {
		return s, err
	}
	s.Values = map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &s.Values)
	}
	s.Missing = []string{}
	for _, f := range Fields {
		if strings.TrimSpace(s.Values[f.Key]) == "" {
			s.Missing = append(s.Missing, f.Key)
		}
	}
	s.Fields = Fields
	return s, nil
}

// RegisterPublic mounts GET /privacy.html and /terms.html (also without .html) on the app root.
func RegisterPublic(app *fiber.App, d *kit.Deps) {
	m := &module{d}
	for _, p := range []string{"privacy", "terms"} {
		h := m.page(p)
		app.Get("/"+p+".html", h)
		app.Get("/"+p, h)
	}
}

// RegisterAdmin mounts GET/PUT /v1/admin/legal: support reads, super_admin edits.
func RegisterAdmin(r fiber.Router, d *kit.Deps) {
	m := &module{d}
	g := r.Group("/legal", httpx.RequireRole("super_admin", "support"))
	g.Get("/", m.get)
	g.Put("/", httpx.RequireRole("super_admin"), m.put)
}

func (m *module) page(name string) fiber.Handler {
	return func(c fiber.Ctx) error {
		s, err := load(c, m.d.DB)
		if err != nil {
			return err
		}
		b, err := Render(name, s.Values)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
		c.Set(fiber.HeaderCacheControl, "public, max-age=300")
		return c.Send(b)
	}
}

func (m *module) get(c fiber.Ctx) error {
	s, err := load(c, m.d.DB)
	if err != nil {
		return err
	}
	return c.JSON(s)
}

type putIn struct {
	Values  map[string]*string `json:"values"`
	Version int                `json:"version"`
}

// put changes the given keys (null or "" clears one); others stay. Version-checked.
func (m *module) put(c fiber.Ctx) error {
	var in putIn
	if err := c.Bind().Body(&in); err != nil || in.Values == nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	fields := map[string]string{}
	for k, v := range in.Values {
		f, ok := known(k)
		switch {
		case !ok:
			fields[k] = "unknown"
		case v != nil && utf8.RuneCountInString(*v) > f.Max:
			fields[k] = "too_long"
		case v != nil && strings.HasSuffix(k, "_email") && strings.TrimSpace(*v) != "" && !strings.Contains(*v, "@"):
			fields[k] = "invalid"
		}
	}
	if len(fields) > 0 {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
	}
	by := httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	cur, err := load(c, tx)
	if err != nil {
		return err
	}
	if cur.Version != in.Version {
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": cur})
	}
	changed := []string{}
	for k, v := range in.Values {
		nv := ""
		if v != nil {
			nv = strings.TrimSpace(*v)
		}
		if cur.Values[k] == nv {
			continue
		}
		changed = append(changed, k)
		if nv == "" {
			delete(cur.Values, k)
		} else {
			cur.Values[k] = nv
		}
	}
	b, _ := json.Marshal(cur.Values)
	var byID any
	if by != uuid.Nil {
		byID = by
	}
	if _, err := tx.Exec(c, `INSERT INTO platform_settings(key, value, updated_by) VALUES ('legal', $1, $2)
		ON CONFLICT (key) DO UPDATE SET value=$1, version=platform_settings.version+1, updated_at=now(), updated_by=$2`, b, byID); err != nil {
		return err
	}
	out, err := load(c, tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	if len(changed) > 0 { // which details changed, never their values
		audit.Log(c, m.d.DB, m.d.Log, by, audit.LegalChanged, m.d.IPHash(c), map[string]any{"keys": changed})
	}
	return c.JSON(out)
}
