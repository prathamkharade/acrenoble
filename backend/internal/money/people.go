package money

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// People: workers and family members without a login (name T1, phones T2; no photo,
// address, bank or ID numbers). `balance` = what the worker owes the farm (negative: the
// farm owes the worker); shown only with worker_money.view and see_money.

var (
	personTypes = []string{"permanent", "seasonal", "daily", "contract", "family"}
	wageTypes   = []string{"daily", "monthly", "piece"}
	phoneRe     = regexp.MustCompile(`^\+?[0-9 ()-]{6,20}$`)
)

type personIn struct {
	ID                   opt[uuid.UUID]   `json:"id"`
	Name                 opt[string]      `json:"name"`
	Type                 opt[string]      `json:"type"`
	Phone                opt[string]      `json:"phone"`
	EmergencyContactName opt[string]      `json:"emergency_contact_name"`
	EmergencyPhone       opt[string]      `json:"emergency_phone"`
	Job                  opt[uuid.UUID]   `json:"job"`
	Skills               opt[[]uuid.UUID] `json:"skills"`
	WageType             opt[string]      `json:"wage_type"`
	WageRate             opt[float64]     `json:"wage_rate"`
	JoinedOn             opt[string]      `json:"joined_on"`
	LeftOn               opt[string]      `json:"left_on"`
	Accommodation        opt[bool]        `json:"accommodation"`
	UserID               opt[uuid.UUID]   `json:"user_id"`
	PartyID              opt[uuid.UUID]   `json:"party_id"`
	FarmID               opt[uuid.UUID]   `json:"farm_id"`
	Active               opt[bool]        `json:"active"`
	Notes                opt[string]      `json:"notes"`
	Version              int              `json:"version"`
}

