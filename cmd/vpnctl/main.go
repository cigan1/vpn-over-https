// Command vpnctl operates a VPN-over-HTTPS client.
//
// It owns the parts that are easy to get wrong: the pf leak-guard ruleset and
// the DNS snapshot. Privileged orchestration lives in scripts/client-up.sh and
// scripts/client-down.sh, which call these subcommands.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cigan1/vpn-over-https/internal/config"
	"github.com/cigan1/vpn-over-https/internal/dnsstate"
	"github.com/cigan1/vpn-over-https/internal/doctor"
	"github.com/cigan1/vpn-over-https/internal/leakguard"
	"github.com/cigan1/vpn-over-https/internal/lifecycle"
	"github.com/cigan1/vpn-over-https/internal/netwatch"
	"github.com/cigan1/vpn-over-https/internal/status"
	"github.com/cigan1/vpn-over-https/internal/teardown"
	"github.com/cigan1/vpn-over-https/internal/wgdown"
	"github.com/cigan1/vpn-over-https/internal/wgstat"
)

const version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "ruleset":
		err = cmdRuleset(os.Args[2:])
	case "dns":
		err = cmdDNS(os.Args[2:])
	case "teardown":
		err = cmdTeardown(os.Args[2:])
	case "netwatch":
		err = cmdNetwatch(os.Args[2:])
	case "wgdown":
		err = cmdWgdown(os.Args[2:])
	case "profile":
		err = cmdProfile(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "record":
		err = cmdRecord(os.Args[2:])
	case "leakguard":
		err = cmdLeakguard(os.Args[2:])
	case "up":
		err = runLifecycleScript("vpn-up.sh", "up")
	case "down":
		err = runLifecycleScript("vpn-down.sh", "down")
	case "peer":
		err = cmdPeer(os.Args[2:])
	case "render":
		err = cmdRender(os.Args[2:])
	case "wgstat":
		err = cmdWgstat(os.Args[2:])
	case "version":
		fmt.Println(version)
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "vpnctl: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "vpnctl: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `vpnctl `+version+`

Usage:
  vpnctl up | down                  connect and disconnect (needs sudo)
  vpnctl status [--out FILE] [--state DIR] [--expected-egress IP]
  vpnctl record --state DIR --expected-egress IP [--dns IP] [--duration 5m]
  vpnctl peer add NAME [--config PATH] [--out DIR] [--domain D --path-secret S] [--rotate]
  vpnctl peer list [--config PATH]
  vpnctl peer revoke NAME [--config PATH]
  vpnctl render wireguard --private-key FILE [--config PATH]
  vpnctl render caddy --acme-email ADDR [--config PATH]
  vpnctl leakguard enable --iface NAME --endpoint IP --state DIR [--proxy HOST:PORT ...] [--no-lan]
  vpnctl leakguard disable --state DIR
  vpnctl leakguard status --state DIR
  vpnctl ruleset --iface NAME --endpoint IP [--port N] [--proxy HOST:PORT ...] [--no-ipv6-block] [--no-lan]
  vpnctl dns save --out FILE --service NAME [--service NAME ...]
  vpnctl dns restore --in FILE [--verify]
  vpnctl teardown --state DIR [--iface NAME] [--config PATH] [--endpoint IP]
  vpnctl netwatch --state DIR --endpoint IP --iface NAME --gateway IP [--interval 2s]
  vpnctl wgdown --config PATH [--iface NAME]
  vpnctl profile check --config PATH
  vpnctl wgstat --iface NAME
  vpnctl version
`)
}

func cmdRuleset(args []string) error {
	fs := flag.NewFlagSet("ruleset", flag.ContinueOnError)
	iface := fs.String("iface", "", "tunnel interface, e.g. utun4")
	endpoint := fs.String("endpoint", "", "HTTPS endpoint IPv4 address")
	port := fs.Int("port", 443, "HTTPS endpoint port")
	noIPv6 := fs.Bool("no-ipv6-block", false, "do not emit the IPv6 drop rule")
	noLAN := fs.Bool("no-lan", false, "block local subnets too")
	var proxies stringList
	fs.Var(&proxies, "proxy", "extra host:port that must stay reachable (repeatable)")
	var resolvers stringList
	fs.Var(&resolvers, "resolver", "resolver IP to permit on port 53 (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	out, err := leakguard.Render(leakguard.Config{
		TunnelIface:  *iface,
		EndpointIP:   *endpoint,
		EndpointPort: *port,
		Proxies:      proxies,
		Resolvers:    resolvers,
		BlockIPv6:    !*noIPv6,
		AllowLAN:     !*noLAN,
	})
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}

