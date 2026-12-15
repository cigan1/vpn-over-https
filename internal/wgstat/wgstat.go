// Package wgstat parses WireGuard status output.
//
// It exists because reading the pretty output was wrong twice. `wg show` prints
// "31.22 MiB received", not "received: 31184", so a regex looking for the
// latter reports zero traffic on a perfectly healthy tunnel and the client
// tears down a working connection. Prefer the machine-readable subcommands
// (`wg show <if> transfer`), and parse the human form only as a fallback.
package wgstat

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ParseTransfer parses `wg show <iface> transfer`.
//
// Each line is "<peer-public-key>\t<rx-bytes>\t<tx-bytes>", not a bare pair:
// the key prefix is what made the first version fail on a live tunnel. A bare
// "<rx>\t<tx>" pair is also accepted, and multiple peers are summed.
func ParseTransfer(out string) (rx, tx uint64, err error) {
	lines := 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		var r, s string
		switch len(f) {
		case 3: // key, rx, tx
			r, s = f[1], f[2]
		case 2: // rx, tx
			r, s = f[0], f[1]
		default:
			return 0, 0, fmt.Errorf("wgstat: unexpected transfer line %q", line)
		}
		rv, err := strconv.ParseUint(r, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("wgstat: received count %q: %w", r, err)
		}
		sv, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("wgstat: sent count %q: %w", s, err)
		}
		rx += rv
		tx += sv
		lines++
	}
	if lines == 0 {
		return 0, 0, fmt.Errorf("wgstat: no transfer data in %q", strings.TrimSpace(out))
	}
	return rx, tx, nil
}

// ParseHandshake takes the newest timestamp in `wg show <iface> latest-handshakes`.
// The optional first column is a peer key, which can itself contain digits.
func ParseHandshake(out string) (int64, error) {
	var latest int64 = -1
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		ts, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		if err != nil || ts < 0 || len(fields) > 2 {
			return 0, fmt.Errorf("wgstat: invalid handshake timestamp")
		}
		latest = max(latest, ts)
	}
	if latest < 0 {
		return 0, fmt.Errorf("wgstat: no handshake timestamp")
	}
	return latest, nil
}

// ParseHumanTransfer parses the `transfer: 31.22 MiB received, 6.79 MiB sent`
// line as a fallback for when only the pretty output is available.
func ParseHumanTransfer(out string) (rx, tx uint64, err error) {
	const marker = "transfer:"
	i := strings.Index(out, marker)
	if i < 0 {
		return 0, 0, fmt.Errorf("wgstat: no transfer line in %q", out)
	}
	rest := out[i+len(marker):]
	received, sent, ok := strings.Cut(rest, ",")
	if !ok {
		return 0, 0, fmt.Errorf("wgstat: unexpected transfer line %q", rest)
	}
	if rx, err = parseHumanBytes(received); err != nil {
		return 0, 0, err
	}
	if tx, err = parseHumanBytes(sent); err != nil {
		return 0, 0, err
	}
	return rx, tx, nil
}

// parseHumanBytes turns "31.22 MiB received" into bytes.
func parseHumanBytes(s string) (uint64, error) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, fmt.Errorf("wgstat: empty byte count in %q", s)
	}
	value, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0, fmt.Errorf("wgstat: byte count %q: %w", f[0], err)
	}
	// ParseFloat accepts NaN, Inf and negatives, and uint64() of those, or of
	// anything past 2^64, is an arbitrary count. +Inf fails the overflow check.
	if math.IsNaN(value) || value < 0 {
		return 0, fmt.Errorf("wgstat: byte count %q is not a non-negative number", f[0])
	}
	unit := "B"
	for _, cand := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if strings.Contains(s, cand) {
			unit = cand
		}
	}
	mult := map[string]uint64{
		"B": 1, "KiB": 1024, "MiB": 1024 * 1024, "GiB": 1024 * 1024 * 1024,
		"TiB": 1024 * 1024 * 1024 * 1024,
	}[unit]
	bytes := value * float64(mult)
	if bytes >= math.MaxUint64 {
		return 0, fmt.Errorf("wgstat: byte count %q %s overflows", f[0], unit)
	}
	return uint64(bytes), nil
}
