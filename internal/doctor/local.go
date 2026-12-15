package doctor

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cigan1/vpn-over-https/internal/leakguard"
	"github.com/cigan1/vpn-over-https/internal/wgstat"
)

// Only copy specific fields. scutil can include private search domains and PAC
// URLs, wg includes peer keys, and the transport command line contains a secret.
var ifaceName = regexp.MustCompile(`^[a-zA-Z]+[0-9]+$`)

func (r Recorder) route(ctx context.Context, target string) string {
	out, rc := r.run(ctx, "/sbin/route", "-n", "get", target)
	if rc != 0 {
		return outcome(rc)
	}
	iface, via := "unknown", ""
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if f[0] == "interface:" && ifaceName.MatchString(f[1]) {
			iface = f[1]
		}
		if f[0] == "gateway:" && ipv4(f[1]) {
			via = "@" + f[1]
		}
	}
	return iface + via
}

func (r Recorder) resolvers(ctx context.Context) string {
	out, rc := r.run(ctx, "/usr/sbin/scutil", "--dns")
	if rc != 0 {
		return outcome(rc)
	}
	var ips []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && strings.HasPrefix(f[0], "nameserver[") {
			ip, err := netip.ParseAddr(f[2])
			if err == nil && !slices.Contains(ips, ip.WithZone("").String()) {
				ips = append(ips, ip.WithZone("").String())
			}
		}
	}
	if len(ips) == 0 {
		return "none"
	}
	return strings.Join(ips, ",")
}

// A working cached macOS lookup doesn't prove the new resolver can answer.
// Only query it directly when it actually appears in the system DNS list.
func (r Recorder) queryTunnelDNS(ctx context.Context, resolvers string) string {
	if !slices.Contains(strings.Split(resolvers, ","), r.TunnelDNS) {
		return "not-listed"
	}
	out, rc := r.run(ctx, "/usr/bin/dig", "-4", "+time=2", "+tries=1", "+short", "@"+r.TunnelDNS, "api.ipify.org", "A")
	if rc != 0 {
		return outcome(rc)
	}
	for _, line := range strings.Split(out, "\n") {
		if ipv4(strings.TrimSpace(line)) {
			return "ok"
		}
	}
	return "no-answer"
}

func (r Recorder) proxies(ctx context.Context) string {
	out, rc := r.run(ctx, "/usr/sbin/scutil", "--proxy")
	if rc != 0 {
		return outcome(rc)
	}
	var active []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && f[2] == "1" {
			switch f[0] {
			case "HTTPEnable", "HTTPSEnable", "SOCKSEnable", "ProxyAutoConfigEnable", "ProxyAutoDiscoveryEnable":
				active = append(active, strings.TrimSuffix(f[0], "Enable"))
			}
		}
	}
	if len(active) == 0 {
		return "none"
	}
	return strings.Join(active, ",")
}

func (r Recorder) guard(ctx context.Context) string {
	out, rc := r.run(ctx, "/sbin/pfctl", "-a", leakguard.Anchor, "-sr")
	if rc != 0 {
		return outcome(rc)
	}
	return strconv.Itoa(strings.Count(out, "\n"))
}

func (r Recorder) transport(ctx context.Context) string {
	// Filter by PID AND port. A browser's open HTTPS socket isn't evidence
	// that wstunnel has a working transport.
	out, rc := r.run(ctx, "/usr/bin/head", "-c", "64", filepath.Join(r.StateDir, "wstunnel.pid"))
	if rc != 0 {
		return "no-pid"
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || pid <= 1 {
		return "invalid-pid"
	}
	out, rc = r.run(ctx, "/usr/sbin/lsof", "-nP", "-a", "-p", strconv.Itoa(pid), "-iTCP:443", "-sTCP:ESTABLISHED", "-Fn")
	if rc != 0 && rc != 1 {
		return outcome(rc)
	}
	var peers []string
	for _, line := range strings.Split(out, "\n") {
		_, remote, ok := strings.Cut(line, "->")
		if addr, err := netip.ParseAddrPort(remote); ok && err == nil && addr.Port() == 443 {
			peers = append(peers, addr.Addr().WithZone("").String())
		}
	}
	return fmt.Sprintf("pid:%d established443:%d [%s]", pid, len(peers), strings.Join(peers, ","))
}

func (r Recorder) wireguard(ctx context.Context) string {
	// Darwin wg-quick maps the profile name to a system-assigned utun here.
	name, rc := r.run(ctx, "/bin/cat", "/var/run/wireguard/macbook.name")
	iface := strings.TrimSpace(name)
	if rc != 0 || !strings.HasPrefix(iface, "utun") || !ifaceName.MatchString(iface) {
		return "no-macbook-interface"
	}
	const wg = "/opt/homebrew/bin/wg"
	hs, rc := r.run(ctx, wg, "show", iface, "latest-handshakes")
	age := "unknown"
	if ts, err := wgstat.ParseHandshake(hs); rc == 0 && err == nil {
		age = "never"
		if ts > 0 {
			age = fmt.Sprintf("%ds", time.Now().Unix()-ts)
		}
	}
	xfer, rc := r.run(ctx, wg, "show", iface, "transfer")
	counts := "counters=unavailable"
	if rx, tx, err := wgstat.ParseTransfer(xfer); rc == 0 && err == nil {
		counts = fmt.Sprintf("rx=%d tx=%d", rx, tx)
	}
	return fmt.Sprintf("%s handshake_age=%s %s", iface, age, counts)
}
