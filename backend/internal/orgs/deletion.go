package orgs

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/audit"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/perm"
)

// Org deletion (app stores: an owner deletes the whole account). The owner types the farm code; after
// ACCOUNT_DELETION_GRACE (30 days) PurgeDue erases everything. Until then the farm works as before (export it
// with /v1/export) and the owner can cancel.

var errNotOwner = httpx.Err(403, "owner_only", "Only an owner can delete the farm")

func (m *orgModule) requestDeletion(c fiber.Ctx) error {
	a := perm.FromCtx(c)
	if a == nil || !a.IsOwner {
		return errNotOwner
	}
	var in struct {
		Confirm string `json:"confirm" validate:"required,max=40"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	org := httpx.OrgID(c)
	var code string
	var demo bool
	if err := m.d.DB.QueryRow(c, `SELECT code, is_demo FROM orgs WHERE id=$1`, org).Scan(&code, &demo); err != nil {
		return err
	}
	if demo {
		return httpx.Err(403, "demo_account", "The demo farm is rebuilt every night and cannot be deleted")
	}
	if !strings.EqualFold(strings.TrimSpace(in.Confirm), code) {
		return &httpx.APIError{Status: 422, Code: "confirm_mismatch", Message: "Type the farm code to confirm",
			Fields: map[string]string{"confirm": "mismatch"}}
	}
	var at time.Time
	if err := m.d.DB.QueryRow(c, `UPDATE orgs SET deletion_requested_at=coalesce(deletion_requested_at, now()), version=version+1
		WHERE id=$1 RETURNING deletion_requested_at`, org).Scan(&at); err != nil {
		return err
	}
	audit.Log(c, m.d.DB, m.d.Log, httpx.UserID(c), audit.OrgDeletionRequested, m.d.IPHash(c), map[string]any{"org_id": org})
	return c.Status(202).JSON(fiber.Map{"status": "scheduled", "purge_at": at.Add(m.d.Cfg.DeletionGrace)})
}

func (m *orgModule) cancelDeletion(c fiber.Ctx) error {
	a := perm.FromCtx(c)
	if a == nil || !a.IsOwner {
		return errNotOwner
	}
	if _, err := m.d.DB.Exec(c, `UPDATE orgs SET deletion_requested_at=NULL, version=version+1
		WHERE id=$1 AND deletion_requested_at IS NOT NULL`, httpx.OrgID(c)); err != nil {
		return err
	}
	audit.Log(c, m.d.DB, m.d.Log, httpx.UserID(c), audit.OrgDeletionCancelled, m.d.IPHash(c), map[string]any{"org_id": httpx.OrgID(c)})
	return c.SendStatus(204)
}

// PurgeDue erases orgs whose deletion was asked more than the grace period ago (hourly job).
func PurgeDue(d *kit.Deps) func(context.Context) error {
	return func(ctx context.Context) error {
		rows, err := d.DB.Query(ctx, `SELECT id FROM orgs WHERE deletion_requested_at < $1 AND NOT is_demo`,
			time.Now().Add(-d.Cfg.DeletionGrace))
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			keys, err := Purge(ctx, d.DB, id)
			if err != nil {
				return err
			}
			if d.Store != nil && len(keys) > 0 {
				if err := d.Store.Delete(ctx, keys...); err != nil {
					d.Log.Error("org purge: media objects not deleted", "err", err)
				}
			}
			audit.Log(ctx, d.DB, d.Log, uuid.Nil, audit.OrgPurged, nil, map[string]any{"org_id": id})
		}
		return nil
	}
}
