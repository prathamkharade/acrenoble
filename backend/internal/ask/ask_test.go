package ask

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildPath(t *testing.T) {
	p, err := BuildPath("stock_items", []byte(`{"low_stock":"true","sneaky":"1","q":"urea"}`))
	require.NoError(t, err)
	require.Equal(t, "/items?limit=50&low_stock=true&q=urea", p, "unknown keys dropped, default limit")
	p, err = BuildPath("insights_batch", []byte(`{"id":"0191f0a0-0000-7000-8000-000000000001"}`))
	require.NoError(t, err)
	require.Equal(t, "/insights/batches/0191f0a0-0000-7000-8000-000000000001", p)
	_, err = BuildPath("insights_batch", []byte(`{"id":"../../org/members"}`))
	require.Error(t, err, "ids cannot walk to other endpoints")
	_, err = BuildPath("people", nil)
	require.Error(t, err)
	p, err = BuildPath("today", nil)
	require.NoError(t, err)
	require.Equal(t, "/today", p)
	for _, tl := range tools {
		require.NotContains(t, []string{"/people", "/org/members", "/attendance", "/worker-ledger", "/parties", "/sales", "/me"}, tl.path)
	}
}