func (m *Module) checkPerson(c fiber.Ctx, in *personIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if in.Name.Set || creating {
		n := strings.TrimSpace(in.Name.V)
		if n == "" || len([]rune(n)) > 120 {
			f["name"] = "required"
		}
		v["name"] = n
	}
	if in.Type.Set || creating {
		t := in.Type.V
		if !in.Type.Set {
			t = "daily"
		}
		if !slices.Contains(personTypes, t) {
			f["type"] = "invalid"
		}
		v["type"] = t
	}
	text(in.EmergencyContactName, "emergency_contact_name", 120, f, v)
	text(in.Notes, "notes", 4000, f, v)
	if err := m.encryptPhone(in.Phone, "phone_enc", f, v); err != nil {
		return nil, err
	}
	if err := m.encryptPhone(in.EmergencyPhone, "emergency_phone_enc", f, v); err != nil {
		return nil, err
	}
	if in.Job.Set {
		if !in.Job.Null {
			if ok, err := lookupOK(c, q, "job", in.Job.V); err != nil {
				return nil, err
			} else if !ok {
				f["job"] = "invalid"
			}
		}
		v["job"] = in.Job.val()
	}
	if in.Skills.Set {
		s := in.Skills.V
		if s == nil {
			s = []uuid.UUID{}
		}
		var n int
		if err := q.QueryRow(c, `SELECT count(*) FROM lookup_values WHERE id = ANY($1) AND list_key='skill'`, s).Scan(&n); err != nil {
			return nil, err
		}
		if n != len(s) || len(s) > 20 {
			f["skills"] = "invalid"
		}
		v["skills"] = s
	}
	if in.WageType.Set {
		if !in.WageType.Null && !slices.Contains(wageTypes, in.WageType.V) {
			f["wage_type"] = "invalid"
		}
		v["wage_type"] = in.WageType.val()
	}
	if in.WageRate.Set {
		if !in.WageRate.Null && (in.WageRate.V < 0 || math.IsInf(in.WageRate.V, 0)) {
			f["wage_rate"] = "invalid"
		}
		v["wage_rate"] = in.WageRate.val()
	}
	optDate(in.JoinedOn, "joined_on", f, v)
	optDate(in.LeftOn, "left_on", f, v)
	if in.Accommodation.Set {
		v["accommodation"] = in.Accommodation.V
	}
	if in.Active.Set {
		v["active"] = in.Active.V
	}
	if in.UserID.Set {
		if !in.UserID.Null {
			if ok, err := exists(c, q, `SELECT 1 FROM memberships WHERE user_id=$1 AND org_id=$2`, in.UserID.V, httpx.OrgID(c)); err != nil {
				return nil, err
			} else if !ok {
				f["user_id"] = "invalid"
			}
		}
		v["user_id"] = in.UserID.val()
	}
	if in.PartyID.Set {
		if !in.PartyID.Null {
			if ok, err := inOrg(c, q, "parties", in.PartyID.V); err != nil {
				return nil, err
			} else if !ok {
				f["party_id"] = "invalid"
			}
		}
		v["party_id"] = in.PartyID.val()
	}
	if in.FarmID.Set && !in.FarmID.Null {
		if ok, err := inScope(c, q, "farms", in.FarmID.V); err != nil {
			return nil, err
		} else if ok2, err := inOrg(c, q, "farms", in.FarmID.V); err != nil {
			return nil, err
		} else if !ok || !ok2 {
			f["farm_id"] = "invalid"
		}
	}
	if in.FarmID.Set {
		v["farm_id"] = in.FarmID.val()
	}
	// a scoped member keeps people on their own farms (an org-wide person would vanish from their list)
	if a := perm.FromCtx(c); a != nil && !a.IsOwner && a.Scope != nil && (creating || in.FarmID.Set) && (!in.FarmID.Set || in.FarmID.Null) {
		f["farm_id"] = "required"
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const personSel = `to_jsonb(t) - 'search' - 'org_id' - 'phone_enc' - 'emergency_phone_enc' || jsonb_build_object(
	'phone_enc', encode(t.phone_enc, 'base64'), 'emergency_phone_enc', encode(t.emergency_phone_enc, 'base64'),
	'balance', coalesce(b.balance, 0), 'farm_name', (SELECT name FROM farms WHERE id=t.farm_id))`
const personFrom = ` FROM people t LEFT JOIN worker_balance b ON b.person_id=t.id`

func (m *Module) personPost(c fiber.Ctx) func(json.RawMessage) (json.RawMessage, error) {
	a := perm.FromCtx(c)
	var hide func(json.RawMessage) (json.RawMessage, error)
	switch {
	case !a.SeeMoney:
		hide = func(j json.RawMessage) (json.RawMessage, error) { return strip(j, "balance", "wage_rate") }
	case !a.Can("worker_money.view"):
		hide = func(j json.RawMessage) (json.RawMessage, error) { return strip(j, "balance") }
	}
	return chain(m.decrypt("phone", "emergency_phone"), hide)
}

func (m *Module) fetchPerson(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	if err := scoped404(c, q, "people", id); err != nil {
		return nil, err
	}
	return fetch(c, q, personSel, personFrom, "t.deleted_at IS NULL", id, m.personPost(c))
}

var personSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"type": {Column: "t.type", Type: listquery.Text}, "active": {Column: "t.active", Type: listquery.Bool},
		"job":     {Column: "t.job", Type: listquery.UUID},
		"farm_id": {Column: "t.farm_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"name": {Column: "t.name", Type: listquery.Text}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "name", IDColumn: "t.id", SearchColumn: "t.search", FuzzyColumn: "t.name",
}

func (m *Module) listPeople(c fiber.Ctx) error {
	cond := "t.org_id = $1 AND t.deleted_at IS NULL"
	sc, args := scopeCond(c, "people", 2)
	cond += sc
	if c.Query("owing") == "true" { // balance ≠ 0 (DATA_MODEL filter); money roles only
		a := perm.FromCtx(c)
		if !a.SeeMoney || !a.Can("worker_money.view") {
			return httpx.Err(400, "invalid_query", "owing needs worker money access")
		}
		cond += " AND coalesce(b.balance,0) <> 0"
	}
	return m.page(c, personSpec, personSel, personFrom, cond, m.personPost(c), args...)
}

func (m *Module) getPerson(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchPerson(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createPerson(c fiber.Ctx) error {
	var in personIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkPerson(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "people", in.ID, v)
		if err != nil {
			return nil, err
		}
		return m.fetchPerson(c, tx, id)
	})
}

func (m *Module) updatePerson(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in personIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkPerson(c, &in, false)
	if err != nil {
		return err
	}
	if _, ok := v["wage_rate"]; ok && !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot change wages")
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "people", id)
		if err != nil {
			return nil, err
		}
		if err := scoped404(c, tx, "people", id); err != nil {
			return nil, err
		}
		if err := updateRow(c, tx, "people", id, in.Version, cur, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchPerson(c, q, id) }); err != nil {
			return nil, err
		}
		return m.fetchPerson(c, tx, id)
	}))
}

