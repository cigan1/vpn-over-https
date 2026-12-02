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
	"strconv"
	"strings"
)

// ParseTransfer parses `wg show <iface> transfer`, which prints two byte counts
// separated by whitespace: received then sent.
func ParseTransfer(out string) (rx, tx uint64, err error) {
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) < 2 {
		return 0, 0, fmt.Errorf("wgstat: expected two byte counts, got %q", strings.TrimSpace(out))
	}
	if rx, err = strconv.ParseUint(fields[0], 10, 64); err != nil {
		return 0, 0, fmt.Errorf("wgstat: received count %q: %w", fields[0], err)
	}
	if tx, err = strconv.ParseUint(fields[1], 10, 64); err != nil {
		return 0, 0, fmt.Errorf("wgstat: sent count %q: %w", fields[1], err)
	}
	return rx, tx, nil
}

// ParseHandshake parses `wg show <iface> latest-handshakes`, which prints a Unix
// timestamp per peer. Zero means a handshake has never completed.
func ParseHandshake(out string) (int64, error) {
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) == 0 {
		return 0, fmt.Errorf("wgstat: no handshake timestamp in %q", out)
	}
	v, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("wgstat: handshake timestamp %q: %w", fields[0], err)
	}
	return v, nil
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
	return uint64(value * float64(mult)), nil
}