func cmdDNS(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("dns needs save or restore")
	}
	switch args[0] {
	case "save":
		fs := flag.NewFlagSet("dns save", flag.ContinueOnError)
		out := fs.String("out", "", "snapshot path")
		var services stringList
		fs.Var(&services, "service", "network service to snapshot (repeatable)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" || len(services) == 0 {
			return fmt.Errorf("dns save needs --out and at least one --service")
		}
		st, err := dnsstate.Capture(execRunner{}, services)
		if err != nil {
			return err
		}
		return dnsstate.Save(*out, st)
	case "restore":
		fs := flag.NewFlagSet("dns restore", flag.ContinueOnError)
		in := fs.String("in", "", "snapshot path")
		verify := fs.Bool("verify", false, "read the values back and retry if they did not take")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *in == "" {
			return fmt.Errorf("dns restore needs --in")
		}
		st, err := dnsstate.Load(*in)
		if err != nil {
			return err
		}
		if err := dnsstate.Restore(execRunner{}, st); err != nil {
			return err
		}
		if !*verify {
			return nil
		}
		for attempt := 1; attempt <= 3; attempt++ {
			bad, err := dnsstate.Verify(execRunner{}, st)
			if err != nil {
				return err
			}
			if len(bad) == 0 {
				fmt.Printf("dns: verified on attempt %d\n", attempt)
				return nil
			}
			fmt.Printf("dns: %v did not take on attempt %d; reapplying\n", bad, attempt)
			if err := dnsstate.Restore(execRunner{}, st); err != nil {
				return err
			}
			time.Sleep(700 * time.Millisecond)
		}
		return fmt.Errorf("dns: values did not stick after 3 attempts")
	default:
		return fmt.Errorf("dns %q is not a command", args[0])
	}
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// execRunner is the real command runner used by the dns subcommands.
type execRunner struct{}

func (execRunner) Output(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w", name, err)
	}
	return string(out), nil
}

func cmdTeardown(args []string) error {
	fs := flag.NewFlagSet("teardown", flag.ContinueOnError)
	stateDir := fs.String("state", "", "state directory holding dns.json, ipv6.tsv and wstunnel.pid")
	iface := fs.String("iface", "", "tunnel interface if known")
	config := fs.String("config", "", "wg-quick config path")
	endpoint := fs.String("endpoint", "", "pinned endpoint IP")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		return fmt.Errorf("teardown needs --state")
	}
	in := teardown.Input{
		Interface:  *iface,
		ConfigPath: *config,
		EndpointIP: *endpoint,
	}
	if self, err := os.Executable(); err == nil {
		in.Vpnctl = self
	}
	if st, err := dnsstate.Load(filepath.Join(*stateDir, "dns.json")); err == nil {
		for _, svc := range st.Services {
			in.DNS = append(in.DNS, teardown.DNSState{Service: svc.Name, Servers: svc.Servers})
		}
	}
	if b, err := os.ReadFile(filepath.Join(*stateDir, "ipv6.tsv")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			name, mode, ok := strings.Cut(line, "\t")
			// Only "automatic" entries represent a change we made; anything
			// else was already that way and must be left alone.
			if ok && name != "" && mode == "automatic" {
				in.IPv6 = append(in.IPv6, teardown.IPv6State{Service: name, Mode: mode})
			}
		}
	}
	pidPath := filepath.Join(*stateDir, "wstunnel.pid")
	in.PidFile = pidPath
	if b, err := os.ReadFile(pidPath); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			in.Pid = n
		}
	}
	fmt.Print(teardown.Render(teardown.Plan(in)))
	return nil
}

