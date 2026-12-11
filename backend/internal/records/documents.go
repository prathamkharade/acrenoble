package records

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/media"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Documents vault: the file is a kit media upload made by the member who files the document (POST /v1/media/uploads
// → PUT → complete), then POST /v1/documents {media_id,...}. Anyone with documents.view gets a short-lived
// download URL from GET /v1/documents/:id/file. Attachments link a media upload or a vault document to any record
// the caller can see. A media upload still linked from a live document or attachment cannot be deleted (409).

var documentAfter = datesAfter("documents", "issued_on", "expires_on")

func (m *Module) documentFile(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var mid *uuid.UUID
	err = m.d.DB.QueryRow(c, `SELECT media_id FROM documents WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&mid)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	if mid == nil {
		return httpx.Err(410, "file_removed", "The file was removed with its uploader's account")
	}
	x, err := media.ByID(c, m.d, *mid)
	if err != nil {
		return err
	}
	return c.JSON(x)
}

// attachable: entity name → table and the module whose view permission the caller needs.
var attachable = map[string][2]string{
	"activities": {"activities", "activities"}, "observations": {"observations", "observations"}, "lots": {"lots", "harvest"},
	"assets": {"assets", "assets"}, "breakdowns": {"breakdowns", "assets"}, "incidents": {"incidents", "risks"},
	"risks": {"risks", "risks"}, "inspections": {"inspections", "compliance"}, "certifications": {"certifications", "compliance"},
	"expenses": {"expenses", "expenses"}, "purchases": {"purchases", "purchases"}, "sales": {"sales", "sales"},
	"lab_tests": {"lab_tests", "tests"}, "waste_records": {"waste_records", "waste"}, "ecology_records": {"ecology_records", "ecology"},
	"knowledge": {"knowledge", "knowledge"}, "farms": {"farms", "structure"}, "fields": {"fields", "structure"},
	"plots": {"plots", "structure"}, "parties": {"parties", "parties"}, "people": {"people", "people"},
	"trips": {"trips", "trips"}, // M13-B4: delivery proof photos (photo of the goods)
}

// fieldPhotos: records a field worker photographs. Their attachments need the record's module permission
// (view / create / edit for delete) instead of documents.* (M10c-B6 observation photos; M13-B4 trip delivery photos).
var fieldPhotos = map[string]bool{"observations": true, "activities": true, "trips": true}

var photoAction = map[string]string{"view": "view", "create": "create", "delete": "edit"}

// attachGate is the route gate: documents.<action>, or the action on one of the field-record modules.
// The handler then checks the exact entity with canAttach.
func attachGate(action string) fiber.Handler {
	return func(c fiber.Ctx) error {
		a := perm.FromCtx(c)
		if a.Can("documents." + action) {
			return c.Next()
		}
		for e := range fieldPhotos {
			if a.Can(attachable[e][1] + "." + photoAction[action]) {
				return c.Next()
			}
		}
		if action == "view" {
			return httpx.ErrNotFound
		}
		return perm.ErrDenied
	}
}

func canAttach(c fiber.Ctx, entity, action string) bool {
	a := perm.FromCtx(c)
	return a.Can("documents."+action) || (fieldPhotos[entity] && a.Can(attachable[entity][1]+"."+photoAction[action]))
}

// attachScope: how a target row is limited for a farm-scoped member (TODO 29). Place tables use their place
// columns; farm-level machines/tests use "the farm contains the member's scope" (like internal/assets).
var attachScope = map[string]perm.ScopeCols{
	"farms": {Farm: "t.id"}, "fields": {Farm: "t.farm_id", Block: "t.block_id", Field: "t.id"},
	"plots": {Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"}, "activities": {Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"},
	"observations":    {Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"},
	"ecology_records": {Farm: "t.farm_id", Field: "t.field_id"}, "waste_records": {Farm: "t.farm_id", Field: "t.field_id"},
	"incidents": {Farm: "t.farm_id", Field: "t.field_id"}, "expenses": {Farm: "t.farm_id"}, "lots": {Farm: "t.farm_id"}, "trips": {Farm: "t.farm_id"},
}

var attachFarmOf = map[string]string{"assets": "t.farm_id", "lab_tests": "t.farm_id",
	"breakdowns": "(SELECT a.farm_id FROM assets a WHERE a.id=t.asset_id)"}

// attachAssigned: rows a visibility=assigned role sees (own rows; tasks also when assigned to them).
var attachAssigned = map[string]string{"activities": "(t.assignee_id = $U OR t.created_by = $U)", "observations": "t.created_by = $U"}

// target checks the entity is attachable and the row is in the org and visible to the caller: module view,
// farm scope and assigned-only visibility, like the entity's own endpoints.
func (m *Module) target(c fiber.Ctx, entity string, id uuid.UUID) (string, error) {
	t, ok := attachable[entity]
	a := perm.FromCtx(c)
	if !ok || !a.Can(t[1]+".view") {
		return "", validation(map[string]string{"entity": "invalid"})
	}
	cond, args := `t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, []any{id, httpx.OrgID(c)}
	if !a.IsOwner && a.Scope != nil {
		if cols, ok := attachScope[t[0]]; ok {
			sc, sargs := perm.ScopeSQL(a, cols, len(args)+1)
			cond += " AND " + sc
			args = append(args, sargs...)
		} else if expr, ok := attachFarmOf[t[0]]; ok {
			n := len(args)
			cond += " AND " + expr + " IN (SELECT unnest($" + itoa(n+1) + "::uuid[]) UNION SELECT farm_id FROM blocks WHERE id = ANY($" + itoa(n+2) +
				") UNION SELECT farm_id FROM fields WHERE id = ANY($" + itoa(n+3) + "))"
			args = append(args, nonNil(a.Scope.Farms), nonNil(a.Scope.Blocks), nonNil(a.Scope.Fields))
		}
	}
	if expr, ok := attachAssigned[t[0]]; ok && !a.IsOwner && a.Visibility == "assigned" {
		args = append(args, a.UserID)
		cond += " AND " + strings.ReplaceAll(expr, "$U", "$"+itoa(len(args)))
	}
	ok, err := exists(c, m.d.DB, `SELECT 1 FROM `+t[0]+` t WHERE `+cond, args...)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", httpx.ErrNotFound
	}
	return t[0], nil
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

func (m *Module) listAttachments(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Query("entity_id"))
	if err != nil {
		return validation(map[string]string{"entity_id": "required"})
	}
	if _, err := m.target(c, c.Query("entity"), id); err != nil {
		return err
	}
	if !canAttach(c, c.Query("entity"), "view") {
		return perm.ErrDenied
	}
	rows, err := m.d.DB.Query(c, `SELECT a.id, a.media_id, a.document_id, a.caption, a.created_at::text,
		coalesce(md.original_name, d.title, ''), coalesce(md.content_type, ''), coalesce(md.kind, '')
		FROM attachments a LEFT JOIN media md ON md.id=a.media_id LEFT JOIN documents d ON d.id=a.document_id AND d.deleted_at IS NULL
		WHERE a.org_id=$1 AND a.entity=$2 AND a.entity_id=$3 AND a.deleted_at IS NULL ORDER BY a.created_at DESC LIMIT 100`,
		httpx.OrgID(c), c.Query("entity"), id)
	if err != nil {
		return err
	}
	type item struct {
		ID          uuid.UUID  `json:"id"`
		MediaID     *uuid.UUID `json:"media_id"`
		DocumentID  *uuid.UUID `json:"document_id"`
		Caption     string     `json:"caption"`
		CreatedAt   string     `json:"created_at"`
		Name        string     `json:"name"`
		ContentType string     `json:"content_type"`
		Kind        string     `json:"kind"`
		URL         string     `json:"url,omitempty" db:"-"`
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return err
	}
	for i, x := range items {
		if x.MediaID != nil {
			if f, err := media.ByID(c, m.d, *x.MediaID); err == nil {
				items[i].URL = f.URL
			}
		}
	}
	return c.JSON(fiber.Map{"items": items})
}

