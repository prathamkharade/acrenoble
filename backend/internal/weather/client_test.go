package weather

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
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
	require.Nil(t, NewOWM("", srv.URL), "no key → API off")
}

func TestOWMCheckPlan(t *testing.T) {
	for name, tc := range map[string]struct {
		geo, one int
		want     string
	}{
		"ok":          {200, 200, PlanOK},
		"no one call": {200, 401, PlanNoOneCall},
		"bad key":     {401, 401, PlanInvalidKey},
		"limited":     {429, 200, PlanRateLimited},
		"other":       {500, 200, PlanUnexpected},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "k", r.URL.Query().Get("appid"))
			if r.URL.Path == "/geo/1.0/direct" {
				w.WriteHeader(tc.geo)
			} else {
				w.WriteHeader(tc.one)
			}
			_, _ = w.Write([]byte(`[]`))
		}))
		got := NewOWM("k", srv.URL).(*OWM).CheckPlan(context.Background())
		srv.Close()
		require.Equal(t, tc.want, got, name)
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	require.Equal(t, PlanUnreachable, NewOWM("k", srv.URL).(*OWM).CheckPlan(context.Background()))
}

// TestOWMLive calls the real API only when a key is given (OPENWEATHER_API_KEY=… go test -run Live ./internal/weather).
func TestOWMLive(t *testing.T) {
	key := os.Getenv("OPENWEATHER_API_KEY")
	if key == "" {
		t.Skip("no OPENWEATHER_API_KEY: live OpenWeatherMap call skipped")
	}
	c := NewOWM(key, "https://api.openweathermap.org").(*OWM)
	plan := c.CheckPlan(context.Background())
	t.Logf("plan check: %s", plan)
	require.Contains(t, []string{PlanOK, PlanNoOneCall}, plan)
	lat, lon, ok, err := c.Geocode(context.Background(), "Pune, IN")
	require.NoError(t, err)
	require.True(t, ok)
	if plan == PlanOK {
		days, err := c.Daily(context.Background(), lat, lon)
		require.NoError(t, err)
		require.NotEmpty(t, days)
	}
}
