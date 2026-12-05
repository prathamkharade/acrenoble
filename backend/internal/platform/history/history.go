// Package history appends to record_history: who changed which record, when,
// from which source, and what changed. Call it in the same transaction as the write.
package history

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"app/internal/platform/db"
)

type Entry struct {
	OrgID      uuid.UUID // uuid.Nil for platform records
	Entity     string    // table name
	EntityID   uuid.UUID
	Op         string // create | update | delete | restore | merge
	Diff       map[string]any
	By         uuid.UUID
	Source     string     // default measured
	DeviceTime *time.Time // when the change was made on the device (offline writes)
}

func Record(ctx context.Context, q db.Querier, e Entry) error {
	if e.Source == "" {
		e.Source = "measured"
	}
	if e.Diff == nil {
		e.Diff = map[string]any{}
	}
	diff, err := json.Marshal(e.Diff)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO record_history(org_id, entity, entity_id, op, diff, by_user, source, device_time)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, nullable(e.OrgID), e.Entity, e.EntityID, e.Op, diff, nullable(e.By), e.Source, e.DeviceTime)
	return err
}

func nullable(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}