// cmdWgdown stops the tunnel a wg-quick profile started and fails, naming
// what survived, unless the interface and wg-quick's route monitor are gone.
func cmdWgdown(args []string) error {
	fs := flag.NewFlagSet("wgdown", flag.ContinueOnError)
	config := fs.String("config", "", "wg-quick profile the tunnel was started from")
	iface := fs.String("iface", "", "tunnel interface if known")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *config == "" {
		return fmt.Errorf("wgdown needs --config")
	}
	if err := lifecycle.RequireRoot("wgdown", os.Geteuid()); err != nil {
		return err
	}
	return wgdown.Stop(wgdown.System(os.Stderr), *config, *iface)
}

// cmdProfile checks a client profile before vpn-up.sh changes anything.
func cmdProfile(args []string) error {
	if len(args) == 0 || args[0] != "check" {
		return fmt.Errorf("profile needs check")
	}
	fs := flag.NewFlagSet("profile check", flag.ContinueOnError)
	path := fs.String("config", "", "wg-quick profile")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" {
		return fmt.Errorf("profile check needs --config")
	}
	b, err := os.ReadFile(*path)
	if err != nil {
		return err
	}
	if err := config.CheckClientProfile(string(b)); err != nil {
		return fmt.Errorf("%s: %w", *path, err)
	}
	return nil
}

var ifaceRE = regexp.MustCompile(`^[a-z]+[0-9]+$`)

func isIPv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4()
}

