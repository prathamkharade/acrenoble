package perm

import (
	"testing"

	"github.com/google/uuid"
)

func TestTemplatesUseKnownCodes(t *testing.T) {
	seen := map[string]bool{}
	for _, tpl := range Templates() {
		if seen[tpl.Name] {
			t.Fatalf("duplicate template %q", tpl.Name)
		}
		seen[tpl.Name] = true
		for _, c := range tpl.Permissions {
			if !Known(c) {
				t.Fatalf("template %q has unknown code %q", tpl.Name, c)
			}
		}
	}
	if !seen["Owner"] || !seen["Viewer"] {
		t.Fatal("Owner and Viewer templates are required")
	}
}

func TestCan(t *testing.T) {
	a := &Access{perms: map[string]bool{"crops.view": true}}
	if !a.Can("crops.view") || a.Can("crops.edit") {
		t.Fatal("member permissions wrong")
	}
	if !(&Access{IsOwner: true}).Can("expenses.view") {
		t.Fatal("owner must hold every code")
	}
	var nilA *Access
	if nilA.Can("crops.view") {
		t.Fatal("nil access must deny")
	}
}

func TestScopeSQL(t *testing.T) {
	f := uuid.New()
	sql, args := ScopeSQL(&Access{}, ScopeCols{Farm: "farm_id"}, 3)
	if sql != "" || args != nil {
		t.Fatal("unscoped member must not be restricted")
	}
	a := &Access{Scope: &Scope{Farms: []uuid.UUID{f}, Fields: []uuid.UUID{f}}}
	sql, args = ScopeSQL(a, ScopeCols{Farm: "farm_id", Field: "field_id"}, 3)
	if sql != "(farm_id = ANY($3) OR field_id = ANY($4))" || len(args) != 2 {
		t.Fatalf("got %q %v", sql, args)
	}
	sql, _ = ScopeSQL(a, ScopeCols{Block: "block_id"}, 1)
	if sql != "FALSE" {
		t.Fatalf("scope with no matching columns must hide everything, got %q", sql)
	}
}

func TestRequireUnknownPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	Require("money.view")
}
