// Package sim makes fake readings for any sensor model from its metric spec and posts them through the ingest
// API (raw payloads encoded with the model's decoder, or JSON values for value-only models). Used by
// cmd/simulate and the M10 e2e test, so every model in the catalogue can be simulated without extra code.
package sim

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"time"

	"app/internal/sensors/decode"
)

// Client sends one API request with the device token and decodes the JSON answer into out.
type Client func(method, path string, body, out any) error

type Spec struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Model struct {
		Code     string           `json:"code"`
		Decoder  string           `json:"decoder"`
		Metrics  []decode.Metric  `json:"metrics"`
		Commands []decode.Command `json:"commands"`
	} `json:"model"`
}

type Options struct {
	N     int                // readings to send (1..500)
	Every time.Duration      // 0: one batch, readings 1 min apart back from now; else one request per reading
	JSON  bool               // send JSON values even when the model has a binary decoder
	Dry   bool               // print requests instead of sending
	Set   map[string]float64 // fixed values by metric key
	Act   bool               // actuators: first pull queued commands, ack them and report their state (M10b)
	Out   io.Writer          // progress (nil: quiet)
	Now   func() time.Time
	Sleep func(time.Duration)
}

// Result sums the API's answers.
type Result struct {
	Spec       Spec
	Accepted   int
	Duplicates int
	Rejected   int
	Commands   []string // commands carried out (Act)
}

func (o *Options) printf(f string, a ...any) {
	if o.Out != nil {
		fmt.Fprintf(o.Out, f, a...)
	}
}

