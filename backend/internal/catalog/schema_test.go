package catalog

import "testing"

func TestValidateAttrs(t *testing.T) {
	cases := []struct {
		kind  string
		attrs map[string]any
		field string // "" = valid
	}{
		{"fertilizer", map[string]any{"n": 46.0, "p": 0.0, "k": 0.0}, ""},
		{"fertilizer", map[string]any{"n": 60.0, "p": 46.0, "k": 0.0}, "attrs.n"},
		{"pesticide", map[string]any{"phi_days": 3.5}, "attrs.phi_days"},
		{"pesticide", map[string]any{"dose_min": 2.0, "dose_max": 1.0}, "attrs.dose_max"},
		{"pesticide", map[string]any{"colour": "red"}, "attrs.colour"},
		{"crop", map[string]any{"perennial": "yes"}, "attrs.perennial"},
		{"seed", map[string]any{"crop_id": "not-a-uuid"}, "attrs.crop_id"},
		{"spaceship", map[string]any{}, "kind"},
	}
	for _, c := range cases {
		errs := validateAttrs(c.kind, c.attrs)
		if c.field == "" && len(errs) > 0 {
			t.Errorf("%s %v: unexpected %v", c.kind, c.attrs, errs)
		}
		if c.field != "" && errs[c.field] == "" {
			t.Errorf("%s %v: want error on %s, got %v", c.kind, c.attrs, c.field, errs)
		}
	}
}
