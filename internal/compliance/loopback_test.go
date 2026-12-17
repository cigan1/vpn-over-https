package compliance

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cigan1/vpn-over-https/internal/config"
)

// loggingRoute writes a stand-in for /sbin/route that appends every call to a
// log. With failAdd set, `route add` fails the way it does for a route that
// already exists or an interface that is gone.
func loggingRoute(t *testing.T, failAdd bool) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "route.log")
	bin = filepath.Join(dir, "route")
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\n"
	if failAdd {
		script += "[ \"$2\" = add ] && exit 1\n"
	}
	if err := os.WriteFile(bin, []byte(script+"exit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func routeIntoTunnel(t *testing.T, failAdd bool) (calls string, err error) {
	t.Helper()
	bin, log := loggingRoute(t, failAdd)
	_, env := libEnv(t)
	cmd := exec.Command("sh", "-c", `. "$LIB"; route_into_tunnel utun9`)
	cmd.Env = append(env, "ROUTE="+bin)
	out, err := cmd.CombinedOutput()
	b, _ := os.ReadFile(log)
	if err != nil {
		t.Logf("route_into_tunnel output:\n%s", out)
	}
	return string(b), err
}

// SC-028-c: with Table = off the client sends IPv4 into the tunnel itself,
// with the two /1 routes wg-quick used to add. A stale route from an earlier
// session is replaced rather than blocking the new one.
func TestRouteIntoTunnelAddsBothHalves(t *testing.T) {
	calls, err := routeIntoTunnel(t, false)
	if err != nil {
		t.Fatalf("route_into_tunnel failed: %v\n%s", err, calls)
	}
	want := "-n delete -inet 0.0.0.0/1\n" +
		"-n add -inet 0.0.0.0/1 -interface utun9\n" +
		"-n delete -inet 128.0.0.0/1\n" +
		"-n add -inet 128.0.0.0/1 -interface utun9\n"
	if calls != want {
		t.Fatalf("route calls:\n%s\nwant:\n%s", calls, want)
	}
}

// SC-028-d: a refused route fails the bring-up instead of reporting a tunnel
// that carries nothing.
func TestRouteIntoTunnelFailsWhenARouteIsRefused(t *testing.T) {
	calls, err := routeIntoTunnel(t, true)
	if err == nil {
		t.Fatalf("route_into_tunnel succeeded although route add failed\n%s", calls)
	}
	if !strings.Contains(calls, "-n add -inet 0.0.0.0/1 -interface utun9") {
		t.Errorf("never tried to add the first route, so the failure came from somewhere else:\n%s", calls)
	}
	if strings.Contains(calls, "128.0.0.0/1") {
		t.Errorf("kept going after the first route was refused:\n%s", calls)
	}
}

// SC-028-e: vpn-up.sh refuses a profile that lets wg-quick manage routes
// before it changes anything on the host, and routes into the tunnel once
// the interface is known and before DNS is moved onto it.
func TestUpChecksTheProfileAndRoutesItself(t *testing.T) {
	up := read(t, repoRoot(t), "client/vpn-up.sh")
	check := strings.Index(up, `"$VPNCTL" profile check --config "$CONF"`)
	firstChange := strings.Index(up, `services_file "$STATE_DIR/services.txt"`)
	if check < 0 || firstChange < 0 || check > firstChange {
		t.Errorf("profile check at %d, first host change at %d", check, firstChange)
	}
	iface := strings.Index(up, `IFACE=$(vpn_iface) ||`)
	route := strings.Index(up, `route_into_tunnel "$IFACE" ||`)
	dns := strings.Index(up, `activate_tunnel_dns "$IFACE"`)
	if iface < 0 || route < iface || dns < route {
		t.Errorf("interface found at %d, routed at %d, DNS moved at %d", iface, route, dns)
	}
}

// SC-028-f: the example profile users copy passes the same check.
func TestExampleProfilePassesTheCheck(t *testing.T) {
	example := read(t, repoRoot(t), "client/macbook.conf.example")
	if err := config.CheckClientProfile(example); err != nil {
		t.Errorf("client/macbook.conf.example: %v", err)
	}
	if strings.Contains(example, "lo0") {
		t.Error("client/macbook.conf.example still re-points loopback, which Table = off makes unnecessary")
	}
}

// SC-027-l: every wg-quick call in the client scripts names Homebrew's bash.
// Under a PATH without /opt/homebrew/bin, wg-quick's "#!/usr/bin/env bash"
// finds macOS's bash 3.2 and exits before doing anything.
func TestClientScriptsRunWgQuickThroughBash4(t *testing.T) {
	root := repoRoot(t)
	if lib := read(t, root, "client/lib.sh"); !strings.Contains(lib, "\nWG_BASH=/opt/homebrew/bin/bash\n") {
		t.Error("lib.sh does not set WG_BASH=/opt/homebrew/bin/bash")
	}
	files, _ := filepath.Glob(filepath.Join(root, "client", "*.sh"))
	calls := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") || !strings.Contains(line, `"$WG_QUICK"`) {
				continue
			}
			calls++
			if !strings.Contains(line, `"$WG_BASH" "$WG_QUICK"`) {
				t.Errorf("%s:%d runs wg-quick without WG_BASH: %s", filepath.Base(f), i+1, strings.TrimSpace(line))
			}
		}
	}
	if calls == 0 {
		t.Error("found no wg-quick calls; the check is looking in the wrong place")
	}
}

// SC-027-m: on a Mac with Homebrew, wg-quick started through Homebrew's bash
// runs under the exact PATH the network watch gives vpn-down.sh. Skipped
// where Homebrew's wireguard-tools is not installed, such as CI.
func TestWgQuickRunsUnderTheWatchPATH(t *testing.T) {
	const bash, wgQuick = "/opt/homebrew/bin/bash", "/opt/homebrew/bin/wg-quick"
	for _, p := range []string{bash, wgQuick} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("%s not installed", p)
		}
	}
	main := read(t, repoRoot(t), "cmd/vpnctl/main.go")
	m := regexp.MustCompile(`"PATH=([^"]+)"`).FindStringSubmatch(main)
	if m == nil {
		t.Fatal("cannot find the PATH the network watch passes to vpn-down.sh")
	}
	cmd := exec.Command(bash, wgQuick, "--help")
	cmd.Env = []string{"PATH=" + m[1]}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Usage: wg-quick") {
		t.Fatalf("wg-quick under PATH=%s: %v\n%s", m[1], err, out)
	}
}
