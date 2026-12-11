package stock

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
)

// Parties: suppliers, buyers, service providers… contact_name is T1, phone is T2
// (AES-GCM via secure.Keyring; never logged, never in record_history).

var (
	partyKinds = []string{"supplier", "buyer", "service", "labour_contractor", "lab", "vet", "transporter", "lender", "insurer", "government"}
	gstinRe    = regexp.MustCompile(`^[0-9A-Z]{15}$`)
	phoneRe    = regexp.MustCompile(`^\+?[0-9 ()-]{6,20}$`)
)

type partyIn struct {
	Kind        opt[string]    `json:"kind"`
	Name        opt[string]    `json:"name"`
	ContactName opt[string]    `json:"contact_name"`
	Phone       opt[string]    `json:"phone"`
	GSTIN       opt[string]    `json:"gstin"`
	Terms       opt[string]    `json:"terms"`
	CreditDays  opt[int]       `json:"credit_days"`
	Rating      opt[int]       `json:"rating"`
	Products    opt[[]string]  `json:"products"`
	Notes       opt[string]    `json:"notes"`
	ID          opt[uuid.UUID] `json:"id"`
	Version     int            `json:"version"`
}

func (m *Module) checkParty(in *partyIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	if in.Kind.Set || creating {
		if !slices.Contains(partyKinds, in.Kind.V) {
			f["kind"] = "invalid"
		}
		v["kind"] = in.Kind.V
	}
	if in.Name.Set || creating {
		n := strings.TrimSpace(in.Name.V)
		if n == "" || len([]rune(n)) > 160 {
			f["name"] = "required"
		}
		v["name"] = n
	}
	text := func(key string, o opt[string], max int) {
		if !o.Set {
			return
		}
		s := strings.TrimSpace(o.V)
		if len([]rune(s)) > max {
			f[key] = "too_long"
		}
		v[key] = s
	}
	text("contact_name", in.ContactName, 120)
	text("terms", in.Terms, 500)
	text("notes", in.Notes, 4000)
	if in.GSTIN.Set {
		g := strings.ToUpper(strings.TrimSpace(in.GSTIN.V))
		if g != "" && !gstinRe.MatchString(g) {
			f["gstin"] = "invalid"
		}
		v["gstin"] = g
	}
	if in.Phone.Set {
		p := strings.TrimSpace(in.Phone.V)
		switch {
		case p == "":
			v["phone_enc"] = nil
		case !phoneRe.MatchString(p):
			f["phone"] = "invalid"
		default:
			enc, err := m.d.Keys.Encrypt([]byte(p))
			if err != nil {
				return nil, err
			}
			v["phone_enc"] = enc
		}
	}
	if in.CreditDays.Set {
		if !in.CreditDays.Null && (in.CreditDays.V < 0 || in.CreditDays.V > 365) {
			f["credit_days"] = "invalid"
		}
		v["credit_days"] = in.CreditDays.val()
	}
	if in.Rating.Set {
		if !in.Rating.Null && (in.Rating.V < 1 || in.Rating.V > 5) {
			f["rating"] = "invalid"
		}
		v["rating"] = in.Rating.val()
	}
	if in.Products.Set {
		ps := in.Products.V
		if ps == nil {
			ps = []string{}
		}
		if len(ps) > 50 {
			f["products"] = "too_long"
		}
		v["products"] = ps
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const partyJSON = `to_jsonb(t) - 'search' - 'org_id' - 'phone_enc' || jsonb_build_object('phone_enc', encode(t.phone_enc, 'base64'),
	'score', vendor_score(t.id))`

// decryptPhone swaps phone_enc (base64 ciphertext) for the plain phone.
func (m *Module) decryptPhone(j json.RawMessage) (json.RawMessage, error) {
	var row map[string]any
	if err := json.Unmarshal(j, &row); err != nil {
		return nil, err
	}
	row["phone"] = nil
	if s, ok := row["phone_enc"].(string); ok && s != "" {
		if b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(s, "\n", "")); err == nil {
			if pt, err := m.d.Keys.Decrypt(b); err == nil {
				row["phone"] = string(pt)
			}
		}
	}
	delete(row, "phone_enc")
	return json.Marshal(row)
}

func (m *Module) fetchParty(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+partyJSON+` FROM parties t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return m.decryptPhone(j)
}

var partySpec = listquery.Spec{
	Filters: map[string]listquery.Field{"kind": {Column: "t.kind", Type: listquery.Text}, "rating": {Column: "t.rating", Type: listquery.Int}},
	Sorts: map[string]listquery.Field{"name": {Column: "t.name", Type: listquery.Text}, "rating": {Column: "coalesce(t.rating,0)", Type: listquery.Int},
		"updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "name", IDColumn: "t.id", SearchColumn: "t.search", FuzzyColumn: "t.name",
}

func (m *Module) listParties(c fiber.Ctx) error {
	return m.page(c, partySpec, "SELECT ("+partyJSON+")", " FROM parties t", "t.org_id = $1 AND t.deleted_at IS NULL", m.decryptPhone)
}

func (m *Module) getParty(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchParty(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createParty(c fiber.Ctx) error {
	var in partyIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkParty(&in, true)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	cols, args := []string{"org_id", "created_by", "updated_by"}, []any{org, by, by}
	if in.ID.Set && !in.ID.Null {
		cols, args = append(cols, "id"), append(args, in.ID.V)
	}
	return m.insert(c, "parties", cols, args, v, func(tx pgx.Tx, id uuid.UUID) (json.RawMessage, error) { return m.fetchParty(c, tx, id) })
}

func (m *Module) updateParty(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in partyIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkParty(&in, false)
	if err != nil {
		return err
	}
	return m.update(c, "parties", id, in.Version, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchParty(c, q, id) })
}

func (m *Module) deleteParty(c fiber.Ctx) error { return m.softDelete(c, "parties", "") }
