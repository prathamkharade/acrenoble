package perm

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"app/internal/platform/httpx"
)

var (
	ErrNoOrg          = httpx.Err(403, "no_org", "This account does not belong to a farm")
	ErrPasswordChange = httpx.Err(403, "password_change_required", "Please set a new password first")
	ErrSuspended      = httpx.Err(403, "org_suspended", "This farm account is suspended. Contact support.")
	ErrInactive       = httpx.Err(403, "membership_inactive", "Your access to this farm has been turned off")
	ErrDenied         = httpx.Err(403, "permission_denied", "Your role does not allow this")
	ErrPlanExpired    = httpx.Err(402, "plan_expired", "Your plan has expired. You can still view and export your data. Contact us to renew.")
)

// PlanGrace: after plan_expires_at the org keeps full use this long (with a banner), then becomes read-only.
const PlanGrace = 14 * 24 * time.Hour

// PlanState is "ok", "grace" (expired, still writable) or "expired" (read-only).
func PlanState(expires *time.Time, now time.Time) string {
	switch {
	case expires == nil || now.Before(*expires):
		return "ok"
	case now.Before(expires.Add(PlanGrace)):
		return "grace"
	default:
		return "expired"
	}
}

// writeAllowedWhenExpired: an expired org may still read and export (GET). Account deletion and consents live
// under /v1/me, outside the org routes, so they keep working.
func writeAllowedWhenExpired(c fiber.Ctx) bool {
	switch c.Method() {
	case fiber.MethodGet, fiber.MethodHead, fiber.MethodOptions:
		return true
	}
	return c.Path() == "/v1/org/deletion" // an expired farm can still be deleted (or the request cancelled)
}

// Scope limits a member to some farms/blocks/fields. nil Scope = everything.
type Scope struct {
	Farms  []uuid.UUID `json:"farms,omitempty"`
	Blocks []uuid.UUID `json:"blocks,omitempty"`
	Fields []uuid.UUID `json:"fields,omitempty"`
}

// Access is the caller's effective rights inside their org, loaded once per request.
type Access struct {
	UserID        uuid.UUID
	OrgID         uuid.UUID
	RoleID        uuid.UUID
	IsOwner       bool
	SeeMoney      bool
	Visibility    string // all | assigned
	Scope         *Scope
	PlanState     string // ok | grace | expired
	PlanExpiresAt *time.Time
	perms         map[string]bool
	off           map[string]bool // optional modules this org has not switched on
}

// Can reports whether the caller holds code. Owners hold every code.
// Codes of an optional module the org switched off are held by nobody.
func (a *Access) Can(code string) bool {
	if a == nil {
		return false
	}
	if len(a.off) > 0 {
		if mod, _, ok := strings.Cut(code, "."); ok && a.off[mod] {
			return false
		}
	}
	return a.IsOwner || a.perms[code]
}

// ModuleOn reports whether an optional module is switched on for the org (always true for other modules).
func (a *Access) ModuleOn(key string) bool { return a != nil && !a.off[key] }

// OffModules lists the optional modules the org has switched off.
func (a *Access) OffModules() []string {
	out := []string{}
	for _, k := range Optional {
		if a.off[k] {
			out = append(out, k)
		}
	}
	return out
}

// Codes returns the effective permission codes.
func (a *Access) Codes() []string {
	out := make([]string, 0, len(a.perms))
	for _, m := range Registry {
		for _, act := range m.Actions {
			if c := m.Key + "." + act; a.Can(c) {
				out = append(out, c)
			}
		}
	}
	return out
}

type ctxKey struct{}

// FromCtx returns the Access stored by Load (nil outside org routes).
func FromCtx(c fiber.Ctx) *Access { a, _ := c.Locals(ctxKey{}).(*Access); return a }

// cached permission sets per (role_id, version): roles change rarely, requests are many.
type cached struct {
	version int
	set     map[string]bool
}

var roleCache sync.Map // uuid.UUID → cached

func permSet(roleID uuid.UUID, version int, codes []string) map[string]bool {
	if v, ok := roleCache.Load(roleID); ok && v.(cached).version == version {
		return v.(cached).set
	}
	set := make(map[string]bool, len(codes))
	for _, c := range codes {
		set[c] = true
	}
	roleCache.Store(roleID, cached{version, set})
	return set
}

