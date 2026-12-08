// Command simulate posts fake readings for a registered device, for any sensor model in the catalogue: it asks
// the API for the device's model spec (GET /v1/ingest/device), makes plausible values inside each metric's range,
// encodes them with the model's decoder (raw payload, like a LoRaWAN uplink) or sends JSON values for value-only
// models, and posts them to POST /v1/ingest (internal/sensors/sim).
//
//	go run ./cmd/simulate -token dv_… [-url http://localhost:8080] [-n 1] [-every 0] [-ago 0] [-set moisture_15=9.5] [-json] [-dry] [-act]
//
// -ago moves the batch back in time (readings end that long before now), e.g. a cow collar's normal week before a
// heat spike (M12-B5):
//
//	go run ./cmd/simulate -token dv_… -n 200 -ago 3h            # baseline, 1 min apart, ending 3 hours ago
//	go run ./cmd/simulate -token dv_… -n 5 -set activity=900     # spike now → collar_heat alert
//
// -act (valve/pump controllers): first pulls queued commands (GET /v1/ingest/commands), acks them and reports
// the state they set.
//
// The device token is read from -token or the SIM_DEVICE_TOKEN environment variable. Dev/test tool: never
// point it at production with a real device's token.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"app/internal/sensors/sim"
)

type setFlag map[string]float64

func (s setFlag) String() string { return fmt.Sprint(map[string]float64(s)) }
func (s setFlag) Set(v string) error {
	k, x, ok := strings.Cut(v, "=")
	if !ok {
		return errors.New("want key=value")
	}
	f, err := strconv.ParseFloat(x, 64)
	if err != nil {
		return err
	}
	s[k] = f
	return nil
}

func main() {
	url := flag.String("url", "http://localhost:8080", "API base URL")
	token := flag.String("token", os.Getenv("SIM_DEVICE_TOKEN"), "device token (dv_…)")
	n := flag.Int("n", 1, "readings to send")
	every := flag.Duration("every", 0, "wait between readings (0: one batch, readings 1 min apart back from now)")
	asJSON := flag.Bool("json", false, "send JSON values even when the model has a binary decoder")
	act := flag.Bool("act", false, "valve/pump controllers: carry out queued commands first and report the new state")
	dry := flag.Bool("dry", false, "print the request instead of sending it")
	ago := flag.Duration("ago", 0, "end the batch this long before now (backfill a baseline)")
	set := setFlag{}
	flag.Var(set, "set", "fix a metric's value, e.g. -set moisture_15=9.5 (repeatable)")
	flag.Parse()
	if !strings.HasPrefix(*token, "dv_") {
		fmt.Fprintln(os.Stderr, "simulate: a device token (dv_…) is required: -token or SIM_DEVICE_TOKEN")
		os.Exit(2)
	}
	if *ago < 0 || *ago > 6*24*time.Hour || (*ago > 0 && *every > 0) {
		fmt.Fprintln(os.Stderr, "simulate: -ago must be 0..144h and cannot be used with -every")
		os.Exit(2)
	}
	now := func() time.Time { return time.Now().Add(-*ago) }
	_, err := sim.Run(client(strings.TrimRight(*url, "/"), *token), sim.Options{N: *n, Every: *every, JSON: *asJSON, Dry: *dry, Act: *act, Set: set, Out: os.Stdout, Now: now})
	if err != nil {
		fmt.Fprintln(os.Stderr, "simulate:", err)
		os.Exit(1)
	}
}

func client(base, token string) sim.Client {
	hc := &http.Client{Timeout: 30 * time.Second}
	return func(method, path string, body, out any) error {
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return err
			}
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, base+path, r)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode >= 300 {
			return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
		}
		if out == nil || len(b) == 0 {
			return nil
		}
		return json.Unmarshal(b, out)
	}
}
