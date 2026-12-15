#!/bin/sh
# Start this before the normal vpn-up.sh. The recorder owns no routes or
# services, so stopping it (or the VPN) never changes the other one's state.
set -eu
REPO=$(cd "$(dirname "$0")/.." && pwd)
[ "$#" -le 1 ] || { echo "usage: $0 [client-directory]" >&2; exit 2; }
VPN_DIR=${1:-${VPN_DIR:-"$HOME/.vpn-over-https"}}
# shellcheck source=client/lib.sh
. "$REPO/client/lib.sh"
[ -n "$EXPECTED_IP" ] || die "missing EXPECTED_IP in $CONFIG_FILE; pass the directory containing vpn-up.sh"
[ "$(id -u)" -ne 0 ] || die "start this script without sudo; it requests access for the recorder only"

# Build before losing connectivity, without replacing the installed client.
umask 077
mkdir -p "$REPO/bin" "$REPO/qa-results"
bin="$REPO/bin/vpnctl"
go -C "$REPO" build -o "$bin" ./cmd/vpnctl
log=$(mktemp "$REPO/qa-results/vpn-$(date -u +%Y%m%dT%H%M%SZ)-XXXXXX")
echo "Private recording: $log"
# Open the file as the operator, not as root. Detach both the terminal and
# stdin so the recorder keeps sampling during a lost connection.
# shellcheck disable=SC2024
sudo -b /usr/bin/nohup "$bin" record --state "$STATE_DIR" \
  --expected-egress "$EXPECTED_IP" --dns "$TUNNEL_DNS" </dev/null >"$log"

# Let the first HTTPS request learn a working IP before routes and DNS move.
for i in 1 2 3 4 5 6 7 8; do
  if grep -q '^  result:' "$log"; then
    echo "First sample saved. Recording every 5 seconds for 5 minutes."
    echo "Run sudo ./vpn-up.sh in $VPN_DIR now."
    echo "Try the failing app for 20-30 seconds, then run sudo ./vpn-down.sh there."
    echo "Leave 10 seconds for a recovery sample. The recorder stops itself; it does not disconnect the VPN."
    exit 0
  fi
  sleep 1
done
die "no first sample; check $log before connecting"
