// Package status builds the snapshot the macOS menu bar widget renders.
//
// The app never shells out: a root LaunchDaemon runs `vpnctl status --json`
// every few seconds and writes an atomic snapshot the app reads. That keeps
// `wg show` (which needs root) out of the UI process and makes the widget
// cheap to render.
package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// State is the coarse health of the tunnel.
type State string

const (
	Connected State = "connected"
	Degraded  State = "degraded"
	Down      State = "down"
)

// HandshakeStaleAfter is how old a handshake may be before the tunnel is
// reported as degraded rather than connected. WireGuard rekeys about every
// two minutes, so anything older means traffic is not flowing.
const HandshakeStaleAfter = 3 * time.Minute

// Protection is what the client believes is enforced right now.
type Protection struct {
	KillSwitch    bool `json:"kill_switch"`
	IPv6Blocked   bool `json:"ipv6_blocked"`
	DNSOverridden bool `json:"dns_overridden"`
}

// Snapshot is the document the widget reads.
type Snapshot struct {
	Schema      string `json:"schema"`
	GeneratedAt string `json:"generated_at"`

	State         State  `json:"state"`
	Endpoint      string `json:"endpoint"`
	Interface     string `json:"interface"`
	UptimeSeconds int64  `json:"uptime_seconds"`

	HandshakeAgeSeconds int64  `json:"handshake_age_seconds"`
	RxBytes             uint64 `json:"rx_bytes"`
	TxBytes             uint64 `json:"tx_bytes"`
	RxRateBps           uint64 `json:"rx_rate_bps"`
	TxRateBps           uint64 `json:"tx_rate_bps"`

	EgressIP        string `json:"egress_ip"`
	EgressExpected  string `json:"egress_expected"`
	EgressOK        bool   `json:"egress_ok"`
	EgressCheckedAt string `json:"egress_checked_at"`

	LatencyMs         int64 `json:"latency_ms"`
	EndpointLatencyMs int64 `json:"endpoint_latency_ms"`

	Protection Protection `json:"protection"`
	LastError  string     `json:"last_error"`
}

// Inputs is everything Derive needs. It is intentionally plain data so the
// state rules can be tested without a live tunnel.
type Inputs struct {
	Now time.Time

	Endpoint  string
	Interface string
	Handshake time.Time // zero means never
	RxBytes   uint64
	TxBytes   uint64

	Previous    *Sample
	ConnectedAt time.Time // zero means not tracked

	EgressIP       string
	EgressExpected string
	EgressChecked  time.Time
	EgressFailed   bool

	LatencyMs         int64
	EndpointLatencyMs int64

	Protection Protection
	LastError  string
}

// Sample is the previous observation, used to compute rates.
type Sample struct {
	At      time.Time `json:"at"`
	RxBytes uint64    `json:"rx_bytes"`
	TxBytes uint64    `json:"tx_bytes"`
}

// Derive produces a snapshot from observed inputs.
func Derive(in Inputs) Snapshot {
	s := Snapshot{
		Schema:            "vpn-status/v1",
		GeneratedAt:       in.Now.UTC().Format(time.RFC3339),
		Endpoint:          in.Endpoint,
		Interface:         in.Interface,
		RxBytes:           in.RxBytes,
		TxBytes:           in.TxBytes,
		EgressIP:          in.EgressIP,
		EgressExpected:    in.EgressExpected,
		EgressOK:          in.EgressIP != "" && in.EgressIP == in.EgressExpected,
		LatencyMs:         in.LatencyMs,
		EndpointLatencyMs: in.EndpointLatencyMs,
		Protection:        in.Protection,
		LastError:         in.LastError,
	}

	if in.EgressChecked.IsZero() == false {
		s.EgressCheckedAt = in.EgressChecked.UTC().Format(time.RFC3339)
	}

	if in.Interface != "" && !in.Handshake.IsZero() {
		s.HandshakeAgeSeconds = int64(in.Now.Sub(in.Handshake).Seconds())
		if s.HandshakeAgeSeconds < 0 {
			s.HandshakeAgeSeconds = 0
		}
	}

	if !in.ConnectedAt.IsZero() {
		s.UptimeSeconds = int64(in.Now.Sub(in.ConnectedAt).Seconds())
		if s.UptimeSeconds < 0 {
			s.UptimeSeconds = 0
		}
	}

	// Rates need two observations; a single sample yields zero rather than a
	// spike computed against process start.
	if in.Previous != nil {
		if elapsed := in.Now.Sub(in.Previous.At).Seconds(); elapsed > 0 {
			if in.RxBytes >= in.Previous.RxBytes {
				s.RxRateBps = uint64(float64(in.RxBytes-in.Previous.RxBytes) * 8 / elapsed)
			}
			if in.TxBytes >= in.Previous.TxBytes {
				s.TxRateBps = uint64(float64(in.TxBytes-in.Previous.TxBytes) * 8 / elapsed)
			}
		}
	}

	// Strongest evidence wins. A matched egress address proves traffic is
	// leaving through the gateway even when `wg show` is unavailable, which is
	// the normal case for an unprivileged read. Reporting "down" there would be
	// a false negative, and a status widget that lies is worse than none.
	switch {
	case s.EgressOK:
		s.State = Connected
	case in.Interface == "":
		s.State = Down
	case in.EgressFailed || in.Handshake.IsZero():
		s.State = Degraded
	case in.Now.Sub(in.Handshake) > HandshakeStaleAfter:
		s.State = Degraded
	default:
		s.State = Connected
	}
	return s
}

// WriteAtomically writes the snapshot so a reader never sees a partial file.
func WriteAtomically(path string, s Snapshot) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Config is what the client knows about its own deployment. It lives beside the
// snapshot so the widget, the CLI and the scripts all read one source instead
// of hardcoding somebody's domain into the binary.
type Config struct {
	Endpoint       string `json:"endpoint"`
	ExpectedEgress string `json:"expected_egress"`
}

// ConfigPath is the deployment config inside a state directory.
func ConfigPath(stateDir string) string { return filepath.Join(stateDir, "config.json") }

// The bundled probe uses its own cache directory. On existing installs the
// only deployment identity is in the Mac client's key=value file.
func LoadConfig(stateDir string) Config {
	var c Config
	b, err := os.ReadFile(ConfigPath(stateDir))
	if os.IsNotExist(err) {
		home, err := os.UserHomeDir()
		if err != nil || filepath.Clean(stateDir) != filepath.Join(home, "Library", "Application Support", "VPNWidget") {
			return c
		}
		data, err := os.ReadFile(filepath.Join(home, ".vpn-over-https", "config"))
		if err != nil {
			return c
		}
		for _, line := range strings.Split(string(data), "\n") {
			key, value, _ := strings.Cut(line, "=")
			switch key {
			case "ENDPOINT_DOMAIN":
				c.Endpoint = strings.TrimSpace(value)
			case "EXPECTED_IP":
				c.ExpectedEgress = strings.TrimSpace(value)
			}
		}
		return c
	}
	if err != nil {
		return c
	}
	_ = json.Unmarshal(b, &c)
	return c
}

// SaveConfig writes the deployment config atomically.
func SaveConfig(stateDir string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	tmp := ConfigPath(stateDir) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, ConfigPath(stateDir))
}
