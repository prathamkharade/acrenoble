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
}

// target checks the entity is attachable, visible to the caller and in the org.
func (m *Module) target(c fiber.Ctx, entity string, id uuid.UUID) (string, error) {
	t, ok := attachable[entity]
	if !ok || !perm.FromCtx(c).Can(t[1]+".view") {
		return "", validation(map[string]string{"entity": "invalid"})
	}
	ok, err := exists(c, m.d.DB, `SELECT 1 FROM `+t[0]+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, httpx.OrgID(c))
	if err != nil {
		return "", err
	}
	if !ok {
		return "", httpx.ErrNotFound
	}
	return t[0], nil
}

func (m *Module) listAttachments(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Query("entity_id"))
	if err != nil {
		return validation(map[string]string{"entity_id": "required"})
	}
	if _, err := m.target(c, c.Query("entity"), id); err != nil {
		return err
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
