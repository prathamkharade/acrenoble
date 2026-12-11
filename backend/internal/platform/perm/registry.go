// Package perm is the permission registry (RULES.md §1) and the middleware that
// enforces it. Codes are "<module>.<action>". The registry is the only source:
// roles store a subset of these codes, `GET /v1/org/permissions` serves it to the
// role editor, and unknown codes are rejected on save.
package perm

import "slices"

const (
	View    = "view"
	Create  = "create"
	Edit    = "edit"
	Delete  = "delete"
	Approve = "approve"
	Export  = "export"
)

type Module struct {
	Key     string   `json:"key"`
	Group   string   `json:"group"` // UI grouping: farm, work, stock, money, people, assets, records, admin
	Actions []string `json:"actions"`
	Money   bool     `json:"money"` // amounts in this module are hidden unless the role has see_money
}

var (
	crud    = []string{View, Create, Edit, Delete, Export}
	crudApp = []string{View, Create, Edit, Delete, Approve, Export}
)

// Registry lists every module. Add a module here in the milestone that adds its endpoints.
var Registry = []Module{
	{"structure", "farm", crud, false},
	{"plants", "farm", crud, false},
	{"crops", "farm", crud, false},
	{"observations", "farm", crud, false},
	{"activities", "work", crudApp, false},
	{"tasks_assign", "work", []string{View, Create, Edit}, false},
	{"harvest", "work", crud, false},
	{"stock", "stock", crud, false},
	{"catalog", "stock", []string{View, Create}, false}, // shared catalogue: search + add private items
	{"purchases", "stock", crudApp, true},
	{"parties", "stock", crud, false},
	{"trips", "stock", crud, false}, // M13-B4: trips, loads, cold chain, delivery proof (freight amounts need see_money)
	{"sales", "money", crudApp, true},
	{"expenses", "money", crudApp, true},
	{"payments", "money", crudApp, true},
	{"budgets", "money", crud, true},
	{"finance_records", "money", crud, true},
	{"loans", "money", crud, true},                                           // M13-B2: loans, schedules (money moves through payments)
	{"ledger", "money", []string{View, Create, Edit, Approve, Export}, true}, // M13: accounts, journals, periods, reports
	{"market", "money", crud, false},                                         // M13-B6: mandi prices (org rows private, api rows shared)
	{"people", "people", crud, false},
	{"attendance", "people", crud, false},
	{"worker_money", "people", crudApp, true},
	{"cover", "people", []string{View, Create, Edit, Delete}, false}, // cover plans + absences (M9)
	{"visitors", "people", crud, false},                              // M13-B7: visitor register (gate check-in/out)
	{"assets", "assets", crudApp, false},
	{"water", "assets", crud, false},
	{"energy", "assets", crud, false},
	{"weather", "assets", crud, false},
	{"sensors", "assets", crud, false},
	{"automation", "assets", []string{View, Create, Edit, Delete}, false}, // valve/pump commands + interlocks (M10b)
	{"tests", "records", crud, false},
	{"documents", "records", crud, false},
	{"knowledge", "records", crud, false},
	{"waste", "records", crud, false},
	{"ecology", "records", crud, false},
	{"livestock", "farm", crud, false}, // M12: herds, flocks, animals (optional module, off until switched on)
	{"compliance", "records", crud, false},
	{"risks", "records", crud, false},
	{"reports", "records", []string{View, Export}, false},
	{"alerts", "records", []string{View, Edit}, false},
	{"members", "admin", []string{View, Create, Edit, Delete}, false},
	{"roles", "admin", []string{View, Create, Edit, Delete}, false},
	{"approvals", "admin", []string{View, Approve}, false},
	{"settings", "admin", []string{View, Edit}, false},
}

var known = func() map[string]bool {
	m := map[string]bool{}
	for _, mod := range Registry {
		for _, a := range mod.Actions {
			m[mod.Key+"."+a] = true
		}
	}
	return m
}()

