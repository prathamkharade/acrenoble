package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/jobs"
)

// JobSend is the worker job that sends one message to some members' devices.
const JobSend = "push.send"

// Kinds, each switchable per person in users.notify_prefs (absent = on).
const (
	KindAlerts = "alerts" // a medium/high alert opened (sensor, stock, money, interlock stop…)
	KindDigest = "digest" // the morning summary
	KindTasks  = "tasks"  // tasks moved to you (cover for an absent teammate)
)

// Kinds lists the preference keys the app may set.
var Kinds = []string{KindAlerts, KindDigest, KindTasks}

// SendJob is the job payload. Devices, when set, limits a retry to the devices that failed.
type SendJob struct {
	Org     uuid.UUID   `json:"org"`
	Users   []uuid.UUID `json:"users"`
	Kind    string      `json:"kind"`
	Msg     Message     `json:"msg"`
	Devices []uuid.UUID `json:"devices,omitempty"`
	Try     int         `json:"try,omitempty"`
}

// EventRules are alerts opened by an event, not by a rule's condition: the rules run never resolves them (people do).
var EventRules = []string{"interlock_stop", "cold_excursion"}

// Notify enqueues a message for users who have a device (call it inside the writer's transaction).
func Notify(ctx context.Context, q db.Querier, j SendJob) error {
	if len(j.Users) == 0 {
		return nil
	}
	var has bool
	if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM push_devices WHERE user_id = ANY($1))`, j.Users).Scan(&has); err != nil || !has {
		return err
	}
	return jobs.Enqueue(ctx, q, JobSend, j, jobs.MaxAttempts(1))
}

// Recipients: active members of org whose role may see the alerts inbox and module (owners always), with a device.
func Recipients(ctx context.Context, q db.Querier, org uuid.UUID, module string) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, `SELECT m.user_id FROM memberships m JOIN roles r ON r.id=m.role_id JOIN users u ON u.id=m.user_id
		WHERE m.org_id=$1 AND m.active AND m.deleted_at IS NULL AND u.status='active'
		  AND (r.is_owner OR (($2 || '.view') = ANY(r.permissions) AND 'alerts.view' = ANY(r.permissions)))
		  AND EXISTS (SELECT 1 FROM push_devices pd WHERE pd.user_id=m.user_id)`, org, module)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// Alert pushes a just-opened alert once (medium/high only; low ones wait for the digest) to everyone who sees
// its module in the alerts inbox.
func Alert(ctx context.Context, q db.Querier, org, id uuid.UUID) error {
	var module, title, severity, rule string
	var entity *string
	var entityID *uuid.UUID
	err := q.QueryRow(ctx, `UPDATE alerts SET pushed_at=now() WHERE id=$1 AND org_id=$2 AND pushed_at IS NULL AND status='open'
		AND severity IN ('medium','high') RETURNING module, title, severity, rule, entity, entity_id`, id, org).
		Scan(&module, &title, &severity, &rule, &entity, &entityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	users, err := Recipients(ctx, q, org, module)
	if err != nil {
		return err
	}
	data := map[string]string{"type": "alert", "alert_id": id.String(), "rule": rule, "severity": severity}
	if entity != nil && entityID != nil {
		data["entity"], data["entity_id"] = *entity, entityID.String()
	}
	head := "Alert"
	if severity == "high" {
		head = "Urgent alert"
	}
	return Notify(ctx, q, SendJob{Org: org, Users: users, Kind: KindAlerts, Msg: Message{Title: head, Body: title, Data: data}})
}

// Event is an alert opened by something that happened (not by a rule's condition).
type Event struct {
	Rule, Key, Severity, Entity, Title, Module string
	EntityID                                   *uuid.UUID
	Params                                     map[string]any
}

// EventAlert opens the alert (once per Rule+Key while live) and pushes it.
func EventAlert(ctx context.Context, q db.Querier, org uuid.UUID, e Event) error {
	p, err := json.Marshal(e.Params)
	if err != nil {
		return err
	}
	if r := []rune(e.Title); len(r) > 200 {
		e.Title = string(r[:200])
	}
	var id uuid.UUID
	err = q.QueryRow(ctx, `INSERT INTO alerts(org_id, rule, dedupe_key, severity, entity, entity_id, title, params, module)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (org_id, rule, dedupe_key) WHERE status <> 'resolved' DO NOTHING RETURNING id`,
		org, e.Rule, e.Key, e.Severity, e.Entity, e.EntityID, e.Title, p, e.Module).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return Alert(ctx, q, org, id)
}

// Job sends a SendJob. With no sender (FCM off) it does nothing. Dead tokens are deleted; devices that failed
// for another reason get one retry job per minute, three tries in all.
func Job(pool db.Querier, s Sender, log *slog.Logger) jobs.Handler {
	return func(ctx context.Context, raw json.RawMessage) error {
		if s == nil {
			return nil
		}
		var j SendJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return jobs.Permanent{Err: err}
		}
		rows, err := pool.Query(ctx, `SELECT pd.id, pd.token FROM push_devices pd JOIN users u ON u.id=pd.user_id
			JOIN memberships m ON m.user_id=u.id AND m.org_id=$1 AND m.active AND m.deleted_at IS NULL
			WHERE pd.user_id = ANY($2) AND u.status='active' AND coalesce((u.notify_prefs->>$3)::boolean, true)
			  AND ($4::uuid[] IS NULL OR pd.id = ANY($4))`, j.Org, j.Users, j.Kind, j.Devices)
		if err != nil {
			return err
		}
		type dev struct {
			ID    uuid.UUID
			Token string
		}
		devs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[dev])
		if err != nil {
			return err
		}
		var failed []uuid.UUID
		for _, d := range devs {
			switch err := s.Send(ctx, d.Token, j.Msg); {
			case err == nil:
			case errors.Is(err, ErrUnregistered):
				if _, err := pool.Exec(ctx, `DELETE FROM push_devices WHERE id=$1`, d.ID); err != nil {
					return err
				}
			default:
				log.Warn("push send failed", "device", d.ID, "err", err)
				failed = append(failed, d.ID)
			}
		}
		if len(failed) > 0 && j.Try < 2 {
			j.Devices, j.Try = failed, j.Try+1
			return jobs.Enqueue(ctx, pool, JobSend, j, jobs.At(time.Now().Add(time.Minute)), jobs.MaxAttempts(1))
		}
		return nil
	}
}

// DigestHour is the org-local hour from which the morning digest goes out.
const DigestHour = 7

// Digest (periodic) sends each member with a device one morning summary per org-local day: their open tasks due
// today and overdue, and the live alerts they can see. Nothing to say = nothing sent. It also forgets devices
// unused for 270 days. With FCM off it does nothing.
func Digest(pool db.Querier, on bool) func(context.Context) error {
	return func(ctx context.Context) error {
		if !on {
			return nil
		}
		if _, err := pool.Exec(ctx, `DELETE FROM push_devices WHERE last_seen_at < now() - interval '270 days'`); err != nil {
			return err
		}
		rows, err := pool.Query(ctx, `SELECT m.id, m.org_id, m.user_id, org_today(m.org_id),
			  (SELECT count(*) FROM activities t WHERE t.org_id=m.org_id AND t.assignee_id=m.user_id AND t.deleted_at IS NULL
			     AND t.status IN ('todo','in_progress','blocked') AND (t.due_at AT TIME ZONE org_tz(m.org_id))::date = org_today(m.org_id)),
			  (SELECT count(*) FROM activities t WHERE t.org_id=m.org_id AND t.assignee_id=m.user_id AND t.deleted_at IS NULL
			     AND t.status IN ('todo','in_progress','blocked') AND (t.due_at AT TIME ZONE org_tz(m.org_id))::date < org_today(m.org_id)),
			  (SELECT count(*) FROM alerts a WHERE a.org_id=m.org_id AND a.status IN ('open','ack')
			     AND (r.is_owner OR ((a.module || '.view') = ANY(r.permissions) AND 'alerts.view' = ANY(r.permissions)))
			     AND (r.is_owner OR r.visibility <> 'assigned' OR a.assignee_id IS NULL OR a.assignee_id=m.user_id)),
			  r.is_owner OR 'activities.view' = ANY(r.permissions)
			FROM memberships m JOIN roles r ON r.id=m.role_id JOIN users u ON u.id=m.user_id
			JOIN orgs o ON o.id=m.org_id AND o.status='active' AND o.deleted_at IS NULL
			WHERE m.active AND m.deleted_at IS NULL AND u.status='active' AND coalesce((u.notify_prefs->>'digest')::boolean, true)
			  AND EXISTS (SELECT 1 FROM push_devices pd WHERE pd.user_id=m.user_id)
			  AND extract(hour FROM now() AT TIME ZONE org_tz(m.org_id)) >= $1
			  AND (m.digest_sent_on IS NULL OR m.digest_sent_on < org_today(m.org_id))
			LIMIT 1000`, DigestHour)
		if err != nil {
			return err
		}
		type row struct {
			mid, org, user       uuid.UUID
			today                time.Time
			due, overdue, alerts int
			seesTasks            bool
		}
		var list []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.mid, &r.org, &r.user, &r.today, &r.due, &r.overdue, &r.alerts, &r.seesTasks); err != nil {
				rows.Close()
				return err
			}
			list = append(list, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range list {
			if !r.seesTasks {
				r.due, r.overdue = 0, 0
			}
			if body := DigestText(r.due, r.overdue, r.alerts); body != "" {
				if err := Notify(ctx, pool, SendJob{Org: r.org, Users: []uuid.UUID{r.user}, Kind: KindDigest,
					Msg: Message{Title: "Today on the farm", Body: body, Data: map[string]string{"type": "digest"}}}); err != nil {
					return err
				}
			}
			if _, err := pool.Exec(ctx, `UPDATE memberships SET digest_sent_on=$2 WHERE id=$1`, r.mid, r.today); err != nil {
				return err
			}
		}
		return nil
	}
}

// DigestText is the digest body ("" = nothing to say).
func DigestText(due, overdue, alerts int) string {
	var parts []string
	if due > 0 {
		parts = append(parts, plural(due, "task", "tasks")+" due today")
	}
	if overdue > 0 {
		parts = append(parts, plural(overdue, "task", "tasks")+" overdue")
	}
	if alerts > 0 {
		parts = append(parts, plural(alerts, "open alert", "open alerts"))
	}
	return strings.Join(parts, " · ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
