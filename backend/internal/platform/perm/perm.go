package perm

import (
	"errors"
	"strconv"
	"strings"
	"sync"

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
)

// Scope limits a member to some farms/blocks/fields. nil Scope = everything.
type Scope struct {
	Farms  []uuid.UUID `json:"farms,omitempty"`
	Blocks []uuid.UUID `json:"blocks,omitempty"`
	Fields []uuid.UUID `json:"fields,omitempty"`
}

// Access is the caller's effective rights inside their org, loaded once per request.
type Access struct {
	UserID     uuid.UUID
	OrgID      uuid.UUID
	RoleID     uuid.UUID
	IsOwner    bool
	SeeMoney   bool
	Visibility string // all | assigned
	Scope      *Scope
	perms      map[string]bool
}

// Can reports whether the caller holds code. Owners hold every code.
func (a *Access) Can(code string) bool { return a != nil && (a.IsOwner || a.perms[code]) }

// Codes returns the effective permission codes.
func (a *Access) Codes() []string {
	if a.IsOwner {
		return All()
	}
	out := make([]string, 0, len(a.perms))
	for _, m := range Registry {
		for _, act := range m.Actions {
			if c := m.Key + "." + act; a.perms[c] {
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
		)
		err := pool.QueryRow(c, `SELECT m.org_id, m.role_id, m.active, m.scope, o.status, u.must_change_password,
				r.is_owner, r.permissions, r.see_money, r.visibility, r.version
			FROM users u
			JOIN memberships m ON m.user_id = u.id AND m.deleted_at IS NULL
			JOIN orgs o ON o.id = m.org_id AND o.deleted_at IS NULL
			JOIN roles r ON r.id = m.role_id
			WHERE u.id = $1 AND u.status = 'active'`, a.UserID).
			Scan(&a.OrgID, &a.RoleID, &active, &a.Scope, &orgStatus, &mustChange,
				&a.IsOwner, &codes, &a.SeeMoney, &a.Visibility, &version)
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
		a.perms = permSet(a.RoleID, version, codes)
		c.Locals(ctxKey{}, a)
		httpx.SetOrgID(c, a.OrgID)
		return c.Next()
	}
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
