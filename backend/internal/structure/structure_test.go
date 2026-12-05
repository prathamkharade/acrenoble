package structure

import "testing"

func TestPlantCodes(t *testing.T) {
	p := CodePrefix("B1", "North", "", "Mango field 2", "p-3", "")
	if p != "B1-MANGOF-P3" {
		t.Fatalf("prefix %q", p)
	}
	if got := PlantCode("B1-F2-P3", 5, 12, 40, false); got != "B1-F2-P3-R05-012" {
		t.Fatalf("ltr %q", got)
	}
	if got := PlantCode("X", 2, 1, 40, true); got != "X-R02-040" {
		t.Fatalf("snake even row %q", got)
	}
	if got := PlantCode("X", 3, 1, 40, true); got != "X-R03-001" {
		t.Fatalf("snake odd row %q", got)
	}
}

func TestScopeWhereOwnerUnrestricted(t *testing.T) {
	if sql, args := scopeWhere(nil, "plots", true, 1); sql != "TRUE" || args != nil {
		t.Fatalf("%q %v", sql, args)
	}
}
