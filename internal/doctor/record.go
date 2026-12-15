package doctor

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Recorder observes a normal up/down cycle from a separate process. It must not
// use status (cached egress), mutate the client's state or depend on its shell.
type Recorder struct {
	StateDir   string
	ExpectedIP string
	TunnelDNS  string
	run        func(context.Context, string, ...string) (string, int)
}

func command(ctx context.Context, name string, args ...string) (string, int) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", -1
	}
	if err != nil {
		if cmd.ProcessState == nil {
			return "", -2
		}
		return string(out), cmd.ProcessState.ExitCode()
	}
	return string(out), 0
}

// Record writes each sample directly to the log. A stalled DNS lookup must
// neither hide the local observations nor prevent the next sample.
func (r Recorder) Record(ctx context.Context, w io.Writer) error {
	if r.StateDir == "" || !ipv4(r.ExpectedIP) || !ipv4(r.TunnelDNS) {
		return fmt.Errorf("record needs --state and IPv4 addresses for --expected-egress and --dns")
	}
	if r.run == nil {
		r.run = command
	}
	if _, err := fmt.Fprintf(w, "VPN recording UTC | expected=%s tunnel_dns=%s | interval=5s\n", r.ExpectedIP, r.TunnelDNS); err != nil {
		return err
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var baseline string
	for ctx.Err() == nil {
		ip, err := r.sample(ctx, w, baseline)
		if err != nil {
			return err
		}
		if baseline == "" {
			baseline = ip
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
			// The last tick can race the end of the recording. A truncated
			// probe would look exactly like an outage in the final sample.
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < sampleLimit {
				return finish(w)
			}
		}
	}
	return finish(w)
}

const sampleLimit = 4500 * time.Millisecond

func finish(w io.Writer) error {
	_, err := fmt.Fprintln(w, "Recording finished", time.Now().UTC().Format(time.RFC3339))
	return err
}

func async(wg *sync.WaitGroup, f func()) {
	wg.Add(1)
	go func() { defer wg.Done(); f() }()
}

func (r Recorder) sample(parent context.Context, w io.Writer, baseline string) (string, error) {
	ctx, stop := context.WithTimeout(parent, sampleLimit)
	defer stop()
	start := time.Now().UTC().Format(time.RFC3339)
	var normal, fixed, apple request
	var endpoint string
	var probes sync.WaitGroup
	async(&probes, func() { normal = r.https(ctx, "api.ipify.org", "") })
	async(&probes, func() { apple = r.https(ctx, "www.apple.com/library/test/success.html", "") })
	if baseline != "" {
		async(&probes, func() { fixed = r.https(ctx, "api.ipify.org", baseline) })
	}
	async(&probes, func() {
		_, rc := r.run(ctx, "/usr/bin/nc", "-n", "-z", "-G", "3", r.ExpectedIP, "443")
		endpoint = outcome(rc)
	})

	local, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Avoid common DNS servers: they may have more specific bootstrap routes.
	routes := []string{"default", r.ExpectedIP, "127.0.0.1", r.TunnelDNS, "66.0.0.1", "151.101.1.69"}
	var wg sync.WaitGroup
	for i, target := range routes {
		async(&wg, func() { routes[i] = r.route(local, target) })
	}
	var dns, proxy, transport, guard, wireguard string
	async(&wg, func() { dns = r.resolvers(local) })
	async(&wg, func() { proxy = r.proxies(local) })
	async(&wg, func() { transport = r.transport(local) })
	async(&wg, func() { guard = r.guard(local) })
	async(&wg, func() { wireguard = r.wireguard(local) })
	wg.Wait()
	var directDNS string
	async(&probes, func() { directDNS = r.queryTunnelDNS(ctx, dns) })
	_, err := fmt.Fprintf(w, "\n%s\n  route default=%s endpoint=%s loopback=%s dns=%s low=%s high=%s\n  resolvers=%s proxy=%s guard_rules=%s\n  wstunnel=%s wg=%s\n",
		start, routes[0], routes[1], routes[2], routes[3], routes[4], routes[5], dns, proxy, guard, transport, wireguard)
	probes.Wait()
	if err != nil {
		return "", err
	}
	if parent.Err() != nil {
		return "", nil
	}
	_, err = fmt.Fprintf(w, "  endpoint_tcp443=%s direct_tunnel_dns=%s\n  ipify: %s\n  fixed: %s\n  apple: %s\n  result: %s\n",
		endpoint, directDNS, normal, fixed, apple, r.assess(normal, fixed, apple))
	if normal.ip != "" {
		return normal.remote, err
	}
	return "", err
}

func ipv4(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Is4()
}

func outcome(rc int) string {
	switch rc {
	case 0:
		return "ok"
	case -1:
		return "timeout"
	case -2:
		return "unavailable"
	default:
		return fmt.Sprintf("exit=%d", rc)
	}
}

// A fixed request uses the first working ipify server with the original TLS
// hostname. Only name resolution changes. Never record raw bodies or stderr.
type request struct {
	rc, code int
	remote   string
	ip       string
	times    string
}

func (r Recorder) https(ctx context.Context, host, fixed string) request {
	args := []string{"-q", "-4", "-s", "--noproxy", "*", "--max-time", "4", "--connect-timeout", "3",
		"--max-filesize", "8192", "-w", "\n%{http_code} %{time_namelookup} %{time_connect} %{time_appconnect} %{time_total} %{remote_ip}"}
	if fixed != "" {
		args = append(args, "--resolve", "api.ipify.org:443:"+fixed)
	}
	body, rc := r.run(ctx, "/usr/bin/curl", append(args, "https://"+host)...)
	p := request{rc: rc, remote: fixed}
	i := strings.LastIndexByte(body, '\n')
	if i < 0 {
		return p
	}
	var dns, tcp, tls, total float64
	var remote string
	n, _ := fmt.Sscan(body[i+1:], &p.code, &dns, &tcp, &tls, &total, &remote)
	if n >= 5 {
		p.times = fmt.Sprintf("dns/tcp/tls/total_ms=%.0f/%.0f/%.0f/%.0f", dns*1000, tcp*1000, tls*1000, total*1000)
	}
	if ipv4(remote) {
		p.remote = remote
	}
	if ip := strings.TrimSpace(body[:i]); host == "api.ipify.org" && rc == 0 && p.code == 200 && ipv4(ip) {
		p.ip = ip
	}
	return p
}

func (p request) String() string {
	if p == (request{}) {
		return "waiting for first successful ipify lookup"
	}
	label := map[int]string{6: "DNS", 7: "connect", 28: "timeout", 35: "TLS", 60: "certificate"}[p.rc]
	if label == "" {
		label = outcome(p.rc)
	}
	detail := fmt.Sprintf("curl=%d (%s) http=%d", p.rc, label, p.code)
	if p.remote != "" {
		detail += " remote=" + p.remote
	}
	if p.ip != "" {
		detail += " egress=" + p.ip
	}
	return strings.TrimSpace(detail + " " + p.times)
}

func (r Recorder) assess(normal, fixed, apple request) string {
	switch {
	case (normal.ip != "" && normal.ip != r.ExpectedIP) || (fixed.ip != "" && fixed.ip != r.ExpectedIP):
		return "non-VPN egress observed (expected before up and after down)"
	case normal.ip == "" && fixed.ip != "":
		return "fixed-IP HTTPS works; check DNS or the selected ipify server"
	case normal.ip == "" && apple.rc == 0 && apple.code == 200:
		return "Apple reachable; ipify check failed"
	case normal.ip == "":
		return "both named HTTPS checks failed; compare DNS, routes, transport and WG counters"
	case apple.rc != 0 || apple.code != 200:
		return "VPN egress verified but Apple HTTPS failed"
	default:
		return "VPN egress and Apple HTTPS verified"
	}
}
