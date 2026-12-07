package costs

import "testing"

func p(x float64) *float64 { return &x }

func eq(a *float64, b float64) bool { return a != nil && *a == b }

func TestLabour(t *testing.T) {
	cases := []struct {
		name                       string
		wage                       string
		rate, hours, units, amount *float64
		want                       *float64
		ledger                     bool
	}{
		{"piece units", "piece", p(5), nil, p(40), nil, p(200), true},
		{"piece no units", "piece", p(5), p(4), nil, nil, nil, false},
		{"daily half day", "daily", p(400), p(4), nil, nil, p(200), false},
		{"monthly hours", "monthly", p(20800), p(2), nil, nil, p(200), false},
		{"agreed pay contract", "", nil, nil, nil, p(350), p(350), true},
		{"agreed pay daily worker", "daily", p(400), nil, nil, p(100), p(100), false},
		{"no rate", "daily", nil, p(8), nil, nil, nil, false},
	}
	for _, c := range cases {
		got, ledger := Labour(c.wage, c.rate, c.hours, c.units, c.amount)
		if (c.want == nil) != (got == nil) || (c.want != nil && *got != *c.want) || ledger != c.ledger {
			t.Errorf("%s: got %v ledger %v", c.name, got, ledger)
		}
	}
}

func TestMachine(t *testing.T) {
	s := Default()
	if c := Machine(s, p(2), p(600), nil, nil, nil); !eq(c, 1200) {
		t.Fatalf("hourly: %v", c)
	}
	// 500000 / 10 y / 500 h = 100 per hour
	if c := Machine(s, p(3), nil, p(500000), p(10), nil); !eq(c, 300) {
		t.Fatalf("depreciation: %v", c)
	}
	s.FuelRate = 90
	if c := Machine(s, p(1), p(600), nil, nil, p(5)); !eq(c, 1050) {
		t.Fatalf("fuel: %v", c)
	}
	if Machine(s, nil, p(600), nil, nil, nil) != nil || Machine(s, p(1), nil, nil, nil, nil) != nil {
		t.Fatal("unknown hours or rate must be nil")
	}
	if h := MachineHours(nil, p(100), p(103.5)); !eq(h, 3.5) {
		t.Fatalf("meter hours: %v", h)
	}
}

func TestResourceAndValid(t *testing.T) {
	s := Settings{EnergyRate: 8, WaterRate: 20, MachineHoursPerYear: 500}
	if c := Resource(s, "energy", 10, nil); !eq(c, 80) {
		t.Fatalf("energy: %v", c)
	}
	if c := Resource(s, "water", 5000, nil); !eq(c, 100) {
		t.Fatalf("water: %v", c)
	}
	if Resource(s, "fuel", 10, nil) != nil {
		t.Fatal("no fuel rate → nil")
	}
	if c := Resource(s, "fuel", 10, p(7)); !eq(c, 7) {
		t.Fatal("own cost wins")
	}
	if len(s.Valid()) != 0 || len(Settings{EnergyRate: -1}.Valid()) != 2 {
		t.Fatal("valid")
	}
}