// Load must be chained after httpx.Auth on every org route. It resolves the
// caller's membership and role, blocks accounts that must change their
// password, and sets httpx.OrgID.
func Load(pool *pgxpool.Pool) fiber.Handler {
	return func(c fiber.Ctx) error {
		a := &Access{UserID: httpx.UserID(c)}
		var (
			mustChange bool
			active     bool
			orgStatus  string
			codes      []string
			version    int
			modulesOn  []string
		)
		err := pool.QueryRow(c, `SELECT m.org_id, m.role_id, m.active, m.scope, o.status, u.must_change_password,
				r.is_owner, r.permissions, r.see_money, r.visibility, r.version, o.plan_expires_at, o.modules_on
			FROM users u
			JOIN memberships m ON m.user_id = u.id AND m.deleted_at IS NULL
			JOIN orgs o ON o.id = m.org_id AND o.deleted_at IS NULL
			JOIN roles r ON r.id = m.role_id
			WHERE u.id = $1 AND u.status = 'active'`, a.UserID).
			Scan(&a.OrgID, &a.RoleID, &active, &a.Scope, &orgStatus, &mustChange,
				&a.IsOwner, &codes, &a.SeeMoney, &a.Visibility, &version, &a.PlanExpiresAt, &modulesOn)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoOrg
		}
		if err != nil {
			return err
		}
		switch {
		case mustChange:
			return ErrPasswordChange
		case orgStatus != "active":
			return ErrSuspended
		case !active:
			return ErrInactive
		}
		a.PlanState = PlanState(a.PlanExpiresAt, time.Now())
		if a.PlanState == "expired" && !writeAllowedWhenExpired(c) {
			return ErrPlanExpired
		}
		a.perms = permSet(a.RoleID, version, codes)
		a.off = offModules(modulesOn)
		c.Locals(ctxKey{}, a)
		httpx.SetOrgID(c, a.OrgID)
		return c.Next()
	}
}

func offModules(on []string) map[string]bool {
	var off map[string]bool
	for _, k := range Optional {
		if !slices.Contains(on, k) {
			if off == nil {
				off = map[string]bool{}
			}
			off[k] = true
		}
	}
	return off
}

// Require gates a route on one permission code. A missing ".view" answers 404
// (the module does not exist for this member); other actions answer 403.
func Require(code string) fiber.Handler {
	if !Known(code) {
		panic("perm.Require: unknown permission " + code) // caught at startup, not at request time
	}
	return func(c fiber.Ctx) error {
		if FromCtx(c).Can(code) {
			return c.Next()
		}
		if strings.HasSuffix(code, "."+View) {
			return httpx.ErrNotFound
		}
		return ErrDenied
	}
}

// ScopeCols names the columns a table uses for each scope level ("" = table has no such column).
type ScopeCols struct{ Farm, Block, Field string }

// ScopeSQL returns a WHERE fragment restricting rows to the member's scope, with
// placeholders numbered from next. Empty string = no restriction.
func ScopeSQL(a *Access, cols ScopeCols, next int) (string, []any) {
	if a == nil || a.IsOwner || a.Scope == nil {
		return "", nil
	}
	var parts []string
	var args []any
	add := func(col string, ids []uuid.UUID) {
		if col == "" || len(ids) == 0 {
			return
		}
		args = append(args, ids)
		parts = append(parts, col+" = ANY($"+strconv.Itoa(next+len(args)-1)+")")
	}
	add(cols.Farm, a.Scope.Farms)
	add(cols.Block, a.Scope.Blocks)
	add(cols.Field, a.Scope.Fields)
	if len(parts) == 0 {
		return "FALSE", nil // scoped member, but nothing in scope applies to this table
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

// NewAccess builds a member's Access from codes (tests and background jobs).
func NewAccess(user, role uuid.UUID, codes []string) *Access {
	p := map[string]bool{}
	for _, c := range codes {
		p[c] = true
	}
	return &Access{UserID: user, RoleID: role, Visibility: "all", perms: p}
}
