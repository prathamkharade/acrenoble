// Package demo builds the demo org (code "demo"): one farm with three seasons of mango and tomato work,
// stock, people, money and machines, so app-store reviewers and prospects see a working farm. The data
// is deterministic (fixed random seed; dates relative to the day it runs) and fictional: no real people,
// phone numbers or places below district level. It is written through the real API in-process, so every
// validation, history row and stock move is the same as a user's. Reset purges the previous demo org first;
// the worker runs it once a day (RULES: DEMO_ENABLED) and `app demo-reset` runs it by hand.
package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/orgs"
	"app/internal/platform/kit"
	"app/internal/platform/secure"
)

// Code is the reserved org code of the demo org; usernames are demo.reviewer and demo.worker.
const Code = orgs.DemoCode

// Call runs one API request in-process and returns the status and JSON body.
type Call func(ctx context.Context, method, path, bearer string, body any) (int, []byte, error)

// Due reports whether the nightly reset should run now: no demo org yet, or it was built before today
// (India time) and it is past 03:00 there.
func Due(ctx context.Context, d *kit.Deps, now time.Time) (bool, error) {
	ist := now.In(zone())
	var built *time.Time
	err := d.DB.QueryRow(ctx, `SELECT created_at FROM orgs WHERE is_demo`).Scan(&built)
	if err == pgx.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	y1, m1, d1 := built.In(zone()).Date()
	y2, m2, d2 := ist.Date()
	return ist.Hour() >= 3 && (y1 != y2 || m1 != m2 || d1 != d2), nil
}

func zone() *time.Location {
	if z, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return z
	}
	return time.FixedZone("IST", 5*3600+1800)
}

// Reset purges the demo org (only one marked is_demo; a normal org that holds the code stops it) and builds
// it again. password is set on both demo accounts; they never have to change it.
func Reset(ctx context.Context, d *kit.Deps, call Call, password string, now time.Time) error {
	if len(password) < 12 {
		return fmt.Errorf("demo: DEMO_PASSWORD must be at least 12 characters")
	}
	var id uuid.UUID
	var isDemo bool
	err := d.DB.QueryRow(ctx, `SELECT id, is_demo FROM orgs WHERE code=$1`, Code).Scan(&id, &isDemo)
	switch {
	case err == pgx.ErrNoRows:
	case err != nil:
		return err
	case !isDemo:
		return fmt.Errorf("demo: org code %q belongs to a real org; not touching it", Code)
	default:
		keys, err := orgs.Purge(ctx, d.DB, id)
		if err != nil {
			return err
		}
		if d.Store != nil && len(keys) > 0 {
			if err := d.Store.Delete(ctx, keys...); err != nil {
				d.Log.Warn("demo: media objects not deleted", "err", err)
			}
		}
	}
	s := &seeder{ctx: ctx, d: d, call: call, rng: rand.New(rand.NewPCG(2026, 11)), today: now.In(zone())}
	return s.run(password)
}

type obj = map[string]any

type seeder struct {
	ctx   context.Context
	d     *kit.Deps
	call  Call
	rng   *rand.Rand
	today time.Time
	tok   string // owner (demo.reviewer)
	err   error
}

// req runs a request and stops the seed on the first unexpected answer (later calls become no-ops).
func (s *seeder) req(method, path string, body any, want int) obj {
	if s.err != nil {
		return obj{}
	}
	st, b, err := s.call(s.ctx, method, path, s.tok, body)
	if err != nil {
		s.err = fmt.Errorf("demo: %s %s: %w", method, path, err)
		return obj{}
	}
	if st != want {
		s.err = fmt.Errorf("demo: %s %s: status %d: %.400s", method, path, st, b)
		return obj{}
	}
	out := obj{}
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *seeder) post(path string, body any) obj { return s.req("POST", path, body, 201) }

func (s *seeder) one(q string, args ...any) string {
	if s.err != nil {
		return ""
	}
	var v string
	if err := s.d.DB.QueryRow(s.ctx, q, args...).Scan(&v); err != nil {
		s.err = fmt.Errorf("demo: %s: %w", q, err)
	}
	return v
}