// cmdNetwatch disconnects the VPN once the Mac leaves the network the tunnel
// was built on. Left up, the tunnel's routes outlive that network and send
// every packet into a transport that can no longer reach the server.
// vpn-up.sh starts it in the background after the tunnel is proven, and
// vpn-down.sh stops it.
func cmdNetwatch(args []string) error {
	fs := flag.NewFlagSet("netwatch", flag.ContinueOnError)
	stateDir := fs.String("state", "", "client state directory holding wstunnel.pid and netwatch.pid")
	endpoint := fs.String("endpoint", "", "VPN server IPv4, pinned to the physical gateway")
	iface := fs.String("iface", "", "physical interface the tunnel was built on")
	gateway := fs.String("gateway", "", "physical gateway the tunnel was built on")
	interval := fs.Duration("interval", 2*time.Second, "time between readings")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" || !ifaceRE.MatchString(*iface) || !isIPv4(*endpoint) || !isIPv4(*gateway) || *interval <= 0 {
		return fmt.Errorf("netwatch needs --state, --iface, and IPv4 addresses for --endpoint and --gateway")
	}
	if err := lifecycle.RequireRoot("netwatch", os.Geteuid()); err != nil {
		return err
	}
	down, err := lifecycle.ScriptPath("vpn-down.sh")
	if err != nil {
		return err
	}
	// The terminal that ran vpn-up.sh may be closed; the watch must outlive it.
	signal.Ignore(syscall.SIGHUP)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	logf := func(format string, a ...any) {
		fmt.Printf("%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, a...))
	}
	pidFile := filepath.Join(*stateDir, "netwatch.pid")
	self := strconv.Itoa(os.Getpid())
	// The watch starts right after vpn-up.sh proved egress, so the addresses
	// on the interface now are the ones the transport connected from.
	base := netwatch.Path{Route: netwatch.Route{Iface: *iface, Gateway: *gateway},
		Addrs: netwatch.InterfaceAddrs(*iface)}
	w := netwatch.Watcher{
		Base:     base,
		Interval: *interval,
		Confirm:  3,
		Sample: func(ctx context.Context) netwatch.Sample {
			return netwatch.Sample{Default: routeGet(ctx, "default"), Endpoint: routeGet(ctx, *endpoint),
				Addrs: netwatch.InterfaceAddrs(*iface)}
		},
		// The session is this watcher's while the transport's pidfile exists
		// and the watch pidfile still names this process.
		Active: func(context.Context) bool {
			if _, err := os.Stat(filepath.Join(*stateDir, "wstunnel.pid")); err != nil {
				return false
			}
			b, err := os.ReadFile(pidFile)
			return err == nil && strings.TrimSpace(string(b)) == self
		},
		Log: func(v netwatch.Verdict, why string) { logf("%s %s", v, why) },
	}
	if len(base.Addrs) == 0 {
		logf("warning: no IPv4 address on %s; watching the routes only", *iface)
	}
	logf("watching: the tunnel was built on %s from %v", base.Route, base.Addrs)
	why := w.Wait(ctx)
	if why == "" {
		logf("stopped: the session ended")
		return nil
	}
	logf("disconnecting: %s", why)

	// vpn-down.sh stops the watcher its pidfile names. Give up the pidfile
	// first, so the script does not stop the process waiting for it.
	if err := os.Remove(pidFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cmd := exec.Command("/bin/sh", down)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	runErr := cmd.Run()
	if runErr != nil {
		logf("vpn-down.sh: %v", runErr)
	} else {
		logf("disconnected")
	}
	notifyDisconnected(runErr == nil, filepath.Join(filepath.Dir(down), "vpn-up.sh"),
		filepath.Join(*stateDir, "netwatch.log"))
	return runErr
}

func routeGet(ctx context.Context, target string) netwatch.Route {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/sbin/route", "-n", "get", target).Output()
	if err != nil {
		return netwatch.Route{}
	}
	return netwatch.ParseRoute(string(out))
}

// notifyDisconnected tells the user, who is probably not watching a terminal,
// that traffic now leaves without the tunnel. Best effort: a missing
// notification must not change the outcome.
func notifyDisconnected(clean bool, upScript, logPath string) {
	// Name the script, not `vpnctl up`: the PATH symlink is optional.
	msg := "Your network changed, so the VPN disconnected. Traffic now goes out directly. Reconnect with: sudo " + upScript
	if !clean {
		msg = "Your network changed and the VPN disconnected, but the connection check failed. Details: " + logPath
	}
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace
	argv := []string{"/usr/bin/osascript", "-e",
		`display notification "` + quote(msg) + `" with title "VPN disconnected"`}
	// Notifications belong to the user's session: post as the user who ran
	// sudo, not as root.
	if uid := os.Getenv("SUDO_UID"); uid != "" && strings.Trim(uid, "0123456789") == "" {
		argv = append([]string{"/bin/launchctl", "asuser", uid, "/usr/bin/sudo", "-u", "#" + uid}, argv...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, argv[0], argv[1:]...).Run()
}

func cmdWgstat(args []string) error {
	fs := flag.NewFlagSet("wgstat", flag.ContinueOnError)
	iface := fs.String("iface", "", "tunnel interface")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *iface == "" {
		return fmt.Errorf("wgstat needs --iface")
	}
	wg := "/opt/homebrew/bin/wg"
	xfer, err := exec.Command(wg, "show", *iface, "transfer").CombinedOutput()
	if err != nil {
		return fmt.Errorf("wgstat: %w", err)
	}
	rx, tx, err := wgstat.ParseTransfer(string(xfer))
	if err != nil {
		return err
	}
	hs, err := exec.Command(wg, "show", *iface, "latest-handshakes").CombinedOutput()
	if err != nil {
		return fmt.Errorf("wgstat: %w", err)
	}
	ts, err := wgstat.ParseHandshake(string(hs))
	if err != nil {
		return err
	}
	fmt.Printf("received=%d sent=%d handshake=%d\n", rx, tx, ts)
	return nil
}

func cmdRecord(args []string) error {
	fs := flag.NewFlagSet("record", flag.ContinueOnError)
	var recorder doctor.Recorder
	fs.StringVar(&recorder.StateDir, "state", "", "client state directory containing wstunnel.pid")
	fs.StringVar(&recorder.ExpectedIP, "expected-egress", "", "expected VPN egress IPv4")
	fs.StringVar(&recorder.TunnelDNS, "dns", "1.1.1.1", "configured tunnel resolver IPv4")
	duration := fs.Duration("duration", 5*time.Minute, "how long to sample")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *duration <= 0 {
		return fmt.Errorf("record expects flags only and a positive --duration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), *duration)
	defer cancel()
	return recorder.Record(ctx, os.Stdout)
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	out := fs.String("out", "", "write the snapshot here instead of stdout")
	stateDir := fs.String("state", "", "directory for samples and marks")
	expected := fs.String("expected-egress", "", "the address traffic should leave through (default: from config.json)")
	endpoint := fs.String("endpoint", "", "endpoint hostname (default: from config.json)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		*stateDir = filepath.Join(home, "Library", "Application Support", "VPNWidget")
	}
	c := &status.Collector{StateDir: *stateDir, ExpectedEgress: *expected, Endpoint: *endpoint}
	snap := c.Collect(context.Background())
	if *out == "" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(snap)
	}
	if err := status.WriteAtomically(*out, snap); err != nil {
		return err
	}
	return nil
}

type pfRunner struct{}

func (pfRunner) Run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

func (pfRunner) RunWithStdin(stdin, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func cmdLeakguard(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("leakguard needs enable, disable or status")
	}
	r := pfRunner{}
	switch args[0] {
	case "enable":
		fs := flag.NewFlagSet("leakguard enable", flag.ContinueOnError)
		iface := fs.String("iface", "", "tunnel interface")
		endpoint := fs.String("endpoint", "", "HTTPS endpoint IP")
		noLAN := fs.Bool("no-lan", false, "block local subnets too")
		stateDir := fs.String("state", "", "where to record the armed state")
		var proxies stringList
		fs.Var(&proxies, "proxy", "proxy host:port to permit (repeatable)")
		var resolvers stringList
		fs.Var(&resolvers, "resolver", "resolver IP to permit on port 53 (repeatable)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if os.Geteuid() != 0 {
			return fmt.Errorf("leakguard enable must run as root")
		}
		if err := leakguard.Enable(r, leakguard.Config{
			TunnelIface:  *iface,
			EndpointIP:   *endpoint,
			EndpointPort: 443,
			Proxies:      proxies,
			Resolvers:    resolvers,
			BlockIPv6:    true,
			AllowLAN:     !*noLAN,
		}); err != nil {
			return err
		}
		n, err := leakguard.Loaded(r)
		if err != nil {
			return err
		}
		if *stateDir != "" {
			if err := leakguard.WriteMark(*stateDir, n); err != nil {
				return err
			}
		}
		fmt.Printf("leakguard: %d rules loaded in %s\n", n, leakguard.Anchor)
		return nil
	case "disable":
		fs := flag.NewFlagSet("leakguard disable", flag.ContinueOnError)
		stateDir := fs.String("state", "", "where the armed state is recorded")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if os.Geteuid() != 0 {
			return fmt.Errorf("leakguard disable must run as root")
		}
		if err := leakguard.Disable(r); err != nil {
			return err
		}
		if *stateDir != "" {
			_ = leakguard.ClearMark(*stateDir)
		}
		fmt.Println("leakguard: flushed")
		return nil
	case "status":
		fs := flag.NewFlagSet("leakguard status", flag.ContinueOnError)
		stateDir := fs.String("state", "", "where the armed state is recorded")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		// Root can read pf directly; anyone else reads the record.
		if os.Geteuid() == 0 {
			if n, err := leakguard.Loaded(r); err == nil {
				fmt.Printf("rules=%d\n", n)
				return nil
			}
		}
		if m := leakguard.ReadMark(*stateDir); m != nil {
			fmt.Printf("rules=%d\n", m.Rules)
			return nil
		}
		fmt.Println("rules=0")
		return nil
	default:
		return fmt.Errorf("leakguard %q is not a command", args[0])
	}
}

// loadOrInit reads the deployment config, or starts one when this is the first
// enrolment on a host. Creating it silently would hide a missing domain, so the
// identity has to be supplied here.
func loadOrInit(path, domain, secret string) (config.Config, error) {
	c, err := config.Load(path)
	if err == nil {
		return c, nil
	}
	if !os.IsNotExist(err) {
		return c, err
	}
	if domain == "" || secret == "" {
		return c, fmt.Errorf("no config at %s; first run needs --domain and --path-secret", path)
	}
	c = config.Default()
	c.Domain, c.PathSecret = domain, secret
	return c, nil
}

// runLifecycleScript runs vpn-up.sh or vpn-down.sh so the operator has one
// command surface. The scripts keep the privileged work; this only dispatches.
func runLifecycleScript(script, action string) error {
	if err := lifecycle.RequireRoot(action, os.Geteuid()); err != nil {
		return err
	}
	path, err := lifecycle.ScriptPath(script)
	if err != nil {
		return err
	}
	cmd := exec.Command(path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			// Preserve the script's exit code: callers branch on it.
			os.Exit(exit.ExitCode())
		}
		return err
	}
	return nil
}

func cmdPeer(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("peer needs add, list or revoke")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("peer add", flag.ContinueOnError)
		cfgPath := fs.String("config", "/etc/vpn-over-https/config.json", "deployment config")
		outDir := fs.String("out", ".", "where to write the client profile")
		domain := fs.String("domain", "", "endpoint domain, for the first enrolment only")
		secret := fs.String("path-secret", "", "tunnel path secret, for the first enrolment only")
		rotate := fs.Bool("rotate", false, "replace an existing peer's key")
		rest := args[1:]
		name := ""
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			name, rest = rest[0], rest[1:]
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if name == "" && fs.NArg() > 0 {
			name = fs.Arg(0)
		}
		if name == "" {
			return fmt.Errorf("peer add needs a name")
		}

		c, err := loadOrInit(*cfgPath, *domain, *secret)
		if err != nil {
			return err
		}
		if *rotate {
			if p := c.Find(name); p != nil {
				p.Revoked = true
			}
		}
		peer, priv, err := c.AddEnrolment(config.WGGenerator{}, name, time.Now())
		if err != nil {
			return err
		}
		profile := c.RenderClientProfile(peer, priv, "(server public key)")
		path := filepath.Join(*outDir, name+".conf")
		if err := config.WriteProfile(path, profile); err != nil {
			return err
		}
		if err := c.Save(*cfgPath); err != nil {
			return err
		}
		// The private key goes to the profile and nowhere else.
		fmt.Printf("peer %s enrolled at %s\nprofile: %s (mode 0600)\n", peer.Name, peer.Address, path)
		return nil
	case "list":
		fs := flag.NewFlagSet("peer list", flag.ContinueOnError)
		cfgPath := fs.String("config", "/etc/vpn-over-https/config.json", "deployment config")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		c, err := loadOrInit(*cfgPath, "", "")
		if err != nil {
			if os.IsNotExist(err) {
				fmt.Println("no peers")
				return nil
			}
			return err
		}
		for _, p := range c.Peers {
			state := "active"
			if p.Revoked {
				state = "revoked"
			}
			fmt.Printf("%-16s %-16s %s\n", p.Name, p.Address, state)
		}
		return nil
	case "revoke":
		fs := flag.NewFlagSet("peer revoke", flag.ContinueOnError)
		cfgPath := fs.String("config", "/etc/vpn-over-https/config.json", "deployment config")
		rest := args[1:]
		name := ""
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			name, rest = rest[0], rest[1:]
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if name == "" && fs.NArg() > 0 {
			name = fs.Arg(0)
		}
		if name == "" {
			return fmt.Errorf("peer revoke needs a name")
		}
		c, err := config.Load(*cfgPath)
		if err != nil {
			return err
		}
		if err := c.Revoke(name); err != nil {
			return err
		}
		if err := c.Save(*cfgPath); err != nil {
			return err
		}
		fmt.Printf("peer %s revoked\n", name)
		return nil
	default:
		return fmt.Errorf("peer %q is not a command", args[0])
	}
}

func cmdRender(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("render needs wireguard or caddy")
	}
	fs := flag.NewFlagSet("render", flag.ContinueOnError)
	cfgPath := fs.String("config", "/etc/vpn-over-https/config.json", "deployment config")
	keyFile := fs.String("private-key", "", "server private key file")
	acme := fs.String("acme-email", "", "ACME contact address")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	c, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	switch args[0] {
	case "wireguard":
		if *keyFile == "" {
			return fmt.Errorf("render wireguard needs --private-key")
		}
		key, err := os.ReadFile(*keyFile)
		if err != nil {
			return err
		}
		fmt.Print(c.RenderServerWireGuard(strings.TrimSpace(string(key))))
	case "caddy":
		if *acme == "" {
			return fmt.Errorf("render caddy needs --acme-email")
		}
		fmt.Print(c.RenderCaddyfile(*acme))
	default:
		return fmt.Errorf("render %q is not a target", args[0])
	}
	return nil
}