// deletePerson: a worker with money history is kept (set active=false instead).
func (m *Module) deletePerson(c fiber.Ctx) error {
	return m.softDelete(c, "people", func(tx pgx.Tx, id uuid.UUID) error {
		if err := scoped404(c, tx, "people", id); err != nil {
			return err
		}
		if used, err := exists(c, tx, `SELECT 1 FROM worker_ledger WHERE person_id=$1`, id); err != nil {
			return err
		} else if used {
			return httpx.Err(409, "in_use", "This worker has money entries; mark them inactive instead")
		}
		return nil
	})
}

// computeWages posts one wage_earned entry for a date range from attendance (daily wage:
// present = 1 day, half = ½ day, overtime at the hourly rate of an 8-hour day). Ranges may
// not overlap an earlier wage entry of the same person. Monthly and piece workers are
// entered by hand (kind wage_earned) for now.
func (m *Module) computeWages(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		ID   opt[uuid.UUID] `json:"id"`
		From string         `json:"from"`
		To   string         `json:"to"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if !validDate(in.From) || !validDate(in.To) || in.From > in.To {
		return validation(map[string]string{"from": "invalid", "to": "invalid"})
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot see wages")
	}
	org := httpx.OrgID(c)
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		if err := scoped404(c, tx, "people", id); err != nil {
			return nil, err
		}
		var wageType *string
		var rate *float64
		err := tx.QueryRow(c, `SELECT wage_type, wage_rate FROM people WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, org).Scan(&wageType, &rate)
		if err == pgx.ErrNoRows {
			return nil, httpx.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if wageType == nil || *wageType != "daily" || rate == nil {
			return nil, httpx.Err(422, "no_daily_wage", "Set a daily wage for this worker first")
		}
		if clash, err := exists(c, tx, `SELECT 1 FROM worker_ledger WHERE person_id=$1 AND kind='wage_earned' AND status='posted'
			AND reversed_by IS NULL AND period_from <= $3::date AND period_to >= $2::date`, id, in.From, in.To); err != nil {
			return nil, err
		} else if clash {
			return nil, httpx.Err(409, "wages_overlap", "Wages for part of these days are already recorded")
		}
		var days, ot float64
		if err := tx.QueryRow(c, `SELECT coalesce(sum(CASE status WHEN 'present' THEN 1 WHEN 'half' THEN 0.5 ELSE 0 END),0),
			coalesce(sum(overtime_h) FILTER (WHERE status IN ('present','half')),0)
			FROM attendance WHERE person_id=$1 AND org_id=$2 AND deleted_at IS NULL AND date BETWEEN $3 AND $4`, id, org, in.From, in.To).Scan(&days, &ot); err != nil {
			return nil, err
		}
		amount := math.Round((days**rate+ot**rate/8)*100) / 100
		if amount <= 0 {
			return nil, httpx.Err(422, "no_attendance", "No days worked in this range")
		}
		eid, err := insertRow(c, tx, "worker_ledger", in.ID, map[string]any{"person_id": id, "date": in.To, "kind": "wage_earned",
			"amount": amount, "effect": -amount, "period_from": in.From, "period_to": in.To, "source": "calculated",
			"ref": "attendance " + in.From + ".." + in.To})
		if err != nil {
			return nil, err
		}
		return m.fetchEntry(c, tx, eid)
	})
}