func (s *seeder) lookup(list, code string) string {
	return s.one(`SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code)
}

func (s *seeder) catalog(kind, name string) string {
	return s.one(`SELECT id::text FROM catalog_items WHERE kind=$1 AND name=$2 AND status='approved'`, kind, name)
}

// day is today minus n days as YYYY-MM-DD; at is the same day at the given hour (India time) as RFC 3339.
func (s *seeder) day(n int) string { return s.today.AddDate(0, 0, -n).Format("2006-01-02") }
func (s *seeder) at(n, hour int) string {
	t := s.today.AddDate(0, 0, -n)
	return time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, zone()).Format(time.RFC3339)
}

// vary returns base ± pct (deterministic), rounded to step.
func (s *seeder) vary(base, pct, step float64) float64 {
	v := base * (1 + pct*(2*s.rng.Float64()-1))
	return math.Round(v/step) * step
}

func id(o obj) any { return o["id"] }

func (s *seeder) run(password string) error {
	admin, _, err := s.d.Tokens.Issue(uuid.Nil, uuid.New(), "super_admin") // in-process only; never leaves this call
	if err != nil {
		return err
	}
	s.tok = admin
	state := s.one(`SELECT id::text FROM regions WHERE code='IN-MH'`)
	district := s.one(`SELECT id::text FROM regions WHERE code='IN-MH-nashik'`)
	plan := s.one(`SELECT id::text FROM plans WHERE code='large'`)
	enrolled := s.post("/v1/admin/orgs", obj{"code": Code, "name": "AcreNoble Demo Farm", "country_code": "IN",
		"region_id": state, "district_id": district, "plan_id": plan, "language": "en",
		"owner": obj{"name": "Demo Reviewer", "login": "reviewer"}, "age_confirmed": true})
	if s.err != nil {
		return s.err
	}
	org := enrolled["org"].(obj)["id"].(string)
	owner := enrolled["owner"].(obj)["id"].(string)
	hash, err := secure.HashPassword(password)
	if err != nil {
		return err
	}
	if _, err := s.d.DB.Exec(s.ctx, `UPDATE orgs SET is_demo=true WHERE id=$1`, org); err != nil {
		return err
	}
	setPassword := func(uid string) {
		if s.err == nil {
			_, s.err = s.d.DB.Exec(s.ctx, `UPDATE users SET password_hash=$2, must_change_password=false WHERE id=$1`, uid, hash)
		}
	}
	setPassword(owner)
	s.tok, _, err = s.d.Tokens.Issue(uuid.MustParse(owner), uuid.New(), "member")
	if err != nil {
		return err
	}

	fieldWorker := s.one(`SELECT id::text FROM roles WHERE org_id=$1 AND name='Field worker'`, org)
	wk := s.post("/v1/org/members", obj{"name": "Demo Worker", "login": "worker", "role_id": fieldWorker, "age_confirmed": true})
	if s.err != nil {
		return s.err
	}
	worker := wk["member"].(obj)["id"].(string)
	setPassword(worker)

	s.farm(worker)
	if s.err != nil {
		return s.err
	}
	s.req("POST", "/v1/insights/recompute", nil, 200)
	return s.err
}

const acre = 4046.8564224

// farm writes the farm itself and three seasons of work. Season k ends endK days ago (k=2 is the latest).
func (s *seeder) farm(worker string) {
	farm := s.post("/v1/farms", obj{"name": "Sahyadri Farm", "total_area_m2": 4 * acre})
	block := s.post("/v1/blocks", obj{"farm_id": id(farm), "name": "North block"})
	orchard := s.post("/v1/fields", obj{"block_id": id(block), "name": "Mango orchard", "area_m2": 2 * acre})
	veg := s.post("/v1/fields", obj{"block_id": id(block), "name": "Vegetable field", "area_m2": 1.5 * acre})
	m1 := s.post("/v1/plots", obj{"field_id": id(orchard), "name": "M1", "area_m2": 2 * acre})
	v1 := s.post("/v1/plots", obj{"field_id": id(veg), "name": "V1", "area_m2": 0.75 * acre})
	v2 := s.post("/v1/plots", obj{"field_id": id(veg), "name": "V2", "area_m2": 0.75 * acre})
	s.req("POST", fmt.Sprintf("/v1/plots/%v/grid", id(m1)), obj{"rows": 6, "per_row": 8, "numbering": "snake"}, 201)
	well := s.post("/v1/features", obj{"farm_id": id(farm), "type": s.lookup("feature_type", "borewell"), "name": "Borewell"})

	// stock, parties, people, machines
	fert, pest, fung, fuel := s.lookup("item_category", "fertilizer"), s.lookup("item_category", "pesticide"),
		s.lookup("item_category", "fungicide"), s.lookup("item_category", "fuel")
	urea := s.post("/v1/items", obj{"name": "Urea", "category": fert, "unit": "kg", "catalog_id": s.catalog("fertilizer", "Urea")})
	npk := s.post("/v1/items", obj{"name": "NPK 19-19-19", "category": fert, "unit": "kg", "catalog_id": s.catalog("fertilizer", "NPK 19-19-19")})
	mancozeb := s.post("/v1/items", obj{"name": "Mancozeb 75% WP", "category": fung, "unit": "kg", "catalog_id": s.catalog("fungicide", "Mancozeb 75% WP")})
	imida := s.post("/v1/items", obj{"name": "Imidacloprid 17.8% SL", "category": pest, "unit": "l", "catalog_id": s.catalog("pesticide", "Imidacloprid 17.8% SL")})
	diesel := s.post("/v1/items", obj{"name": "Diesel", "category": fuel, "unit": "l"})
	supplier := s.post("/v1/parties", obj{"kind": "supplier", "name": "Krishi Seva Kendra", "credit_days": 30})
	mandi := s.post("/v1/parties", obj{"kind": "buyer", "name": "Nashik APMC trader", "credit_days": 7})
	exporter := s.post("/v1/parties", obj{"kind": "buyer", "name": "Fresh Export Co.", "credit_days": 30})
	labourer := s.lookup("job", "labourer")
	var people []obj
	for _, n := range []string{"Ganesh", "Sunita", "Raju", "Kavita"} {
		people = append(people, s.post("/v1/people", obj{"name": n, "type": "daily", "job": labourer, "wage_type": "daily", "wage_rate": 450}))
	}
	tractor := s.post("/v1/assets", obj{"type": s.lookup("asset_type", "tractor"), "name": "Tractor 45 HP", "cost": 650000})
	hours := s.post("/v1/meters", obj{"kind": "machine_hours", "name": "Tractor hours", "unit": "h", "target_type": "asset", "target_id": id(tractor)})
	pump := s.post("/v1/meters", obj{"kind": "electricity", "name": "Pump meter", "unit": "kWh", "target_type": "feature", "target_id": id(well)})
	s.post("/v1/maintenance-plans", obj{"asset_id": id(tractor), "name": "Oil change", "every_hours": 250, "lead_hours": 10})
	if s.err != nil {
		return
	}

	t := func(code string) string { return s.lookup("activity_type", code) }
	mango, tomato := s.catalog("crop", "Mango"), s.catalog("crop", "Tomato")
	hoursRead, kwh := 100.0, 2000.0
	for k := range 3 {
		end := 30 + 365*(2-k) // the season's last harvest, days ago
		year := s.today.AddDate(0, 0, -end).Year()
		growth := 1 + 0.12*float64(k) // later seasons yield more (better pruning) — the YoY story

		// stock for the season, bought and received at its start
		pur := s.post("/v1/purchases", obj{"party_id": id(supplier), "date": s.day(end + 300), "submit": true, "invoice_no": fmt.Sprintf("KSK-%d-01", year),
			"lines": []any{
				obj{"item_id": id(urea), "qty": 300, "price": s.vary(6, 0.05, 0.5)},
				obj{"item_id": id(npk), "qty": 100, "price": s.vary(120, 0.05, 1)},
				obj{"item_id": id(mancozeb), "qty": 20, "price": s.vary(450, 0.05, 5)},
				obj{"item_id": id(imida), "qty": 5, "price": s.vary(1400, 0.05, 10)},
				obj{"item_id": id(diesel), "qty": 200, "price": s.vary(92, 0.03, 1)}}})
		s.req("POST", fmt.Sprintf("/v1/purchases/%v/receive", id(pur)), obj{"date": s.day(end + 298)}, 200)
		if total, ok := pur["total"].(float64); ok && k < 2 {
			s.post("/v1/payments", obj{"party_id": id(supplier), "direction": "out", "amount": total, "date": s.day(end + 270),
				"allocations": []any{obj{"purchase_id": id(pur), "amount": total}}})
		}

		mb := s.post("/v1/crop-batches", obj{"farm_id": id(farm), "crop_id": mango, "name": fmt.Sprintf("Mango %d", year), "start_date": s.day(end + 330)})
		s.post("/v1/batch-areas", obj{"batch_id": id(mb), "field_id": id(orchard)})
		tb := s.post("/v1/crop-batches", obj{"farm_id": id(farm), "crop_id": tomato, "name": fmt.Sprintf("Tomato %d", year), "start_date": s.day(end + 150)})
		s.post("/v1/batch-areas", obj{"batch_id": id(tb), "field_id": id(veg)})

		done := func(place obj, placeKey, typ, title string, daysAgo int, inputs ...obj) {
			a := s.post("/v1/activities", obj{placeKey: id(place), "type": t(typ), "title": title, "status": "done",
				"done_at": s.at(daysAgo, 9), "due_at": s.at(daysAgo, 9)})
			for _, in := range inputs {
				s.post(fmt.Sprintf("/v1/activity-inputs/%v", id(a)), in)
			}
		}
		spray := func(place obj, placeKey, title string, daysAgo int, product string, item obj, qty, dose float64) {
			a := s.post("/v1/activities", obj{placeKey: id(place), "type": t("spray"), "title": title, "status": "done",
				"done_at": s.at(daysAgo, 7), "due_at": s.at(daysAgo, 7), "chem": obj{"product_id": product, "dose": dose, "ppe_confirmed": true}})
			s.post(fmt.Sprintf("/v1/activity-inputs/%v", id(a)), obj{"item_id": id(item), "qty": qty})
		}
		// mango: pruning after harvest, fertiliser, flowering sprays, irrigation, harvest
		done(orchard, "field_id", "pruning", "Prune after harvest", end+320)
		done(orchard, "field_id", "fertiliser", "Basal dose", end+300, obj{"item_id": id(urea), "qty": s.vary(120, 0.1, 5)}, obj{"item_id": id(npk), "qty": 40})
		spray(orchard, "field_id", "Hopper control at flowering", end+150, s.catalog("pesticide", "Imidacloprid 17.8% SL"), imida, 1.5, 0.3)
		spray(orchard, "field_id", "Powdery mildew cover", end+120, s.catalog("fungicide", "Mancozeb 75% WP"), mancozeb, 6, 2.5)
		for w := 0; w < 8; w++ {
			done(m1, "plot_id", "irrigation", "Irrigate orchard", end+110-w*10)
		}
		// tomato: land prep, transplanting, fertigation, weeding, spray, irrigation
		done(veg, "field_id", "land_prep", "Plough and bed making", end+150, obj{"item_id": id(diesel), "qty": 25})
		done(v1, "plot_id", "sowing", "Transplant seedlings", end+140)
		done(v2, "plot_id", "sowing", "Transplant seedlings", end+139)
		done(veg, "field_id", "fertiliser", "Top dressing", end+110, obj{"item_id": id(urea), "qty": s.vary(60, 0.1, 5)})
		done(veg, "field_id", "weeding", "Hand weeding", end+100)
		spray(veg, "field_id", "Early blight", end+90, s.catalog("fungicide", "Mancozeb 75% WP"), mancozeb, 4, 2.5)
		for w := 0; w < 6; w++ {
			done(veg, "field_id", "irrigation", "Drip irrigation", end+85-w*7)
		}

		// harvest lots and sales: mango 4 pickings, tomato 5 pickings
		sell := func(lot obj, date string, buyer obj, qty, price float64, paid bool) {
			sale := s.post("/v1/sales", obj{"party_id": id(buyer), "date": date, "lines": []any{obj{"lot_id": id(lot), "qty": qty, "price": price}}})
			if total, ok := sale["total"].(float64); ok && paid {
				s.post("/v1/payments", obj{"party_id": id(buyer), "direction": "in", "amount": total, "date": date,
					"allocations": []any{obj{"sale_id": id(sale), "amount": total}}})
			}
		}
		for p := 0; p < 4; p++ {
			n := end + 45 - p*5
			done(m1, "plot_id", "harvest", "Mango picking", n)
			qty := s.vary(900*growth, 0.15, 10)
			grade := "export"
			if p >= 2 {
				grade = "a"
			}
			lot := s.post("/v1/lots", obj{"qty": qty, "unit": "kg", "crop_batch_id": id(mb), "date": s.day(n),
				"grade": s.lookup("grade", grade), "sources": []any{obj{"plot_id": id(m1)}}})
			buyer, price := mandi, s.vary(55, 0.15, 1)
			if grade == "export" {
				buyer, price = exporter, s.vary(95, 0.1, 1)
			}
			sell(lot, s.day(n-1), buyer, qty-10, price, k < 2 || p < 2)
		}
		for p := 0; p < 5; p++ {
			n := end + 25 - p*6
			plot := v1
			if p%2 == 1 {
				plot = v2
			}
			done(plot, "plot_id", "harvest", "Tomato picking", n)
			qty := s.vary(1200*growth, 0.2, 10)
			lot := s.post("/v1/lots", obj{"qty": qty, "unit": "kg", "crop_batch_id": id(tb), "date": s.day(n),
				"grade": s.lookup("grade", "a"), "sources": []any{obj{"plot_id": id(plot)}}})
			sell(lot, s.day(n), mandi, qty, s.vary(18, 0.3, 0.5), k < 2 || p < 3)
		}

		// running costs every month of the season, pump and tractor readings
		for mo := 0; mo < 10; mo++ {
			n := end + 300 - mo*30
			s.post("/v1/expenses", obj{"date": s.day(n), "category": s.lookup("expense_category", "electricity"),
				"amount": s.vary(1800, 0.2, 10), "note": "Pump electricity"})
			kwh += s.vary(220, 0.2, 1)
			s.post("/v1/readings", obj{"meter_id": id(pump), "value": kwh, "ts": s.at(n, 18)})
			hoursRead += s.vary(18, 0.3, 1)
			s.post("/v1/readings", obj{"meter_id": id(hours), "value": hoursRead, "ts": s.at(n, 18)})
		}
		s.post("/v1/expenses", obj{"date": s.day(end + 200), "category": s.lookup("expense_category", "fuel"), "amount": s.vary(4000, 0.1, 50),
			"target_type": "crop_batch", "target_id": id(mb), "note": "Transport to packhouse"})
		for _, mo := range []int{0, 30, 60} { // monsoon rain, manual gauge
			s.post("/v1/weather", obj{"farm_id": id(farm), "date": s.day(end + 200 - mo), "rain_mm": s.vary(60, 0.5, 1)})
		}
		s.req("PATCH", fmt.Sprintf("/v1/crop-batches/%v", id(mb)), obj{"status": "closed", "version": mb["version"]}, 200)
		s.req("PATCH", fmt.Sprintf("/v1/crop-batches/%v", id(tb)), obj{"status": "closed", "version": tb["version"]}, 200)
	}

	// the current season: open batch, the last four weeks of attendance and wages, an advance, tasks for today
	cur := s.post("/v1/crop-batches", obj{"farm_id": id(farm), "crop_id": mango, "name": fmt.Sprintf("Mango %d", s.today.Year()+1),
		"start_date": s.day(20)})
	s.post("/v1/batch-areas", obj{"batch_id": id(cur), "field_id": id(orchard)})
	for n := 28; n >= 1; n-- {
		if s.today.AddDate(0, 0, -n).Weekday() == time.Sunday {
			continue
		}
		var entries []any
		for i, p := range people {
			st := "present"
			if s.rng.IntN(10) == 0 {
				st = "absent"
			} else if i == 3 && n%5 == 0 {
				st = "half"
			}
			entries = append(entries, obj{"person_id": id(p), "status": st})
		}
		s.req("PUT", "/v1/attendance/day", obj{"date": s.day(n), "entries": entries}, 200)
	}
	for _, p := range people {
		s.post(fmt.Sprintf("/v1/people/%v/wages", id(p)), obj{"from": s.day(28), "to": s.day(15)})
	}
	adv := s.post("/v1/worker-ledger", obj{"person_id": id(people[0]), "kind": "advance", "amount": 5000, "date": s.day(20), "note": "Festival advance"})
	_ = adv
	s.post("/v1/worker-ledger", obj{"person_id": id(people[0]), "kind": "repayment", "amount": 2000, "date": s.day(6)})

	s.post("/v1/activities", obj{"field_id": id(orchard), "type": t("pruning"), "title": "Remove dead wood", "assignee_id": worker,
		"due_at": s.at(-1, 9)})
	s.post("/v1/activities", obj{"plot_id": id(m1), "type": t("irrigation"), "title": "Irrigate orchard", "assignee_id": worker,
		"due_at": s.at(0, 8)})
	s.post("/v1/activities", obj{"field_id": id(veg), "type": t("land_prep"), "title": "Prepare beds for next tomato crop",
		"due_at": s.at(3, 9)}) // overdue: shows in alerts
	s.post("/v1/observations", obj{"plot_id": id(m1), "kind": "pest", "severity": 1, "date": s.day(1), "notes": "Few hoppers on new flush, row 2"})
	s.req("PATCH", fmt.Sprintf("/v1/items/%v", id(urea)), obj{"min_stock": 400, "version": urea["version"]}, 200) // low stock alert
	s.post("/v1/budgets", obj{"name": "Mango next season", "period_from": s.day(20), "period_to": s.today.AddDate(0, 0, 300).Format("2006-01-02"),
		"target_type": "crop_batch", "target_id": id(cur), "amount": 60000})
	s.livestock(farm)
	s.business(farm, veg, supplier, exporter, people[2], tomato)
}

// business (M13-B8): a season of the business and site modules on top of the farm — owner capital journal, a
// crop loan with its EMIs (the latest one overdue) and an insurance policy, a request → RFQ → three quotes →
// award → partly received PO, a delivered cold-chain trip, a nursery batch transplanted into a new tomato crop,
// hail damage on that crop, a rooftop solar plant with 12 power bills, a month of mandi prices and three weeks
// of visitors (one still on site). All names are fictional.
func (s *seeder) business(farm, veg, supplier, buyer, driver obj, tomato string) {
	ymd := func(t time.Time) string { return t.Format("2006-01-02") }
	ist := zone()

	// books: the owner put money in the bank at the start of the year
	accts := s.req("GET", "/v1/ledger/accounts?limit=200", nil, 200)
	acct := func(code string) any {
		if items, ok := accts["items"].([]any); ok {
			for _, x := range items {
				if a := x.(obj); a["code"] == code {
					return a["id"]
				}
			}
		}
		return nil
	}
	s.post("/v1/ledger/journals", obj{"date": s.day(330), "narration": "Owner's capital for the year", "lines": []any{
		obj{"account_id": acct("1110"), "debit": 200000, "credit": 0}, obj{"account_id": acct("3100"), "debit": 0, "credit": 200000}}})

	// crop loan: 3,00,000 at 9 % EMI over 24 months; paid every month except the latest
	lender := s.post("/v1/parties", obj{"kind": "lender", "name": "Village co-operative bank"})
	loan := s.post("/v1/loans", obj{"lender_id": id(lender), "principal": 300000, "rate_pct": 9, "method": "emi", "tenure_months": 24,
		"start_on": s.day(300), "purpose": "Drip and packhouse"})
	s.post("/v1/payments", obj{"party_id": id(lender), "direction": "in", "amount": 300000, "method": "bank", "date": s.day(300),
		"allocations": []any{obj{"loan_id": id(loan), "amount": 300000}}})
	if inst, ok := loan["installments"].([]any); ok {
		var past []obj
		for _, x := range inst {
			if it := x.(obj); fmt.Sprint(it["due_on"]) < ymd(s.today) {
				past = append(past, it)
			}
		}
		for i, it := range past {
			if i == len(past)-1 {
				break // the latest EMI is left unpaid: the overdue alert shows
			}
			due, _ := time.ParseInLocation("2006-01-02", fmt.Sprint(it["due_on"]), ist)
			amt := math.Round((it["principal"].(float64)+it["interest"].(float64))*100) / 100
			s.post("/v1/payments", obj{"party_id": id(lender), "direction": "out", "amount": amt, "method": "bank", "date": ymd(due),
				"allocations": []any{obj{"loan_id": id(loan), "amount": amt}}})
		}
	}
	insurer := s.post("/v1/parties", obj{"kind": "insurer", "name": "Crop insurance company"})
	s.post("/v1/finance-records", obj{"kind": "insurance", "title": "Crop insurance, mango and tomato", "provider_id": id(insurer),
		"ref_no": "DEMO-POL-0001", "amount": 250000, "premium": 5000, "start_on": s.day(200), "end_on": ymd(s.today.AddDate(0, 0, 165)),
		"due_on": ymd(s.today.AddDate(0, 0, 10)), "status": "active"})

	// procurement: request → RFQ to three suppliers → quotes → award the lowest landed cost → first receipt
	fert := s.lookup("item_category", "fertilizer")
	dap := s.post("/v1/items", obj{"name": "DAP", "category": fert, "unit": "kg"})
	potash := s.post("/v1/items", obj{"name": "Muriate of potash", "category": fert, "unit": "kg"})
	s2 := s.post("/v1/parties", obj{"kind": "supplier", "name": "Godavari Agro Traders", "credit_days": 15})
	s3 := s.post("/v1/parties", obj{"kind": "supplier", "name": "Nashik Farm Inputs", "credit_days": 7})
	pr := s.post("/v1/purchase-requests", obj{"need_by": ymd(s.today.AddDate(0, 0, 7)), "notes": "Basal dose for the new tomato crop",
		"lines": []any{obj{"item_id": id(dap), "qty": 200}, obj{"item_id": id(potash), "qty": 100}}})
	rfq := s.post("/v1/rfqs", obj{"request_id": id(pr), "title": "Fertiliser for the tomato crop", "due_on": s.day(1),
		"party_ids": []any{id(supplier), id(s2), id(s3)}})
	if lines, ok := rfq["lines"].([]any); ok && len(lines) == 2 {
		l0, l1 := lines[0].(obj)["id"], lines[1].(obj)["id"]
		quote := func(p obj, pd, pk, freight float64, days int) obj {
			return s.post("/v1/quotes", obj{"rfq_id": id(rfq), "party_id": id(p), "valid_until": ymd(s.today.AddDate(0, 0, 20)),
				"delivery_days": days, "freight": freight, "terms": "15 days credit", "lines": []any{
					obj{"rfq_line_id": l0, "price": pd, "tax_pct": 5}, obj{"rfq_line_id": l1, "price": pk, "tax_pct": 5}}})
		}
		quote(supplier, 29, 36, 600, 3)
		quote(s2, 28, 35, 300, 2)
		rfq = quote(s3, 27.5, 37, 900, 5) // returns the RFQ with every quote
		var best any
		if qs, ok := rfq["quotes"].([]any); ok {
			for _, x := range qs {
				if q := x.(obj); q["party_id"] == id(s2) {
					best = q["id"]
				}
			}
		}
		po := s.post(fmt.Sprintf("/v1/rfqs/%v/award", id(rfq)), obj{"quote_id": best})
		if pl, ok := po["lines"].([]any); ok && len(pl) == 2 {
			s.req("POST", fmt.Sprintf("/v1/purchases/%v/receipts", id(po)), obj{"lines": []any{
				obj{"purchase_line_id": pl[0].(obj)["id"], "qty_received": 120, "qty_rejected": 5}}}, 200)
		}
	}

	// cold chain: the last mango lot goes to the exporter in the farm pickup, 10–13 °C, read by hand
	pickup := s.post("/v1/assets", obj{"farm_id": id(farm), "type": s.lookup("asset_type", "vehicle"), "name": "Pickup (1 t)"})
	org := s.req("GET", "/v1/org", nil, 200)
	lot := s.one(`SELECT id::text FROM lots WHERE org_id=$1 AND qty_left>0 AND crop_batch_id IS NOT NULL ORDER BY date DESC LIMIT 1`, org["id"])
	trip := s.post("/v1/trips", obj{"vehicle_id": id(pickup), "driver_id": id(driver), "to_type": "party", "to_id": id(buyer),
		"to_text": "Packhouse, Nashik", "temp_min": 10, "temp_max": 13, "freight": 1200, "freight_by": "farm",
		"loads": []any{obj{"ref_type": "lot", "ref_id": lot}}})
	left := time.Date(s.today.Year(), s.today.Month(), s.today.Day(), 5, 0, 0, 0, ist).AddDate(0, 0, -3)
	s.req("POST", fmt.Sprintf("/v1/trips/%v/depart", id(trip)), obj{"at": left.Format(time.RFC3339), "odo_start": 15200}, 200)
	for m := 0; m <= 300; m += 30 {
		s.post(fmt.Sprintf("/v1/trips/%v/readings", id(trip)), obj{"ts": left.Add(time.Duration(m) * time.Minute).Format(time.RFC3339),
			"value": s.vary(11.5, 0.06, 0.1)})
	}
	s.req("POST", fmt.Sprintf("/v1/trips/%v/deliver", id(trip)), obj{"at": left.Add(6 * time.Hour).Format(time.RFC3339),
		"odo_end": 15342, "fuel_l": 14, "received_by": "Packhouse supervisor", "condition": "good"}, 200)

	// nursery: 500 tomato seedlings sown 45 days ago → 430 up, 20 culled, 400 transplanted into a new crop
	seed := s.post("/v1/items", obj{"name": "Tomato seed (hybrid)", "category": s.lookup("item_category", "seed"), "unit": "kg"})
	s.post("/v1/stock-moves", obj{"item_id": id(seed), "kind": "purchase_in", "qty": 0.1, "unit": "kg", "unit_cost": 40000})
	house := s.post("/v1/features", obj{"farm_id": id(farm), "type": s.lookup("feature_type", "shed"), "name": "Nursery shade net"})
	nb := s.post("/v1/nursery-batches", obj{"farm_id": id(farm), "feature_id": id(house), "crop_id": tomato, "sown_on": s.day(45),
		"trays": 5, "cells_per_tray": 100, "seed_item_id": id(seed), "seed_qty": 25, "seed_unit": "g"})
	nlog := func(body obj) { s.post(fmt.Sprintf("/v1/nursery-batches/%v/logs", id(nb)), body) }
	nlog(obj{"kind": "germinated", "qty": 430, "date": s.day(38)})
	nlog(obj{"kind": "cost", "amount": 900, "date": s.day(35), "notes": "Cocopeat and labour"})
	nlog(obj{"kind": "culled", "qty": 20, "date": s.day(30)})
	crop := s.post("/v1/crop-batches", obj{"farm_id": id(farm), "crop_id": tomato, "season": s.lookup("season", "rabi"),
		"year": s.today.Year(), "name": fmt.Sprintf("Tomato %d rabi", s.today.Year()), "start_date": s.day(21)})
	s.post("/v1/batch-areas", obj{"batch_id": id(crop), "field_id": id(veg)})
	nlog(obj{"kind": "transplanted", "qty": 400, "crop_batch_id": id(crop), "date": s.day(20)})

	// hail 9 days ago: a third of the vegetable field hit, the young tomato crop lost plants
	hail := s.post("/v1/incidents", obj{"farm_id": id(farm), "date": s.day(9), "kind": "weather", "event": "hail",
		"start_on": s.day(9), "end_on": s.day(9), "severity": "high", "title": "Hailstorm"})
	s.post("/v1/incident-impacts", obj{"incident_id": id(hail), "target_type": "field", "target_id": id(veg), "area_pct": 30})
	s.post("/v1/incident-impacts", obj{"incident_id": id(hail), "target_type": "crop_batch", "target_id": id(crop),
		"area_pct": 30, "est_loss": 6000, "notes": "Leaves torn, 40 plants broken"})

	// rooftop solar on the packhouse: 12 months of meter readings and power bills, a capital subsidy
	plant := s.post("/v1/assets", obj{"farm_id": id(farm), "type": s.lookup("asset_type", "other"), "name": "Rooftop solar 5 kW",
		"cost": 250000, "useful_life_y": 25})
	solar := s.post("/v1/meters", obj{"kind": "solar", "name": "Solar generation", "unit": "kwh", "target_type": "asset", "target_id": id(plant)})
	export := s.post("/v1/meters", obj{"kind": "grid_export", "name": "Solar export", "unit": "kwh", "target_type": "asset", "target_id": id(plant)})
	grid := s.post("/v1/meters", obj{"kind": "electricity", "name": "Packhouse grid meter", "unit": "kwh", "target_type": "feature", "target_id": id(house)})
	board := s.post("/v1/parties", obj{"kind": "supplier", "name": "State electricity board"})
	s.post("/v1/finance-records", obj{"kind": "subsidy", "title": "Rooftop solar subsidy", "amount": 78000, "asset_id": id(plant), "status": "received"})
	month0 := time.Date(s.today.Year(), s.today.Month(), 1, 0, 0, 0, 0, ist)
	gen, exp, imp := 0.0, 0.0, 0.0
	for i := 12; i >= 0; i-- {
		ts := month0.AddDate(0, -i, 0).Format(time.RFC3339)
		s.post("/v1/readings", obj{"meter_id": id(solar), "value": math.Round(gen), "ts": ts})
		s.post("/v1/readings", obj{"meter_id": id(export), "value": math.Round(exp), "ts": ts})
		s.post("/v1/readings", obj{"meter_id": id(grid), "value": math.Round(imp), "ts": ts})
		if i == 0 {
			break
		}
		g, e, u := s.vary(600, 0.12, 1), s.vary(150, 0.2, 1), s.vary(260, 0.15, 1)
		gen, exp, imp = gen+g, exp+e, imp+u
		from := month0.AddDate(0, -i, 0)
		to := from.AddDate(0, 1, -1)
		energy := math.Round(u * 8)
		credit := math.Round(e * 3)
		s.post("/v1/utility-bills", obj{"meter_id": id(grid), "provider_id": id(board), "consumer_no": "DEMO-000123",
			"period_from": ymd(from), "period_to": ymd(to), "units_billed": u, "fixed": 120, "energy": energy,
			"tax": math.Round(energy * 0.16), "export_kwh": e, "export_credit": credit,
			"total": 120 + energy + math.Round(energy*0.16) - credit, "due_on": ymd(to.AddDate(0, 0, 15))})
	}

	// mandi prices: a month of tomato and mango modal prices (₹ per quintal) at two markets
	mango := s.catalog("crop", "Mango")
	for n := 30; n >= 0; n-- {
		if s.today.AddDate(0, 0, -n).Weekday() == time.Sunday {
			continue
		}
		t := s.vary(1800+20*float64(30-n), 0.1, 10)
		s.post("/v1/market-prices", obj{"crop_id": tomato, "market": "Nashik APMC", "date": s.day(n),
			"min": math.Round(t * 0.8), "max": math.Round(t * 1.2), "modal": t})
		s.post("/v1/market-prices", obj{"crop_id": tomato, "market": "Pune APMC", "date": s.day(n), "modal": s.vary(t*1.08, 0.05, 10)})
		if n%3 == 0 {
			s.post("/v1/market-prices", obj{"crop_id": mango, "market": "Nashik APMC", "date": s.day(n), "modal": s.vary(6500, 0.08, 50)})
		}
	}

	// visitors: three weeks at the gate; the input dealer is on site now
	purpose := func(code string) string { return s.lookup("visit_purpose", code) }
	at := func(daysAgo, hour, minute int) time.Time {
		d := s.today.AddDate(0, 0, -daysAgo)
		return time.Date(d.Year(), d.Month(), d.Day(), hour, minute, 0, 0, ist)
	}
	visits := []struct {
		name, org, purpose string
		day, hour, stay    int
	}{
		{"Mango buyer", "Fresh Export Co.", "buyer", 20, 10, 90}, {"Agri officer", "Taluka agriculture office", "advisor", 17, 11, 60},
		{"Vet doctor", "Veterinary dispensary", "vet", 15, 9, 45}, {"Drip technician", "Drip service", "contractor", 12, 10, 180},
		{"Tomato trader", "Nashik APMC trader", "buyer", 9, 16, 40}, {"Insurance surveyor", "Crop insurance company", "inspector", 7, 11, 120},
		{"Relatives", "", "guest", 5, 17, 150}, {"Fertiliser delivery", "Godavari Agro Traders", "supplier", 2, 14, 30},
		{"Vet doctor", "Veterinary dispensary", "vet", 1, 8, 30},
	}
	for _, v := range visits {
		in := at(v.day, v.hour, 15)
		s.post("/v1/visits", obj{"farm_id": id(farm), "name": v.name, "organisation": v.org, "purpose": purpose(v.purpose),
			"people_count": 1 + v.stay%3, "in_at": in.Format(time.RFC3339), "out_at": in.Add(time.Duration(v.stay) * time.Minute).Format(time.RFC3339),
			"ack": true})
	}
	now := time.Now().In(ist)
	s.post("/v1/visits", obj{"farm_id": id(farm), "name": "Seed company rep", "organisation": "Hybrid seeds", "purpose": purpose("supplier"),
		"in_at": now.Add(-40 * time.Minute).Format(time.RFC3339), "vehicle_no": "MH 15 AB 0000", "ack": true})
}

// livestock (M12-B5): the livestock module on, a small dairy (five cows, a month of milking, feed, sales to the milk
// collection centre) and a layer flock kept as a count (eggs, feed, two sample weighings, a vaccine). It is built so
// the livestock alerts show: one cow's milk drops today, one has shown no heat 70 days after calving, one calves in
// 5 days, the herd's FMD booster is due in 2 days.
func (s *seeder) livestock(farm obj) {
	org := s.req("GET", "/v1/org", nil, 200)
	s.req("PATCH", "/v1/org/settings", obj{"modules_on": []string{"livestock"}, "version": org["version"]}, 200)
	cattle, poultry := s.catalog("species", "Cattle"), s.catalog("species", "Poultry")
	shed := s.post("/v1/features", obj{"farm_id": id(farm), "type": s.lookup("feature_type", "shed"), "name": "Cow shed"})
	coop := s.post("/v1/features", obj{"farm_id": id(farm), "type": s.lookup("feature_type", "coop"), "name": "Layer shed"})
	herd := s.post("/v1/animal-groups", obj{"farm_id": id(farm), "kind": "herd", "species_id": cattle, "name": "Milking herd",
		"purpose": s.lookup("animal_purpose", "dairy"), "feature_id": id(shed), "started_on": s.day(400)})
	cow := func(tag, name, breed string, bornDaysAgo int) obj {
		return s.post("/v1/animals", obj{"group_id": id(herd), "species_id": cattle, "breed_id": s.catalog("breed", breed),
			"tag": tag, "name": name, "sex": "f", "born_on": s.day(bornDaysAgo), "origin": "bought"})
	}
	gauri := cow("MH-101", "Gauri", "Gir", 2200)
	ganga := cow("MH-102", "Ganga", "HF crossbred", 1900)
	kamdhenu := cow("MH-103", "Kamdhenu", "Sahiwal", 2500)
	laxmi := cow("MH-104", "Laxmi", "Jersey crossbred", 1600)
	cow("MH-105", "Nandini", "Gir", 500) // heifer
	event := func(a obj, kind string, daysAgo int, extra obj) {
		body := obj{"animal_id": id(a), "kind": kind, "date": s.day(daysAgo)}
		for k, v := range extra {
			body[k] = v
		}
		s.post("/v1/animal-events", body)
	}
	calf := func(tag, sex string) obj {
		return obj{"measures": obj{"offspring": []any{obj{"tag": tag, "sex": sex}}}, "result": "1 calf"}
	}
	// Gauri: calved 95 days ago, served 40 days ago and confirmed in calf (status pregnant: not milked in the alerts)
	event(gauri, "birth", 95, calf("MH-101-6", "f"))
	event(gauri, "heat", 62, nil)
	event(gauri, "service", 40, obj{"measures": obj{"method": "ai"}})
	// Ganga: calved 70 days ago, no heat since → no_heat alert
	event(ganga, "birth", 70, calf("MH-102-5", "m"))
	// Kamdhenu: served 278 days ago, pregnant, dried off → birth_due in 5 days
	event(kamdhenu, "birth", 640, calf("MH-103-4", "f"))
	event(kamdhenu, "service", 278, obj{"measures": obj{"method": "ai"}})
	event(kamdhenu, "pregnancy_check", 220, obj{"result": "pregnant"})
	event(kamdhenu, "dry_off", 60, nil)
	// Laxmi: calved 30 days ago; her milk drops today → milk_drop alert
	event(laxmi, "birth", 30, calf("MH-104-3", "f"))
	event(gauri, "pregnancy_check", 5, obj{"result": "pregnant"})

	// a month of milking, morning and evening; each day's lot goes to the collection centre
	centre := s.post("/v1/parties", obj{"kind": "buyer", "name": "Village milk collection centre", "credit_days": 10})
	for n := 29; n >= 0; n-- {
		for _, session := range []string{"am", "pm"} {
			l := s.vary(5.5, 0.08, 0.1)
			if n == 0 {
				l = 3.2 // Laxmi is off her feed
			}
			s.req("POST", "/v1/production-bulk", obj{"date": s.day(n), "session": session, "product": "milk", "rows": []any{
				obj{"animal_id": id(gauri), "qty": s.vary(7.5, 0.06, 0.1), "quality": obj{"fat": s.vary(4.6, 0.05, 0.1)}},
				obj{"animal_id": id(ganga), "qty": s.vary(9, 0.06, 0.1), "quality": obj{"fat": s.vary(3.6, 0.05, 0.1)}},
				obj{"animal_id": id(laxmi), "qty": l, "quality": obj{"fat": s.vary(4.2, 0.05, 0.1)}}}}, 200)
		}
		if n > 0 { // today's milk is still in the can
			lot := s.one(`SELECT id::text || '|' || qty_left::text FROM lots WHERE animal_group_id=$1 AND product='milk' AND date=$2::date`, id(herd), s.day(n))
			if s.err == nil {
				var lotID string
				var qty float64
				_, _ = fmt.Sscanf(strings.Replace(lot, "|", " ", 1), "%s %g", &lotID, &qty)
				sale := s.post("/v1/sales", obj{"party_id": id(centre), "date": s.day(n), "lines": []any{obj{"lot_id": lotID, "qty": qty, "price": 38}}})
				if total, ok := sale["total"].(float64); ok && n > 10 {
					s.post("/v1/payments", obj{"party_id": id(centre), "direction": "in", "amount": total, "date": s.day(n - 10),
						"allocations": []any{obj{"sale_id": id(sale), "amount": total}}})
				}
			}
		}
	}

	// feed: concentrate and green fodder, given weekly; FMD vaccine with a booster due in 2 days
	feed, vet := s.lookup("item_category", "feed"), s.lookup("item_category", "vaccine")
	cattleFeed := s.post("/v1/items", obj{"name": "Cattle feed (pellets)", "category": feed, "unit": "kg"})
	layerMash := s.post("/v1/items", obj{"name": "Layer mash", "category": feed, "unit": "kg"})
	green := s.post("/v1/items", obj{"name": "Green fodder (Napier)", "category": s.lookup("item_category", "fodder"), "unit": "kg", "default_price": 2})
	fmd := s.post("/v1/items", obj{"name": "FMD vaccine", "category": vet, "unit": "ml", "repeat_days": 180})
	rd := s.post("/v1/items", obj{"name": "RD (Lasota) vaccine", "category": vet, "unit": "ml"})
	for _, in := range []obj{{"item_id": id(cattleFeed), "qty": 1000, "unit_cost": s.vary(28, 0.05, 0.5)},
		{"item_id": id(layerMash), "qty": 2000, "unit_cost": s.vary(32, 0.05, 0.5)}, {"item_id": id(green), "qty": 6000, "unit_cost": 2},
		{"item_id": id(fmd), "qty": 50, "unit_cost": 12}, {"item_id": id(rd), "qty": 300, "unit_cost": 1.5}} {
		in["kind"] = "purchase_in"
		s.post("/v1/stock-moves", in)
	}
	t := s.lookup("activity_type", "feeding")
	flock := s.post("/v1/animal-groups", obj{"farm_id": id(farm), "kind": "flock", "species_id": poultry, "name": "Layers (BV-300)",
		"purpose": s.lookup("animal_purpose", "layer"), "feature_id": id(coop), "head_count": 300, "started_on": s.day(150)})
	for w := 4; w >= 1; w-- {
		n := w*7 - 3
		s.post("/v1/activities", obj{"animal_group_id": id(herd), "type": t, "title": "Week's feed", "status": "done", "done_at": s.at(n, 8),
			"due_at": s.at(n, 8), "inputs": []any{obj{"item_id": id(cattleFeed), "qty": 7 * 3 * 4}, obj{"item_id": id(green), "qty": 7 * 3 * 25}}})
		s.post("/v1/activities", obj{"animal_group_id": id(flock), "type": t, "title": "Week's mash", "status": "done", "done_at": s.at(n, 8),
			"due_at": s.at(n, 8), "inputs": []any{obj{"item_id": id(layerMash), "qty": s.vary(7*300*0.115, 0.03, 1)}}})
	}
	s.post("/v1/animal-events", obj{"group_id": id(herd), "kind": "vaccination", "item_id": id(fmd), "qty": 10, "date": s.day(178)})

	// layers: eggs every day (about 87 % laying), a few deaths, sample weighings, RD vaccine
	for n := 29; n >= 0; n-- {
		s.req("POST", "/v1/production-bulk", obj{"date": s.day(n), "product": "eggs", "rows": []any{
			obj{"group_id": id(flock), "qty": s.vary(261, 0.03, 1), "rejected": s.vary(4, 0.5, 1)}}}, 200)
		if n%9 == 4 {
			s.post("/v1/animal-events", obj{"group_id": id(flock), "kind": "death", "date": s.day(n), "measures": obj{"count": 1}})
		}
	}
	s.post("/v1/animal-events", obj{"group_id": id(flock), "kind": "weight", "date": s.day(28), "measures": obj{"weight_kg": 1.62}})
	s.post("/v1/animal-events", obj{"group_id": id(flock), "kind": "weight", "date": s.day(1), "measures": obj{"weight_kg": 1.71}})
	s.post("/v1/animal-events", obj{"group_id": id(flock), "kind": "vaccination", "item_id": id(rd), "qty": 300, "date": s.day(20),
		"next_due_on": s.today.AddDate(0, 0, 40).Format("2006-01-02")})
}
