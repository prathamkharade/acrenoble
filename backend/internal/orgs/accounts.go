// Package orgs is the tenancy core: platform admins enrol farm businesses
// (/v1/admin/orgs), owners and members with `members.*` / `roles.*` manage
// their people and roles (/v1/org/*). Every org route runs perm.Load, so
// queries filter by httpx.OrgID(c); another org's ids answer 404.
package orgs

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
	"app/internal/platform/secure"
)

var (
	reOrgCode = regexp.MustCompile(`^[a-z][a-z0-9]{2,19}$`)
	reLogin   = regexp.MustCompile(`^[a-z][a-z0-9_]{1,29}$`)

	errUsernameTaken = &httpx.APIError{Status: 409, Code: "username_taken", Message: "This username is already in use",
		Fields: map[string]string{"login": "unique"}}
	errBadLogin = &httpx.APIError{Status: 422, Code: "validation_failed",
		Message: "Username: 2–30 lowercase letters, digits or _, starting with a letter", Fields: map[string]string{"login": "format"}}
)

// Username builds `<orgcode>.<login>`, the only sign-in name a farm member has.
func Username(orgCode, login string) (string, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	if !reLogin.MatchString(login) {
		return "", errBadLogin
	}
	return strings.ToLower(orgCode) + "." + login, nil
}

// tempPassword is shown once to the admin/owner who issues it; the holder must change it at first sign-in.
func tempPassword() string { return secure.RandomToken(9) } // 12 chars, 72 bits

func isFK(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23503"
}

func isCheck(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23514"
}

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// createAccount inserts a farm member's user row with a temporary password.
func createAccount(ctx context.Context, q db.Querier, orgID uuid.UUID, username, name string, confirmedBy uuid.UUID) (uuid.UUID, string, error) {
	pw := tempPassword()
	hash, err := secure.HashPassword(pw)
	if err != nil {
		return uuid.Nil, "", err
	}
	var id uuid.UUID
	err = q.QueryRow(ctx, `INSERT INTO users(username, name, password_hash, org_id, must_change_password, age_confirmed_by)
		VALUES ($1,$2,$3,$4,true,$5) RETURNING id`, username, name, hash, orgID, confirmedBy).Scan(&id)
	if isUnique(err) {
		return uuid.Nil, "", errUsernameTaken
	}
	return id, pw, err
}

// resetPassword issues a new temporary password and signs the account out everywhere.
func resetPassword(ctx context.Context, q db.Querier, uid uuid.UUID) (string, error) {
	pw := tempPassword()
	hash, err := secure.HashPassword(pw)
	if err != nil {
		return "", err
	}
	if _, err := q.Exec(ctx, `UPDATE users SET password_hash=$2, must_change_password=true, failed_logins=0, locked_until=NULL
		WHERE id=$1`, uid, hash); err != nil {
		return "", err
	}
	_, err = q.Exec(ctx, `UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, uid)
	return pw, err
}

// seedRoles creates the role templates for a new org and returns the owner role id.
func seedRoles(ctx context.Context, q db.Querier, orgID, by uuid.UUID) (uuid.UUID, error) {
	var owner uuid.UUID
	for _, t := range perm.Templates() {
		perms := t.Permissions
		if t.IsOwner {
			perms = []string{} // owners hold every code implicitly, including future ones
		}
		var id uuid.UUID
		if err := q.QueryRow(ctx, `INSERT INTO roles(org_id, name, is_owner, permissions, see_money, visibility, created_by, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$7) RETURNING id`, orgID, t.Name, t.IsOwner, perms, t.SeeMoney, t.Visibility, by).Scan(&id); err != nil {
			return uuid.Nil, err
		}
		if t.IsOwner {
			owner = id
		}
		if err := history.Record(ctx, q, history.Entry{OrgID: orgID, Entity: "roles", EntityID: id, Op: "create", By: by,
			Diff: map[string]any{"name": t.Name, "template": true}}); err != nil {
			return uuid.Nil, err
		}
	}
	return owner, nil
}
