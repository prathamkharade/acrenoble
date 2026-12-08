package insights

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Feed metrics of an animal group (M12-B4, RULES §16): feed cost = inputs of done activities on the group (FIFO cost
// at issue, home-grown fodder at the item's price), divided by the milk (litres) and eggs (dozens) the group produced
// in the same period. Every ratio carries its missing-data reasons.

// milkKgPerL converts milk recorded in kg to litres.
const milkKgPerL = 1.03

// GroupFeedMetrics: feed_cost, milk_l, eggs, feed_cost_per_litre, feed_cost_per_dozen for [from, to].
func GroupFeedMetrics(ctx context.Context, q db.Querier, org, group uuid.UUID, from, to string) ([]Metric, error) {
	fix := "/livestock/group/" + group.String()
	var cost float64
	var lines, unpriced int
	var unpricedName *string
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(ai.cost),0), count(*), count(*) FILTER (WHERE ai.cost IS NULL),
			min(i.name) FILTER (WHERE ai.cost IS NULL)
		FROM activities a JOIN orgs o ON o.id=a.org_id JOIN countries co ON co.code=o.country_code
		JOIN activity_inputs ai ON ai.activity_id=a.id AND ai.deleted_at IS NULL JOIN items i ON i.id=ai.item_id
		WHERE a.org_id=$1 AND a.animal_group_id=$2 AND a.deleted_at IS NULL AND a.status='done'
		  AND (a.done_at AT TIME ZONE co.timezone)::date BETWEEN $3::date AND $4::date`, org, group, from, to).
		Scan(&cost, &lines, &unpriced, &unpricedName); err != nil {
		return nil, err
	}
	feed := Metric{Key: "feed_cost", Unit: "money", Money: true, Completeness: 1, Missing: []Missing{}}
	if lines == 0 {
		feed.Completeness = 0
		feed.Missing = append(feed.Missing, Missing{Code: "no_feed", Entity: "animal_group", ID: group.String(),
			Label: "No feeding recorded for this group in this period", FixPath: fix})
	} else {
		feed.Value = val(round(cost))
		if unpriced > 0 {
			feed.Completeness = float64(lines-unpriced) / float64(lines)
			name := ""
			if unpricedName != nil {
				name = *unpricedName
			}
			feed.Missing = append(feed.Missing, Missing{Code: "feed_cost_missing", Entity: "item",
				Label:   fmt.Sprintf("%d of %d feed lines have no cost (not done yet, or no price for %s: set the item's price)", unpriced, lines, name),
				FixPath: "/stock"})
		}
	}

	var milkL, eggs float64
	var milkRows, eggRows int
	if err := q.QueryRow(ctx, `SELECT
			coalesce(sum(CASE WHEN unit='kg' THEN qty / $5 ELSE qty END) FILTER (WHERE product='milk'), 0),
			count(*) FILTER (WHERE product='milk'),
			coalesce(sum(qty) FILTER (WHERE product='eggs'), 0), count(*) FILTER (WHERE product='eggs')
		FROM production_records WHERE org_id=$1 AND group_id=$2 AND deleted_at IS NULL AND date BETWEEN $3::date AND $4::date`,
		org, group, from, to, milkKgPerL).Scan(&milkL, &milkRows, &eggs, &eggRows); err != nil {
		return nil, err
	}
	milk := Metric{Key: "milk_l", Unit: "l", Value: val(round(milkL)), Completeness: 1, Missing: []Missing{}}
	egg := Metric{Key: "eggs", Unit: "pcs", Value: val(round(eggs)), Completeness: 1, Missing: []Missing{}}
	noMilk := Missing{Code: "no_milk", Entity: "animal_group", ID: group.String(), Label: "No milk recorded for this group in this period", FixPath: fix}
	noEggs := Missing{Code: "no_eggs", Entity: "animal_group", ID: group.String(), Label: "No eggs recorded for this group in this period", FixPath: fix}
	if milkRows == 0 {
		milk.Value, milk.Completeness, milk.Missing = nil, 0, []Missing{noMilk}
	}
	if eggRows == 0 {
		egg.Value, egg.Completeness, egg.Missing = nil, 0, []Missing{noEggs}
	}
	dozens := egg
	dozens.Key, dozens.Unit = "egg_dozens", "dozen"
	if egg.Value != nil {
		dozens.Value = val(round(*egg.Value / 12))
	}
	return []Metric{feed, milk, egg,
		Ratio("feed_cost_per_litre", "money/l", feed, milk, 1, noMilk),
		Ratio("feed_cost_per_dozen", "money/dozen", feed, dozens, 1, noEggs),
	}, nil
}

// groupFeed: GET /v1/insights/animal-groups/:id?from=&to= (default: the last 30 days up to today).
func (m *Module) groupFeed(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	cond, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "farm_id"}, 3)
	sql := `SELECT org_today($2)::text FROM animal_groups WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	var today string
	if err := m.d.DB.QueryRow(c, sql, append([]any{id, org}, args...)...).Scan(&today); errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	to, from := c.Query("to", today), c.Query("from")
	tt, err1 := time.Parse("2006-01-02", to)
	if from == "" {
		from = tt.AddDate(0, 0, -29).Format("2006-01-02")
	}
	ft, err2 := time.Parse("2006-01-02", from)
	if err1 != nil || err2 != nil || ft.After(tt) || tt.Sub(ft) > 3660*24*time.Hour {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Choose a valid period", Fields: map[string]string{"from": "invalid"}}
	}
	ms, err := GroupFeedMetrics(c, m.d.DB, org, id, from, to)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"level": "animal_group", "id": id, "from": from, "to": to, "metrics": visible(c, ms)})
}
