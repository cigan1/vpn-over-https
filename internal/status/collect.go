package status

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cigan1/vpn-over-https/internal/leakguard"
	"github.com/cigan1/vpn-over-https/internal/wgstat"
)

// Collector gathers live values. Every field is best-effort: a widget that
// blanks out because one probe failed is worse than one that reports what it
// knows with a last_error.
type Collector struct {
	StateDir       string // holds previous.json and the connected-since mark
	Endpoint       string
	ExpectedEgress string
	WG             string
	EgressTTL      time.Duration
}

// Collect returns the current snapshot.
func (c *Collector) Collect(ctx context.Context) Snapshot {
	now := time.Now()
	cfg := LoadConfig(c.StateDir)
	if c.Endpoint == "" {
		c.Endpoint = cfg.Endpoint
	}
	if c.ExpectedEgress == "" {
		c.ExpectedEgress = cfg.ExpectedEgress
	}
	in := Inputs{Now: now, Endpoint: c.Endpoint, EgressExpected: c.ExpectedEgress}

	iface, rx, tx, handshake, err := c.readWireGuard(ctx)
	in.Interface, in.RxBytes, in.TxBytes, in.Handshake = iface, rx, tx, handshake
	if err != nil && iface == "" {
		in.LastError = err.Error()
	}

	m := c.readMarks()
	if m.Interface != iface || (m.Previous != nil && (rx < m.Previous.RxBytes || tx < m.Previous.TxBytes)) {
		// Verification and counters belong to the previous tunnel.
		m = marks{Interface: iface}
	}
	if iface != "" && m.ConnectedAt.IsZero() {
		m.ConnectedAt = now
	}
	in.Previous, in.ConnectedAt = m.Previous, m.ConnectedAt
	m.Previous = &Sample{At: now, RxBytes: rx, TxBytes: tx}
	if err := c.refreshEgress(ctx, now, &m); err != nil {
		in.LastError = "egress check failed: " + err.Error()
		in.EgressFailed = true
	}
	in.EgressIP, in.EgressChecked = m.EgressIP, m.EgressAt
	c.writeMarks(m)
	in.Protection = c.readProtection(ctx, iface)

	// Run the two latency probes concurrently: one is a lossy ICMP round trip
	// and the other is a TCP handshake, and they have nothing to do with each
	// other. Sequentially they add up to the worst case.
	if iface != "" {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); in.LatencyMs = c.ping(ctx, "1.1.1.1") }()
		go func() { defer wg.Done(); in.EndpointLatencyMs = c.tcpLatency(c.ExpectedEgress, 443) }()
		wg.Wait()
	}

	s := Derive(in)
	if iface != "" && s.EgressOK && !s.Protection.DNSOverridden {
		s.State = Degraded
		s.LastError = "DNS route through " + iface + " not verified"
	}
	return s
}

// readWireGuard finds the interface carrying our client key.
func (c *Collector) readWireGuard(ctx context.Context) (string, uint64, uint64, time.Time, error) {
	wg := c.WG
	if wg == "" {
		wg = "/opt/homebrew/bin/wg"
	}
	out, listErr := exec.CommandContext(ctx, wg, "show", "interfaces").Output()
	for _, iface := range strings.Fields(string(out)) {
		hsOut, err := exec.CommandContext(ctx, wg, "show", iface, "latest-handshakes").Output()
		if err != nil {
			continue
		}
		ts, err := wgstat.ParseHandshake(string(hsOut))
		if err != nil {
			continue
		}
		// Only treat an interface as ours if it has a peer timestamp; this keeps
		// an unrelated tailscale or system utun out of the snapshot.
		var handshake time.Time
		if ts > 0 {
			handshake = time.Unix(ts, 0)
		}
		xfer, err := exec.CommandContext(ctx, wg, "show", iface, "transfer").Output()
		if err != nil {
			continue
		}
		rx, tx, err := wgstat.ParseTransfer(string(xfer))
		if err != nil {
			continue
		}
		return iface, rx, tx, handshake, nil
	}
	// Fallback for an unprivileged read: find the utun carrying our address and
	// read its byte counters from the kernel interface table. This is the normal
	// path for a user-level producer; `wg show` needs root and often fails.
	if iface := c.interfaceByAddress(ctx); iface != "" {
		rx, tx := c.netstatBytes(ctx, iface)
		return iface, rx, tx, time.Time{}, nil
	}
	if listErr != nil {
		return "", 0, 0, time.Time{}, fmt.Errorf("wg unavailable: %w", listErr)
	}
	return "", 0, 0, time.Time{}, nil
}

// interfaceByAddress finds the utun holding the client tunnel address. This
// works without root, where `wg show` does not.
func (c *Collector) interfaceByAddress(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "ifconfig").Output()
	if err != nil {
		return ""
	}
	current := ""
	for _, line := range strings.Split(string(out), "\n") {
		if name, _, ok := strings.Cut(line, ":"); ok && !strings.ContainsAny(name, " \t") {
			current = name
			continue
		}
		f := strings.Fields(line)
		if strings.HasPrefix(current, "utun") && len(f) >= 2 && f[0] == "inet" && f[1] == "10.66.0.2" {
			return current
		}
	}
	return ""
}

// marksPath is where the previous sample and the connected-since time live.
func (c *Collector) marksPath() string { return filepath.Join(c.StateDir, "status-marks.json") }

