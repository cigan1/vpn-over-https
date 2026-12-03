package compliance

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRoute writes a stand-in for /sbin/route. `route -n get` reports
// currentGW as the gateway; every other call is appended to the log.
func fakeRoute(t *testing.T, currentGW string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "route.log")
	bin = filepath.Join(dir, "route")
	script := "#!/bin/sh\n" +
		"if [ \"$2\" = get ]; then printf '    gateway: %s\\n  interface: en0\\n' '" + currentGW + "'; exit 0; fi\n" +
		"echo \"$*\" >> '" + log + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func runPin(t *testing.T, currentGW, gw, ip string) string {
	t.Helper()
	root := repoRoot(t)
	bin, log := fakeRoute(t, currentGW)
	cmd := exec.Command("sh", "-c", `. "$LIB"; pin_endpoint "$1" "$2"`, "sh", gw, ip)
	cmd.Env = append(os.Environ(),
		"LIB="+filepath.Join(root, "client", "lib.sh"),
		"VPN_DIR="+t.TempDir(),
		"ROUTE="+bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pin_endpoint failed: %v\n%s", err, out)
	}
	b, _ := os.ReadFile(log)
	return string(b)
}

// SC-023-a: a stale gateway from another network is replaced with the one
// this run captured.
func TestPinEndpointReplacesAStaleGateway(t *testing.T) {
	got := runPin(t, "10.165.192.1", "192.168.86.1", "203.0.113.10")
	if !strings.Contains(got, "add -inet 203.0.113.10 -gateway 192.168.86.1") {
		t.Fatalf("endpoint not pinned to this run's gateway; route calls:\n%s", got)
	}
}

// SC-023-b: a route that is already right is left alone, because deleting it
// drops the transport's live connection.
func TestPinEndpointLeavesACorrectRouteAlone(t *testing.T) {
	got := runPin(t, "192.168.86.1", "192.168.86.1", "203.0.113.10")
	if strings.TrimSpace(got) != "" {
		t.Fatalf("correct route was rewritten; route calls:\n%s", got)
	}
}

// SC-023-c: nothing the repository ships reads the gateway from /tmp, a
// directory any local user can write to, from a hook that runs as root.
func TestNothingReadsTheGatewayFromTmp(t *testing.T) {
	root := repoRoot(t)
	out, err := exec.Command("git", "-C", root, "grep", "-l", "cat /tmp/vpn-gw", "--",
		".", ":!CHANGELOG.md", ":!docs", ":!tdd", ":!internal/compliance/endpoint_pin_test.go").Output()
	if err == nil && strings.TrimSpace(string(out)) != "" {
		t.Fatalf("files still read the gateway from /tmp/vpn-gw:\n%s", out)
	}
}