func (m *Module) createAttachment(c fiber.Ctx) error {
	var in struct {
		ID         *uuid.UUID `json:"id"`
		Entity     string     `json:"entity"`
		EntityID   uuid.UUID  `json:"entity_id"`
		MediaID    *uuid.UUID `json:"media_id"`
		DocumentID *uuid.UUID `json:"document_id"`
		Caption    string     `json:"caption"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	table, err := m.target(c, in.Entity, in.EntityID)
	if err != nil {
		return err
	}
	if !canAttach(c, in.Entity, "create") {
		return perm.ErrDenied
	}
	f := map[string]string{}
	switch {
	case (in.MediaID == nil) == (in.DocumentID == nil):
		f["media_id"] = "required"
	case in.MediaID != nil:
		var kind string
		err := m.d.DB.QueryRow(c, `SELECT kind FROM media WHERE id=$1 AND owner_id=$2 AND status <> 'failed'`, *in.MediaID, httpx.UserID(c)).Scan(&kind)
		if errors.Is(err, pgx.ErrNoRows) {
			f["media_id"] = "invalid"
		} else if err != nil {
			return err
		} else if kind == "image" && table == "people" {
			f["media_id"] = "no_person_photos" // APP.md: no photos of people
		}
	default:
		ok, err := exists(c, m.d.DB, `SELECT 1 FROM documents WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, *in.DocumentID, httpx.OrgID(c))
		if err != nil {
			return err
		}
		if !ok {
			f["document_id"] = "invalid"
		}
	}
	in.Caption = strings.TrimSpace(in.Caption)
	if len([]rune(in.Caption)) > 200 {
		f["caption"] = "too_long"
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	id := uuid.Must(uuid.NewV7())
	if in.ID != nil {
		id = *in.ID
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := tx.Exec(c, `INSERT INTO attachments(id, org_id, entity, entity_id, media_id, document_id, caption, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)`, id, org, in.Entity, in.EntityID, in.MediaID, in.DocumentID, in.Caption, by); err != nil {
		return dbErr(err)
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "attachments", EntityID: id, Op: "create", By: by,
		Diff: map[string]any{"entity": in.Entity, "entity_id": in.EntityID, "media_id": in.MediaID, "document_id": in.DocumentID}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id, "entity": in.Entity, "entity_id": in.EntityID, "media_id": in.MediaID,
		"document_id": in.DocumentID, "caption": in.Caption})
}

func (m *Module) deleteAttachment(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	var entity string
	var entityID uuid.UUID
	err = tx.QueryRow(c, `SELECT entity, entity_id FROM attachments WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, org).Scan(&entity, &entityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	if !canAttach(c, entity, "delete") {
		return perm.ErrDenied
	}
	if _, err := m.target(c, entity, entityID); err != nil { // the row it hangs on must be visible to the caller
		var ae *httpx.APIError
		if errors.As(err, &ae) {
			return httpx.ErrNotFound
		}
		return err
	}
	tag, err := tx.Exec(c, `UPDATE attachments SET deleted_at=now(), updated_by=$3, version=version+1 WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "attachments", EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}
