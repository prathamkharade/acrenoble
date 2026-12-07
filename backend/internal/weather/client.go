package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client is the weather provider. OWM is the real one; tests use a stub.
type Client interface {
	// Geocode returns the first match for a place query ("village, district, state, IN").
	Geocode(ctx context.Context, q string) (lat, lon float64, found bool, err error)
	// Daily returns today's and the coming days' forecast for a point.
	Daily(ctx context.Context, lat, lon float64) ([]Day, error)
}

// Day is one day of weather (forecast or observed estimate).
type Day struct {
	Date     string   `json:"date"` // YYYY-MM-DD, local to the point
	TMin     *float64 `json:"tmin"`
	TMax     *float64 `json:"tmax"`
	RainMM   *float64 `json:"rain_mm"`
	Pop      *float64 `json:"pop,omitempty"` // probability of precipitation 0..1
	RH       *float64 `json:"rh"`
	Wind     *float64 `json:"wind"`
	Clouds   *float64 `json:"clouds"`
	Pressure *float64 `json:"pressure"`
	DewPoint *float64 `json:"dew_point"`
	UVI      *float64 `json:"uvi"`
	Summary  string   `json:"summary,omitempty"`
	Icon     string   `json:"icon,omitempty"`
}

// OWM is OpenWeatherMap: Geocoding API + One Call 3.0 (daily, metric).
type OWM struct {
	key  string
	base string
	http *http.Client
}

// NewOWM returns nil when no key is configured (weather from the API is then off; manual
// entries and district points still work).
func NewOWM(key, base string) Client {
	if key == "" {
		return nil
	}
	return &OWM{key: key, base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 15 * time.Second}}
}

// Plan check results (CheckPlan).
const (
	PlanOK          = "ok"           // geocoding and One Call 3.0 both answer
	PlanNoOneCall   = "no_onecall"   // key works, but One Call 3.0 is not subscribed ("One Call by Call")
	PlanInvalidKey  = "invalid_key"  // the key is refused everywhere (wrong, or not active yet: new keys take ~1 h)
	PlanRateLimited = "rate_limited" // over the plan's calls per minute/day
	PlanUnreachable = "unreachable"  // network or OWM down
	PlanUnexpected  = "unexpected"   // any other answer
)

// CheckPlan makes one geocoding call (free on every plan) and one One Call 3.0 call (needs the paid-by-call
// subscription, 1,000 free calls a day) and says which the key can use. Two calls: run it at start, not per job.
func (o *OWM) CheckPlan(ctx context.Context) string {
	status := func(path string, q url.Values) int {
		q.Set("appid", o.key)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+path+"?"+q.Encode(), nil)
		if err != nil {
			return 0
		}
		resp, err := o.http.Do(req)
		if err != nil {
			return 0
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		return resp.StatusCode
	}
	geo := status("/geo/1.0/direct", url.Values{"q": {"London"}, "limit": {"1"}})
	switch geo {
	case 0:
		return PlanUnreachable
	case http.StatusUnauthorized:
		return PlanInvalidKey
	case http.StatusTooManyRequests:
		return PlanRateLimited
	case http.StatusOK:
	default:
		return PlanUnexpected
	}
	switch status("/data/3.0/onecall", url.Values{"lat": {"51.5"}, "lon": {"-0.1"}, "exclude": {"current,minutely,hourly,alerts"}, "units": {"metric"}}) {
	case http.StatusOK:
		return PlanOK
	case http.StatusUnauthorized:
		return PlanNoOneCall
	case http.StatusTooManyRequests:
		return PlanRateLimited
	case 0:
		return PlanUnreachable
	}
	return PlanUnexpected
}

func (o *OWM) get(ctx context.Context, path string, q url.Values, out any) error {
	q.Set("appid", o.key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return fmt.Errorf("openweathermap %s: request failed", path) // no URL: it carries the key
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("openweathermap %s: status %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (o *OWM) Geocode(ctx context.Context, q string) (float64, float64, bool, error) {
	var res []struct {
		Lat float64 `json:"lat"`
		Lon float64 `json:"lon"`
	}
	if err := o.get(ctx, "/geo/1.0/direct", url.Values{"q": {q}, "limit": {"1"}}, &res); err != nil {
		return 0, 0, false, err
	}
	if len(res) == 0 {
		return 0, 0, false, nil
	}
	return res[0].Lat, res[0].Lon, true, nil
}

func (o *OWM) Daily(ctx context.Context, lat, lon float64) ([]Day, error) {
	var res struct {
		Offset int `json:"timezone_offset"`
		Daily  []struct {
			DT   int64 `json:"dt"`
			Temp struct {
				Min, Max float64
			} `json:"temp"`
			Humidity  float64  `json:"humidity"`
			WindSpeed float64  `json:"wind_speed"`
			Clouds    float64  `json:"clouds"`
			Pressure  float64  `json:"pressure"`
			DewPoint  float64  `json:"dew_point"`
			UVI       float64  `json:"uvi"`
			Pop       float64  `json:"pop"`
			Rain      *float64 `json:"rain"`
			Summary   string   `json:"summary"`
			Weather   []struct {
				Icon string `json:"icon"`
			} `json:"weather"`
		} `json:"daily"`
	}
	q := url.Values{"lat": {strconv.FormatFloat(lat, 'f', 1, 64)}, "lon": {strconv.FormatFloat(lon, 'f', 1, 64)},
		"exclude": {"current,minutely,hourly,alerts"}, "units": {"metric"}}
	if err := o.get(ctx, "/data/3.0/onecall", q, &res); err != nil {
		return nil, err
	}
	out := make([]Day, 0, len(res.Daily))
	for _, d := range res.Daily {
		d := d
		rain := 0.0
		if d.Rain != nil {
			rain = *d.Rain
		}
		day := Day{Date: time.Unix(d.DT+int64(res.Offset), 0).UTC().Format("2006-01-02"), TMin: &d.Temp.Min, TMax: &d.Temp.Max,
			RainMM: &rain, Pop: &d.Pop, RH: &d.Humidity, Wind: &d.WindSpeed, Clouds: &d.Clouds, Pressure: &d.Pressure,
			DewPoint: &d.DewPoint, UVI: &d.UVI, Summary: d.Summary}
		if len(d.Weather) > 0 {
			day.Icon = d.Weather[0].Icon
		}
		out = append(out, day)
	}
	return out, nil
}
