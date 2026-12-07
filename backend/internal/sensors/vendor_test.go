package sensors

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExtract(t *testing.T) {
	body := []byte(`{"data":[{"p":"3.25","on":true,"e":12}],"t":1765000000123,"iso":"2025-12-06T10:00:00Z","x":"n/a"}`)
	v, ts, err := Extract(body, map[string]string{"power": "data.0.p", "state": "data.0.on", "energy": "data.0.e", "bad": "x", "missing": "data.3.p"}, "t")
	require.NoError(t, err)
	require.Equal(t, map[string]float64{"power": 3.25, "state": 1, "energy": 12}, v)
	require.Equal(t, int64(1765000000123), ts.UnixMilli())
	_, ts, _ = Extract(body, map[string]string{"power": "data.0.p"}, "iso")
	require.Equal(t, time.Date(2025, 12, 6, 10, 0, 0, 0, time.UTC), ts.UTC())
	_, ts, _ = Extract([]byte(`{"a":1,"s":1765000000}`), map[string]string{"a": "a"}, "s")
	require.Equal(t, int64(1765000000), ts.Unix())
	_, _, err = Extract([]byte(`{"a":"x"}`), map[string]string{"a": "a"}, "")
	require.Error(t, err)
	_, _, err = Extract([]byte(`<html>`), map[string]string{"a": "a"}, "")
	require.Error(t, err)
}

func TestVendorClientRefusesPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	_, err := vendorClient(false).Get(srv.URL) // 127.0.0.1
	require.Error(t, err)
	require.Contains(t, err.Error(), "address not allowed")
	resp, err := vendorClient(true).Get(srv.URL)
	require.NoError(t, err)
	resp.Body.Close()
}