func Run(do Client, o Options) (Result, error) {
	var res Result
	if o.N < 1 || o.N > 500 {
		return res, errors.New("-n must be 1..500")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	sp := &res.Spec
	if err := do("GET", "/v1/ingest/device", nil, sp); err != nil {
		return res, err
	}
	dec, ok := decode.Get(sp.Model.Decoder)
	if !ok {
		return res, fmt.Errorf("unknown decoder %q", sp.Model.Decoder)
	}
	for k := range o.Set {
		if !hasKey(sp.Model.Metrics, k) {
			return res, fmt.Errorf("model %s has no metric %q", sp.Model.Code, k)
		}
	}
	o.printf("device %s (%s), model %s\n", sp.Name, sp.ID, sp.Model.Code)
	if o.Act && !o.Dry {
		set := map[string]float64{}
		for k, v := range o.Set {
			set[k] = v
		}
		o.Set = set
		var q struct {
			Items []struct {
				ID      string `json:"id"`
				Command string `json:"command"`
				Minutes *int   `json:"minutes"`
			} `json:"items"`
		}
		if err := do("GET", "/v1/ingest/commands", nil, &q); err != nil {
			return res, err
		}
		for _, x := range q.Items {
			c, ok := decode.Find(sp.Model.Commands, x.Command)
			if ok && c.State != nil {
				o.Set[c.StateKey] = *c.State
			}
			if err := do("POST", "/v1/ingest/commands/"+x.ID+"/ack", map[string]any{"ok": ok, "error": "unknown command"}, nil); err != nil {
				return res, err
			}
			res.Commands = append(res.Commands, x.Command)
			o.printf("command %s (%v min) → ack %v\n", x.Command, x.Minutes, ok)
		}
	}
	g := newGen(sp.Model.Metrics, o.Set)
	var batch []map[string]any
	flush := func() error {
		body := map[string]any{"readings": batch}
		batch = nil
		if o.Dry {
			o.printf("POST /v1/ingest %v\n", body)
			return nil
		}
		var r struct {
			Accepted   int   `json:"accepted"`
			Duplicates int   `json:"duplicates"`
			Rejected   []any `json:"rejected"`
		}
		if err := do("POST", "/v1/ingest", body, &r); err != nil {
			return err
		}
		res.Accepted += r.Accepted
		res.Duplicates += r.Duplicates
		res.Rejected += len(r.Rejected)
		o.printf("→ accepted %d, duplicates %d, rejected %v\n", r.Accepted, r.Duplicates, r.Rejected)
		return nil
	}
	now := o.Now().UTC().Truncate(time.Second)
	for i := 0; i < o.N; i++ {
		ts := now.Add(time.Duration(i-o.N+1) * time.Minute)
		if o.Every > 0 {
			ts = o.Now().UTC().Truncate(time.Second)
		}
		vals := g.next()
		item := map[string]any{"ts": ts.Format(time.RFC3339)}
		if dec.Binary() && !o.JSON {
			p, err := dec.Encode(sp.Model.Metrics, vals)
			if err != nil {
				return res, err
			}
			item["payload_hex"] = hex.EncodeToString(p)
		} else {
			item["values"] = vals
		}
		o.printf("  %s %v\n", ts.Format(time.RFC3339), vals)
		batch = append(batch, item)
		if o.Every > 0 {
			if err := flush(); err != nil {
				return res, err
			}
			if i < o.N-1 {
				o.Sleep(o.Every)
			}
		}
	}
	if len(batch) > 0 {
		return res, flush()
	}
	return res, nil
}

func hasKey(ms []decode.Metric, k string) bool {
	for _, m := range ms {
		if m.Key == k {
			return true
		}
	}
	return false
}

// gen walks each metric: levels drift around the middle of the range, counters only go up, battery drains slowly.
type gen struct {
	ms  []decode.Metric
	set map[string]float64
	cur map[string]float64
}

// healthy is the range a level wanders in: the physical range narrowed by the model's default alert bounds
// (so a plain run raises no alert; use Set to force one).
func healthy(m decode.Metric) (lo, hi float64) {
	lo, hi = m.Min, m.Max
	if m.AlertMin != nil && *m.AlertMin > lo {
		lo = *m.AlertMin
	}
	if m.AlertMax != nil && *m.AlertMax < hi {
		hi = *m.AlertMax
	}
	if lo >= hi {
		return m.Min, m.Max
	}
	return lo, hi
}

func newGen(ms []decode.Metric, set map[string]float64) *gen {
	g := &gen{ms: ms, set: set, cur: map[string]float64{}}
	for _, m := range ms {
		lo, hi := healthy(m)
		switch {
		case m.Kind == decode.Battery:
			g.cur[m.Key] = 90 + rand.Float64()*10
		case m.IsCumulative():
			g.cur[m.Key] = m.Min + (m.Max-m.Min)*rand.Float64()*1e-4
		case m.Max <= 1: // on/off sensors (door, smoke): normally off
			g.cur[m.Key] = m.Min
		default:
			g.cur[m.Key] = lo + (hi-lo)*(0.35+0.3*rand.Float64())
		}
	}
	return g
}

func (g *gen) next() map[string]float64 {
	out := map[string]float64{}
	for _, m := range g.ms {
		lo, hi := healthy(m)
		v := g.cur[m.Key]
		switch {
		case m.Kind == decode.Battery:
			v = math.Max(m.Min, v-0.01)
		case m.IsCumulative():
			v += (m.Max - m.Min) * 1e-6 * (1 + 4*rand.Float64())
		case m.Max <= 1:
		default:
			// drift inside the middle of the healthy range, so rounding never crosses a bound
			v += (hi - lo) * 0.01 * (rand.Float64() - 0.5)
			v = math.Min(hi-(hi-lo)*0.05, math.Max(lo+(hi-lo)*0.05, v))
		}
		v = math.Min(m.Max, math.Max(m.Min, v))
		g.cur[m.Key] = v
		if x, ok := g.set[m.Key]; ok {
			v = x
		}
		out[m.Key] = quant(v, m)
	}
	return out
}

// quant rounds to what the decoder can carry (raw integer × scale).
func quant(v float64, m decode.Metric) float64 {
	s := m.Scale
	if s == 0 {
		s = 1
	}
	if m.Bytes == 0 { // JSON-only models: 3 decimals
		return math.Round(v*1000) / 1000
	}
	r := math.Round(v/s) * s
	d := math.Max(0, math.Ceil(-math.Log10(s)))
	p := math.Pow(10, d)
	return math.Round(r*p) / p
}
