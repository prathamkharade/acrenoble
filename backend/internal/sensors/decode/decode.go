// Package decode turns a sensor uplink into named values, using a model's metric spec (sensor_models.metrics).
// Decoders are small Go funcs registered by name; a model names one. The same spec drives Encode, which the
// simulator (cmd/simulate) uses, so every model in the catalogue can be simulated without extra code.
// Pure: no database, no HTTP.
package decode

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"regexp"

	"app/internal/platform/meterkind"
)

// Metric is one value a model reports. Kind is a meter kind, or "battery" (device health, no meter).
type Metric struct {
	Key        string   `json:"key"`
	Kind       string   `json:"kind"`
	Unit       string   `json:"unit"`
	Label      string   `json:"label,omitempty"`
	Cumulative *bool    `json:"cumulative,omitempty"` // nil = the kind's default
	Bytes      int      `json:"bytes,omitempty"`      // fixed decoder: 1, 2 or 4
	Signed     bool     `json:"signed,omitempty"`
	Scale      float64  `json:"scale,omitempty"` // value = raw × scale (0 = 1)
	Min        float64  `json:"min"`             // physical range: values outside are rejected as sensor errors
	Max        float64  `json:"max"`
	AlertMin   *float64 `json:"alert_min,omitempty"` // default alert bounds for new meters
	AlertMax   *float64 `json:"alert_max,omitempty"`
}

const Battery = "battery"

func (m Metric) scale() float64 {
	if m.Scale == 0 {
		return 1
	}
	return m.Scale
}

// IsCumulative resolves the metric's counter flag.
func (m Metric) IsCumulative() bool {
	if m.Cumulative != nil {
		return *m.Cumulative
	}
	return meterkind.Kinds[m.Kind].Cumulative
}

// Decoder turns a raw payload into values by metric key.
type Decoder interface {
	Decode(metrics []Metric, payload []byte) (map[string]float64, error)
	Encode(metrics []Metric, values map[string]float64) ([]byte, error)
	Binary() bool // false: the model sends JSON values only
}

var registry = map[string]Decoder{"fixed": fixed{}, "json": jsonOnly{}}

// Get returns a registered decoder.
func Get(name string) (Decoder, bool) { d, ok := registry[name]; return d, ok }

// Names lists the registered decoders.
func Names() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	return out
}

var keyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

// Validate checks a model's spec: unique keys, known kinds, sizes the decoder supports, sane ranges.
func Validate(decoder string, metrics []Metric) map[string]string {
	f := map[string]string{}
	d, ok := registry[decoder]
	if !ok {
		f["decoder"] = "invalid"
	}
	if len(metrics) == 0 || len(metrics) > 16 {
		f["metrics"] = "invalid"
		return f
	}
	seen := map[string]bool{}
	for i, m := range metrics {
		k := fmt.Sprintf("metrics.%d", i)
		switch {
		case !keyRe.MatchString(m.Key) || seen[m.Key]:
			f[k+".key"] = "invalid"
		case m.Kind != Battery && meterkind.Module(m.Kind) == "":
			f[k+".kind"] = "invalid"
		case m.Kind == Battery && m.Key != Battery:
			f[k+".key"] = "invalid"
		case len(m.Unit) == 0 || len([]rune(m.Unit)) > 20 || len([]rune(m.Label)) > 60:
			f[k+".unit"] = "invalid"
		case !(m.Min < m.Max) || m.Scale < 0:
			f[k+".max"] = "invalid"
		case ok && d.Binary() && m.Bytes != 1 && m.Bytes != 2 && m.Bytes != 4:
			f[k+".bytes"] = "invalid"
		case m.AlertMin != nil && m.AlertMax != nil && *m.AlertMin >= *m.AlertMax:
			f[k+".alert_max"] = "invalid"
		}
		seen[m.Key] = true
	}
	return f
}

// InRange: finite and inside the metric's physical range.
func InRange(m Metric, v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= m.Min && v <= m.Max
}

// ---------------------------------------------------------------- fixed

// fixed: big-endian integers in metric order, value = raw × scale. A payload shorter than the spec is an error;
// trailing bytes are ignored (firmware may append fields a newer spec will name).
type fixed struct{}

func (fixed) Binary() bool { return true }

func (fixed) Decode(metrics []Metric, p []byte) (map[string]float64, error) {
	out := map[string]float64{}
	off := 0
	for _, m := range metrics {
		if off+m.Bytes > len(p) {
			return nil, errors.New("payload too short")
		}
		b := p[off : off+m.Bytes]
		off += m.Bytes
		var raw float64
		switch m.Bytes {
		case 1:
			if m.Signed {
				raw = float64(int8(b[0]))
			} else {
				raw = float64(b[0])
			}
		case 2:
			u := binary.BigEndian.Uint16(b)
			if m.Signed {
				raw = float64(int16(u))
			} else {
				raw = float64(u)
			}
		case 4:
			u := binary.BigEndian.Uint32(b)
			if m.Signed {
				raw = float64(int32(u))
			} else {
				raw = float64(u)
			}
		default:
			return nil, errors.New("bad metric size")
		}
		out[m.Key] = round(raw*m.scale(), m.scale())
	}
	return out, nil
}

func (fixed) Encode(metrics []Metric, values map[string]float64) ([]byte, error) {
	var out []byte
	for _, m := range metrics {
		v, ok := values[m.Key]
		if !ok {
			return nil, fmt.Errorf("missing value %q", m.Key)
		}
		raw := math.Round(v / m.scale())
		lo, hi := 0.0, math.Pow(2, float64(8*m.Bytes))-1
		if m.Signed {
			lo, hi = -math.Pow(2, float64(8*m.Bytes-1)), math.Pow(2, float64(8*m.Bytes-1))-1
		}
		if raw < lo || raw > hi {
			return nil, fmt.Errorf("%s out of range", m.Key)
		}
		switch m.Bytes {
		case 1:
			out = append(out, byte(int64(raw)))
		case 2:
			out = binary.BigEndian.AppendUint16(out, uint16(int64(raw)))
		case 4:
			out = binary.BigEndian.AppendUint32(out, uint32(int64(raw)))
		default:
			return nil, errors.New("bad metric size")
		}
	}
	return out, nil
}

// round drops float noise from raw × scale (0.1 × 234 = 23.400000000000002).
func round(v, scale float64) float64 {
	d := math.Max(0, math.Ceil(-math.Log10(scale)))
	p := math.Pow(10, d)
	return math.Round(v*p) / p
}

// ---------------------------------------------------------------- json only

type jsonOnly struct{}

func (jsonOnly) Binary() bool { return false }
func (jsonOnly) Decode([]Metric, []byte) (map[string]float64, error) {
	return nil, errors.New("this model sends values, not a payload")
}
func (jsonOnly) Encode([]Metric, map[string]float64) ([]byte, error) {
	return nil, errors.New("this model sends values, not a payload")
}
