package decode

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func f(x float64) *float64 { return &x }

var soil = []Metric{
	{Key: "moisture_15", Kind: "soil_moisture", Unit: "%", Bytes: 2, Scale: 0.1, Min: 0, Max: 100, AlertMin: f(15)},
	{Key: "temp_15", Kind: "soil_temp", Unit: "°C", Bytes: 2, Signed: true, Scale: 0.1, Min: -20, Max: 80},
	{Key: "volume", Kind: "water_flow", Unit: "l", Bytes: 4, Min: 0, Max: 4e9},
	{Key: "battery", Kind: "battery", Unit: "%", Bytes: 1, Min: 0, Max: 100},
}

func TestFixedRoundTrip(t *testing.T) {
	d, ok := Get("fixed")
	require.True(t, ok)
	in := map[string]float64{"moisture_15": 23.4, "temp_15": -3.7, "volume": 123456, "battery": 87}
	p, err := d.Encode(soil, in)
	require.NoError(t, err)
	require.Len(t, p, 9)
	require.Equal(t, []byte{0x00, 0xEA}, p[:2]) // 234
	out, err := d.Decode(soil, append(p, 0xFF)) // trailing bytes ignored
	require.NoError(t, err)
	require.Equal(t, in, out)

	_, err = d.Decode(soil, p[:5])
	require.Error(t, err, "short payload")
	_, err = d.Encode(soil, map[string]float64{"moisture_15": 1})
	require.Error(t, err, "missing value")
	_, err = d.Encode(soil[3:], map[string]float64{"battery": 300})
	require.Error(t, err, "does not fit one byte")
}

func TestValidate(t *testing.T) {
	require.Empty(t, Validate("fixed", soil))
	require.NotEmpty(t, Validate("nope", soil))
	require.NotEmpty(t, Validate("fixed", nil))
	bad := append([]Metric{}, soil...)
	bad[1] = Metric{Key: "moisture_15", Kind: "soil_temp", Unit: "x", Bytes: 2, Min: 0, Max: 1}
	require.Contains(t, Validate("fixed", bad), "metrics.1.key", "duplicate key")
	require.Contains(t, Validate("fixed", []Metric{{Key: "x", Kind: "lava", Unit: "u", Bytes: 1, Max: 1}}), "metrics.0.kind")
	require.Contains(t, Validate("fixed", []Metric{{Key: "x", Kind: "rain", Unit: "u", Bytes: 3, Max: 1}}), "metrics.0.bytes")
	require.Empty(t, Validate("json", []Metric{{Key: "x", Kind: "solar", Unit: "kWh", Max: 1}}), "json needs no sizes")
	require.Contains(t, Validate("fixed", []Metric{{Key: "x", Kind: "rain", Unit: "u", Bytes: 1, Min: 5, Max: 1}}), "metrics.0.max")
}

func TestCumulativeAndRange(t *testing.T) {
	require.True(t, soil[2].IsCumulative(), "water_flow default")
	no := false
	require.False(t, Metric{Kind: "fuel", Cumulative: &no}.IsCumulative(), "explicit override (tank level)")
	require.True(t, InRange(soil[0], 100))
	require.False(t, InRange(soil[0], 6553.5), "0xFFFF sensor error")
}

func TestCommands(t *testing.T) {
	one := 1.0
	ms := []Metric{{Key: "state", Kind: "actuator", Unit: "on", Bytes: 1, Min: 0, Max: 1}}
	ok := []Command{{Key: "start", FPort: 10, PayloadHex: "01", Duration: true, State: &one, StateKey: "state"},
		{Key: "stop", FPort: 10, PayloadHex: "00", Safe: true}}
	if f := ValidateCommands(ok, ms); len(f) != 0 {
		t.Fatal(f)
	}
	p, err := ok[0].Payload(90)
	if err != nil || len(p) != 3 || p[0] != 1 || p[1] != 0 || p[2] != 90 {
		t.Fatalf("%x %v", p, err)
	}
	bad := []Command{{Key: "x", FPort: 0, PayloadHex: "01"}, {Key: "y", FPort: 1, PayloadHex: "zz"},
		{Key: "z", FPort: 1, PayloadHex: "01", State: &one, StateKey: "nope"}, {Key: "w", FPort: 1, PayloadHex: "01", Safe: true, Duration: true}}
	if f := ValidateCommands(bad, ms); len(f) != 4 {
		t.Fatal(f)
	}
}
