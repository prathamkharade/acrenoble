package decode

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// Command is one downlink an actuator model accepts (sensor_models.commands, M10b).
type Command struct {
	Key        string   `json:"key"`
	Label      string   `json:"label,omitempty"`
	FPort      int      `json:"fport"`
	PayloadHex string   `json:"payload_hex"`
	Duration   bool     `json:"duration,omitempty"` // 2 big-endian bytes of minutes are appended; the device switches off after them
	Safe       bool     `json:"safe,omitempty"`     // stop/close: never blocked by an interlock, used by stop interlocks
	State      *float64 `json:"state,omitempty"`    // the state metric's value once the command is done
	StateKey   string   `json:"state_key,omitempty"`
}

// MaxMinutes caps how long an on-command may run before the device switches itself off.
const MaxMinutes = 720

// Payload builds the downlink bytes (minutes only for Duration commands).
func (c Command) Payload(minutes int) ([]byte, error) {
	p, err := hex.DecodeString(c.PayloadHex)
	if err != nil {
		return nil, err
	}
	if c.Duration {
		p = binary.BigEndian.AppendUint16(p, uint16(minutes))
	}
	return p, nil
}

// ValidateCommands checks a model's commands against its metrics.
func ValidateCommands(cmds []Command, metrics []Metric) map[string]string {
	f := map[string]string{}
	if len(cmds) > 8 {
		f["commands"] = "invalid"
		return f
	}
	keys := map[string]bool{}
	for _, m := range metrics {
		keys[m.Key] = true
	}
	seen := map[string]bool{}
	for i, c := range cmds {
		k := fmt.Sprintf("commands.%d", i)
		p, err := hex.DecodeString(c.PayloadHex)
		switch {
		case !keyRe.MatchString(c.Key) || seen[c.Key]:
			f[k+".key"] = "invalid"
		case len([]rune(c.Label)) > 60:
			f[k+".label"] = "invalid"
		case c.FPort < 1 || c.FPort > 223:
			f[k+".fport"] = "invalid"
		case err != nil || len(p) == 0 || len(p) > 48:
			f[k+".payload_hex"] = "invalid"
		case c.Safe && c.Duration:
			f[k+".safe"] = "invalid"
		case (c.State == nil) != (c.StateKey == ""), c.StateKey != "" && !keys[c.StateKey]:
			f[k+".state_key"] = "invalid"
		}
		seen[c.Key] = true
	}
	return f
}

// Find returns the command with key k.
func Find(cmds []Command, k string) (Command, bool) {
	for _, c := range cmds {
		if c.Key == k {
			return c, true
		}
	}
	return Command{}, false
}