type marks struct {
	Interface   string    `json:"interface"`
	Previous    *Sample   `json:"previous"`
	ConnectedAt time.Time `json:"connected_at"`
	EgressIP    string    `json:"egress_ip"`
	EgressAt    time.Time `json:"egress_at"`
}

func (c *Collector) readMarks() marks {
	var m marks
	b, err := os.ReadFile(c.marksPath())
	if err != nil {
		return m
	}
	_ = json.Unmarshal(b, &m)
	return m
}

func (c *Collector) writeMarks(m marks) {
	if c.StateDir == "" {
		return
	}
	if err := os.MkdirAll(c.StateDir, 0o755); err != nil {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	_ = os.WriteFile(c.marksPath(), b, 0o644)
}

// A failed check invalidates the last verification, even if WireGuard is up.
func (c *Collector) refreshEgress(ctx context.Context, now time.Time, m *marks) error {
	ttl := c.EgressTTL
	if ttl == 0 {
		ttl = 15 * time.Second
	}
	if age := now.Sub(m.EgressAt); m.EgressIP != "" && age >= 0 && age < ttl {
		return nil
	}
	ip, err := c.fetchEgress(ctx)
	if err != nil {
		m.EgressIP, m.EgressAt = "", time.Time{}
		return err
	}
	m.EgressIP, m.EgressAt = ip, now
	return nil
}

func (c *Collector) fetchEgress(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "curl", "-q", "-4", "-fs", "--max-time", "5", "https://api.ipify.org").Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(out))
	if net.ParseIP(ip).To4() == nil {
		return "", fmt.Errorf("invalid IPv4 response")
	}
	return ip, nil
}

// readProtection reports what the client believes is enforced.
func (c *Collector) readProtection(ctx context.Context, iface string) Protection {
	var p Protection
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		// Reading pf needs root, which the widget does not have; the armed
		// record is what an unprivileged reader can honestly observe.
		//
		// The script records it under the client's state directory, while the
		// widget keeps its own cache elsewhere. Checking only one of them made
		// the guard look disarmed while it was actually loaded.
		p.KillSwitch = leakguard.ReadMark(c.StateDir) != nil
		if !p.KillSwitch {
			if home, err := os.UserHomeDir(); err == nil {
				p.KillSwitch = leakguard.ReadMark(filepath.Join(home, ".vpn-over-https", "state")) != nil
			}
		}
	}()
	go func() {
		defer wg.Done()
		if out, err := exec.CommandContext(ctx, "networksetup", "-getinfo", "Wi-Fi").Output(); err == nil {
			p.IPv6Blocked = strings.Contains(string(out), "IPv6: Off")
		}
	}()
	go func() {
		defer wg.Done()
		p.DNSOverridden = dnsViaTunnel(ctx, iface)
	}()
	wg.Wait()
	return p
}

// A configured DNS address alone is not evidence: a host route via Wi-Fi
// takes priority over both WireGuard split defaults. The client installs a
// single resolver across services, possibly repeated in scoped sections.
func dnsViaTunnel(ctx context.Context, iface string) bool {
	if iface == "" {
		return false
	}
	dns, err := exec.CommandContext(ctx, "scutil", "--dns").Output()
	if err != nil {
		return false
	}
	var resolver string
	for _, line := range strings.Split(string(dns), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || !strings.HasPrefix(f[0], "nameserver[") {
			continue
		}
		if net.ParseIP(f[2]).To4() == nil || (resolver != "" && resolver != f[2]) {
			return false
		}
		resolver = f[2]
	}
	if resolver == "" {
		return false
	}
	out, err := exec.CommandContext(ctx, "route", "-n", "get", resolver).Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "interface:" {
			return f[1] == iface
		}
	}
	return false
}

// tcpLatency times a TCP handshake to host:port.
//
// ICMP is the wrong probe for the endpoint: the gateway only accepts 443, so a
// ping waits out its full timeout on every single collection. A connect also
// measures the path that actually carries the tunnel.
func (c *Collector) tcpLatency(host string, port int) int64 {
	if host == "" {
		return 0
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 800*time.Millisecond)
	if err != nil {
		return 0
	}
	_ = conn.Close()
	return time.Since(start).Milliseconds()
}

var pingTimeRE = regexp.MustCompile(`time=([0-9.]+)`)

// ping returns the round trip in milliseconds, or 0 when unreachable.
func (c *Collector) ping(ctx context.Context, host string) int64 {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ping", "-c", "1", "-t", "2", host).Output()
	if err != nil {
		return 0
	}
	m := pingTimeRE.FindStringSubmatch(string(out))
	if len(m) != 2 {
		return 0
	}
	ms, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	return int64(ms)
}

// ParseNetstatBytes extracts received and sent byte counts for one interface
// from `netstat -ib` output. Two rows are printed per interface; the one
// carrying an address has the full column set.
func ParseNetstatBytes(out, iface string) (uint64, uint64) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 10 || f[0] != iface {
			continue
		}
		if !strings.Contains(f[3], ".") {
			continue
		}
		rx, err1 := strconv.ParseUint(f[6], 10, 64)
		tx, err2 := strconv.ParseUint(f[9], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		return rx, tx
	}
	return 0, 0
}

func (c *Collector) netstatBytes(ctx context.Context, iface string) (uint64, uint64) {
	out, err := exec.CommandContext(ctx, "netstat", "-ib").Output()
	if err != nil {
		return 0, 0
	}
	return ParseNetstatBytes(string(out), iface)
}
