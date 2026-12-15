package compliance

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Model the actual Mac: its two Wi-Fi resolvers include the address the VPN
// later selects. The split defaults are already on utun6 when pins are lifted.
func runDNS(t *testing.T, script string, env ...string) string {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	route := filepath.Join(dir, "route")
	fake := `#!/bin/sh
set -eu
case "$2" in
get)
  if [ -f "$STATE_DIR/pin-$3" ]; then
    echo "destination: $3"
    echo "gateway: $(cat "$STATE_DIR/pin-$3")"
    echo "flags: <UP,GATEWAY,HOST,DONE,STATIC>"
    echo "interface: en0"
  elif [ -f "$STATE_DIR/up" ]; then
    echo "interface: ${TUNNEL:-utun6}"
  else
    echo "gateway: 192.168.1.1"
    echo "interface: en0"
  fi ;;
add)
  [ "$5" != "${FAIL_ADD:-}" ] || exit 1
  echo "$7" > "$STATE_DIR/pin-$5" ;;
delete)
  [ "$5" != "${FAIL_DELETE:-}" ] || exit 1
  rm "$STATE_DIR/pin-$5" ;;
*) exit 2 ;;
esac`
	if err := os.WriteFile(route, []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-ec", `
. "$LIB"
export STATE_DIR
echo 192.168.1.1 > "$STATE_DIR/gateway"
echo 'Wi-Fi' > "$STATE_DIR/services.txt"
scutil() {
  echo 'nameserver[0] : 1.1.1.1'
  if [ ! -f "$STATE_DIR/up" ] || [ -n "${EXTRA_DNS:-}" ]; then
    echo 'nameserver[1] : 8.8.8.8'
    echo 'nameserver[2] : 203.0.113.10'
  fi
}
flush_dns() { :; }
networksetup() { :; }
dig() {
  [ ! -e "$STATE_DIR/pin-1.1.1.1" ] || exit 1
  [ -z "${DNS_DEAD:-}" ] || exit 1
  case "$*" in
    *whoami.cloudflare*) echo "\"${DNS_SOURCE:-203.0.113.10}\"" ;;
    *) echo 192.0.2.1 ;;
  esac
}
curl() { echo "${EGRESS:-203.0.113.10}"; }
sleep() { :; }
`+script)
	cmd.Env = append(os.Environ(), "LIB="+filepath.Join(repoRoot(t), "client", "lib.sh"), "VPN_DIR="+dir,
		"ROUTE="+route, "EXPECTED_IP=203.0.113.10", "TUNNEL_DNS=1.1.1.1")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("DNS test: %v\n%s", err, out)
	}
	return string(out)
}

const bootstrap = `
pin_bootstrap_dns 192.168.1.1
test -f "$STATE_DIR/pin-1.1.1.1"
test -f "$STATE_DIR/pin-8.8.8.8"
test ! -f "$STATE_DIR/pin-203.0.113.10"
touch "$STATE_DIR/up"
`

func TestTunnelReleasesBothWiFiResolverPins(t *testing.T) {
	runDNS(t, bootstrap+`
activate_tunnel_dns utun6
test ! -e "$STATE_DIR/pin-1.1.1.1"
test ! -e "$STATE_DIR/pin-8.8.8.8"
test ! -s "$STATE_DIR/dnsroutes"
`)
}

func TestDNSNeverClaimsAnExistingRouteOrFailedAdd(t *testing.T) {
	runDNS(t, `
echo 192.168.1.1 > "$STATE_DIR/pin-8.8.8.8"
pin_bootstrap_dns 192.168.1.1
test ! -s "$STATE_DIR/dnsroutes"
cleanup_dns_routes
test -f "$STATE_DIR/pin-8.8.8.8"
`, "FAIL_ADD=1.1.1.1")
}

func TestLiveDNSRepairRollsBackOnFailure(t *testing.T) {
	for _, fault := range []string{"TUNNEL=en0", "FAIL_DELETE=8.8.8.8", "DNS_DEAD=1", "DNS_SOURCE=192.0.2.1", "EXTRA_DNS=1", "EGRESS=192.0.2.1"} {
		t.Run(fault, func(t *testing.T) {
			runDNS(t, bootstrap+`
if fix_live_dns utun6; then exit 1; fi
test -s "$STATE_DIR/dnsroutes"
test -f "$STATE_DIR/pin-1.1.1.1"
test -f "$STATE_DIR/pin-8.8.8.8"
`, fault)
		})
	}
}

func TestLiveDNSRepairIsIdempotent(t *testing.T) {
	out := runDNS(t, bootstrap+`
fix_live_dns utun6
fix_live_dns utun6
test ! -e "$STATE_DIR/pin-1.1.1.1"
test ! -e "$STATE_DIR/pin-8.8.8.8"
test ! -s "$STATE_DIR/dnsroutes"
`)
	if !strings.Contains(out, "utun6") {
		t.Fatalf("missing verified interface: %s", out)
	}
}