// Optional modules are off for an org until its owner switches them on (orgs.modules_on, Settings → "Things we do
// on this farm"). While off, no member holds any of their codes; switching back on loses nothing.
var Optional = []string{"livestock"}

// IsOptional reports whether module key can be switched on and off.
func IsOptional(key string) bool { return slices.Contains(Optional, key) }

// Known reports whether code is in the registry.
func Known(code string) bool { return known[code] }

// All returns every code (the owner role's effective set).
func All() []string {
	out := make([]string, 0, len(known))
	for _, mod := range Registry {
		for _, a := range mod.Actions {
			out = append(out, mod.Key+"."+a)
		}
	}
	return out
}

// Template is a role seeded into every new org (editable and deletable, except Owner).
type Template struct {
	Name        string
	IsOwner     bool
	SeeMoney    bool
	Visibility  string
	Permissions []string
}

// pick returns codes for the given modules restricted to the given actions (nil = all of the module's actions).
func pick(modules []string, actions []string) []string {
	var out []string
	for _, mod := range Registry {
		if !slices.Contains(modules, mod.Key) {
			continue
		}
		for _, a := range mod.Actions {
			if actions == nil || slices.Contains(actions, a) {
				out = append(out, mod.Key+"."+a)
			}
		}
	}
	return out
}

func except(codes []string, drop ...string) []string {
	return slices.DeleteFunc(slices.Clone(codes), func(c string) bool { return slices.Contains(drop, c) })
}

var (
	fieldMods = []string{"catalog", "structure", "plants", "crops", "observations", "activities", "harvest", "attendance", "weather", "tests", "waste", "ecology", "risks"}
	moneyMods = []string{"purchases", "sales", "expenses", "payments", "budgets", "finance_records", "worker_money", "parties", "ledger", "loans", "market"}
	allMods   = func() []string {
		var k []string
		for _, m := range Registry {
			k = append(k, m.Key)
		}
		return k
	}()
	rw = []string{View, Create, Edit}
)

// Templates (RULES.md §1 / APP.md Roles). Owners get every code implicitly.
func Templates() []Template {
	return []Template{
		{Name: "Owner", IsOwner: true, SeeMoney: true, Visibility: "all", Permissions: All()},
		{Name: "Partner", SeeMoney: true, Visibility: "all", Permissions: All()},
		{Name: "Manager", SeeMoney: true, Visibility: "all",
			Permissions: except(pick(allMods, nil), "roles.create", "roles.edit", "roles.delete", "settings.edit", "members.delete")},
		{Name: "Supervisor", Visibility: "all",
			Permissions: append(pick(slices.Concat(fieldMods, []string{"livestock"}), rw), pick([]string{"tasks_assign", "people", "stock", "trips", "assets", "water", "energy", "documents", "knowledge", "alerts", "cover", "compliance", "market", "visitors"}, []string{View, Create, Edit})...)},
		{Name: "Field worker", Visibility: "assigned",
			Permissions: append(append(pick([]string{"activities", "observations", "harvest", "attendance"}, []string{View, Create}),
				"activities.edit"), // tick own tasks done; visibility=assigned limits it to their rows
				append(pick([]string{"catalog", "structure", "plants", "crops", "knowledge", "weather"}, []string{View}),
					pick([]string{"livestock"}, []string{View, Create})...)...)},
		{Name: "Accountant", SeeMoney: true, Visibility: "all",
			Permissions: append(pick(moneyMods, nil), pick([]string{"people", "stock", "trips", "catalog", "reports", "documents", "alerts", "livestock"}, []string{View, Export})...)},
		{Name: "Storekeeper", Visibility: "all",
			Permissions: append(pick([]string{"stock", "parties", "catalog", "trips"}, rw), append(pick([]string{"purchases", "harvest", "assets"}, []string{View, Create}), "market.view")...)},
		{Name: "Viewer", Visibility: "all", Permissions: pick(except(allMods, "members", "roles", "settings", "approvals"), []string{View})},
	}
}
