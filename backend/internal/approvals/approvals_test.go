package approvals

import (
	"testing"

	"github.com/google/uuid"

	"app/internal/platform/perm"
)

func TestCanDecide(t *testing.T) {
	me, boss, other, role := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	owner := &perm.Access{UserID: other, IsOwner: true}
	approver := perm.NewAccess(boss, role, []string{"approvals.approve"})
	cases := []struct {
		name string
		a    *perm.Access
		x    item
		want bool
	}{
		{"owner decides anything", owner, item{Status: "pending", RequestedBy: me}, true},
		{"not when decided", owner, item{Status: "approved", RequestedBy: me}, false},
		{"never your own", perm.NewAccess(me, role, []string{"approvals.approve"}), item{Status: "pending", RequestedBy: me}, false},
		{"reports_to", approver, item{Status: "pending", RequestedBy: me, reportsTo: &boss}, true},
		{"someone else's manager", approver, item{Status: "pending", RequestedBy: me, reportsTo: &other}, false},
		{"named user wins", approver, item{Status: "pending", RequestedBy: me, user: &other, reportsTo: &boss}, false},
		{"rule role", approver, item{Status: "pending", RequestedBy: me, role: &role}, true},
		{"no approver named", approver, item{Status: "pending", RequestedBy: me}, true},
		{"needs approvals.approve", perm.NewAccess(boss, role, nil), item{Status: "pending", RequestedBy: me, reportsTo: &boss}, false},
	}
	for _, c := range cases {
		if got := canDecide(c.a, &c.x); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
