package compliance

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// libEnv returns a client directory with an empty state folder and the
// environment that points lib.sh at it.
func libEnv(t *testing.T) (state string, env []string) {
	t.Helper()
	dir := t.TempDir()
	state = filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	return state, append(os.Environ(),
		"LIB="+filepath.Join(repoRoot(t), "client", "lib.sh"),
		"VPN_DIR="+dir, "STATE="+state)
}

func stopNetwatch(t *testing.T, env []string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", `. "$LIB"; stop_netwatch`)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stop_netwatch: %v\n%s", err, out)
	}
}

// fakeWatcher writes an executable named vpnctl, so that `ps` shows
// "vpnctl netwatch" for it the way it does for the real watcher.
func fakeWatcher(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vpnctl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writePid(t *testing.T, state string, pid int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(state, "netwatch.pid"), []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// SC-025-h: the down path stops the watcher, so it cannot tear down the next
// session.
func TestStopNetwatchStopsTheWatcher(t *testing.T) {
	state, env := libEnv(t)
	cmd := exec.Command(fakeWatcher(t, "while :; do sleep 1; done\n"), "netwatch")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	writePid(t, state, cmd.Process.Pid)

	stopNetwatch(t, env)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher named in the pidfile is still running")
	}
	if _, err := os.Stat(filepath.Join(state, "netwatch.pid")); !os.IsNotExist(err) {
		t.Fatalf("pidfile left behind: %v", err)
	}
}

// SC-025-i: a pidfile can outlive its process and the pid be reused. Whatever
// holds it now is not ours to kill.
func TestStopNetwatchSparesAnUnrelatedProcess(t *testing.T) {
	state, env := libEnv(t)
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- other.Wait() }()
	t.Cleanup(func() { _ = other.Process.Signal(syscall.SIGKILL); <-exited })
	writePid(t, state, other.Process.Pid)

	stopNetwatch(t, env)

	// A killed child stays a zombie until reaped and still accepts signal 0,
	// so watch for the exit itself.
	select {
	case err := <-exited:
		exited <- err
		t.Fatalf("stop_netwatch killed a process that is not a watcher: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := os.Stat(filepath.Join(state, "netwatch.pid")); !os.IsNotExist(err) {
		t.Fatalf("stale pidfile left behind: %v", err)
	}
}

// SC-025-j: the watcher runs vpn-down.sh as its child. If the pidfile still
// named it, the script must not stop the process that is waiting for it.
func TestStopNetwatchSparesItsParent(t *testing.T) {
	_, env := libEnv(t)
	watcher := fakeWatcher(t, `echo $$ > "$STATE/netwatch.pid"
sh -c '. "$LIB"; stop_netwatch'
echo survived
`)
	cmd := exec.Command(watcher, "netwatch")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "survived") {
		t.Fatalf("the down script stopped its own watcher: %v\n%s", err, out)
	}
}

// runIPv4 runs wait_for_ipv4 with curl, sleep and dscacheutil replaced.
func runIPv4(t *testing.T, stubs string, routeOK bool) (string, error) {
	t.Helper()
	_, env := libEnv(t)
	route := filepath.Join(t.TempDir(), "route")
	code := "1"
	if routeOK {
		code = "0"
	}
	if err := os.WriteFile(route, []byte("#!/bin/sh\nexit "+code+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", `. "$LIB"
sleep() { :; }
`+stubs+`
wait_for_ipv4`)
	cmd.Env = append(env, "ROUTE="+route, "COUNT="+filepath.Join(t.TempDir(), "count"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// SC-026-a: a network that is still joining when the routes come back answers
// on a later attempt, and the teardown reports success.
func TestIPv4CheckWaitsForAJoiningNetwork(t *testing.T) {
	out, err := runIPv4(t, `curl() {
  n=$(cat "$COUNT" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > "$COUNT"
  [ "$n" -ge 3 ]
}`, true)
	if err != nil || !strings.Contains(out, "IPv4: restored") {
		t.Fatalf("third attempt succeeded but the check failed: %v\n%s", err, out)
	}
}

// SC-026-c: a network with no route yet makes curl fail at once. Without a
// pause between attempts all three would be spent before the network joins.
func TestIPv4CheckWaitsBetweenAttempts(t *testing.T) {
	out, _ := runIPv4(t, `curl() {
  n=$(cat "$COUNT" 2>/dev/null || echo 0); echo $((n+1)) > "$COUNT"
  return 7
}
sleep() { echo "after $(cat "$COUNT")" >> "$COUNT.sleeps"; }
dscacheutil() { :; }
trap 'cat "$COUNT.sleeps" 2>/dev/null' EXIT`, false)
	var waits []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "after ") {
			waits = append(waits, l)
		}
	}
	if strings.Join(waits, ",") != "after 1,after 2" {
		t.Fatalf("pauses %q, want one after each of the first two attempts and none after the last\n%s", waits, out)
	}
}

// SC-026-b: when IPv4 never answers, the report names the missing part
// instead of blaming the route for every failure.
func TestIPv4CheckNamesWhatIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name, stubs, want string
		routeOK           bool
	}{
		{"no default route", `curl() { return 7; }`, "no default route", false},
		{"dns", `curl() { return 6; }
dscacheutil() { :; }`, "DNS lookups fail", true},
		{"https", `curl() { return 28; }
dscacheutil() { echo 'ip_address: 192.0.2.1'; }`, "HTTPS does not connect", true},
	} {
		out, err := runIPv4(t, tc.stubs, tc.routeOK)
		if err == nil {
			t.Errorf("%s: check passed with IPv4 down\n%s", tc.name, out)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s: report %q does not say %q", tc.name, out, tc.want)
		}
	}
}

// SC-025-m: the watch starts only once egress is proven, judges the network
// read before the routes moved, and any teardown stops it.
func TestNetworkWatchIsWiredIntoUpAndDown(t *testing.T) {
	root := repoRoot(t)
	up := read(t, root, "client/vpn-up.sh")
	lib := read(t, root, "client/lib.sh")

	ok := strings.Index(up, `echo "OK - IPv4 leaves through`)
	start := strings.Index(up, `start_netwatch "$PHYS_IFACE" "$GW"`)
	if ok < 0 || start < ok {
		t.Error("vpn-up.sh must start the network watch after egress is proven")
	}
	already := strings.Index(up, `a tunnel is already up`)
	stop := strings.Index(up, "\nstop_netwatch\n")
	if already < 0 || stop < already {
		t.Error("vpn-up.sh must stop an old watch only after refusing to replace a live tunnel")
	}
	body := lib[strings.Index(lib, "teardown_now() {"):]
	if first := strings.Index(body, "stop_netwatch"); first < 0 || first > strings.Index(body, "vpn_iface") {
		t.Error("teardown_now must stop the network watch before it tears anything down")
	}
}
