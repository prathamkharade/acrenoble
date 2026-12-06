package weather

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOWMParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "k", r.URL.Query().Get("appid"))
		switch r.URL.Path {
		case "/geo/1.0/direct":
			_, _ = w.Write([]byte(`[{"name":"Alibag","lat":18.64,"lon":72.87}]`))
		case "/data/3.0/onecall":
			require.Equal(t, "18.6", r.URL.Query().Get("lat"))
			_, _ = w.Write([]byte(`{"timezone_offset":19800,"daily":[{"dt":1765000800,"temp":{"min":21.5,"max":33},"humidity":60,
				"wind_speed":3.1,"clouds":20,"pressure":1010,"dew_point":15,"uvi":7,"pop":0.4,"rain":2.5,"summary":"Light rain",
				"weather":[{"icon":"10d"}]},{"dt":1765087200,"temp":{"min":20,"max":32},"humidity":55}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := &OWM{key: "k", base: srv.URL, http: srv.Client()}
	lat, lon, ok, err := c.Geocode(context.Background(), "Alibag, IN")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 18.6, round1(lat))
	require.Equal(t, 72.9, round1(lon))
	days, err := c.Daily(context.Background(), lat, lon)
	require.NoError(t, err)
	require.Len(t, days, 2)
	require.Equal(t, "2025-12-06", days[0].Date)
	require.Equal(t, 2.5, *days[0].RainMM)
	require.Equal(t, "10d", days[0].Icon)
	require.Equal(t, 0.0, *days[1].RainMM, "no rain key = 0 mm")
	require.Nil(t, NewOWM(""), "no key → API off")
}
