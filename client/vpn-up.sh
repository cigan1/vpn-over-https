#!/bin/sh
# Bring the VPN up.
#
# Order matters:
#   1. snapshot host DNS and IPv6, so the host can be restored exactly
#   2. pin the endpoint to the physical gateway before the default route moves
#   3. start the transport, then WireGuard, then verify
#
# Every failure path runs the full teardown, not just `wg-quick down`: a start
# that fails must not leave DNS or IPv6 altered.
set -u
. "$(dirname "$0")/lib.sh"
need_root

mkdir -p "$STATE_DIR"

if IFACE=$(vpn_iface); then
  die "a tunnel is already up on $IFACE; run vpn-down.sh first"
fi

# --- 1. snapshot host state ------------------------------------------------
services_file "$STATE_DIR/services.txt"

if [ -x "$VPNCTL" ] && [ ! -f "$DNS_SNAPSHOT" ]; then
  set -- dns save --out "$DNS_SNAPSHOT"
  while IFS= read -r s; do
    [ -n "$s" ] && set -- "$@" --service "$s"
  done < "$STATE_DIR/services.txt"
  "$VPNCTL" "$@" || echo "warning: could not snapshot DNS" >&2
else
  echo "warning: $VPNCTL missing; DNS cannot be snapshotted" >&2
fi

[ -f "$IPV6_SNAPSHOT" ] || : > "$IPV6_SNAPSHOT"
while IFS= read -r s; do
  [ -n "$s" ] || continue
  mode=$(ipv6_mode "$s")
  [ -n "$mode" ] || continue
  grep -q "^$s	" "$IPV6_SNAPSHOT" 2>/dev/null || printf '%s\t%s\n' "$s" "$mode" >> "$IPV6_SNAPSHOT"
  # There is no IPv6 path through the gateway: carrying it blackholes, leaving
  # it on leaks. Switch it off for the duration and restore it on the way down.
  [ "$mode" = "automatic" ] && networksetup -setv6off "$s" 2>/dev/null || true
done < "$STATE_DIR/services.txt"

# --- 2. pin the endpoint before the default route moves --------------------
GW=$(route -n get default | awk '/gateway:/{print $2}')
[ -n "$GW" ] || die "no default gateway found"
echo "physical gateway: $GW"
echo "$GW" > "$STATE_DIR/gateway"

# --- 3. transport ----------------------------------------------------------
# A previous run can leave a transport behind, and the new one then dies with
# "Address already in use". Kill by name and wait for the port to free.
[ -f "$PIDFILE" ] && { kill "$(cat "$PIDFILE")" 2>/dev/null || true; rm -f "$PIDFILE"; }
pkill -f "wstunnel client" 2>/dev/null || true
i=0
while [ $i -lt 10 ]; do
  lsof -nP -iUDP:51820 >/dev/null 2>&1 || break
  sleep 0.5; i=$((i+1))
done
if lsof -nP -iUDP:51820 >/dev/null 2>&1; then
  owner=$(lsof -nP -iUDP:51820 | awk 'NR==2{print $1" pid "$2}')
  teardown_now
  die "UDP 51820 is still held by ${owner:-another process}"
fi

"$WSTUNNEL" client --tls-verify-certificate \
  -P "$(cat "$VPN_DIR/secret")" \
  -L 'udp://51820:127.0.0.1:51820?timeout_sec=0' \
  wss://vpn.emcognito.com:443 > "$STATE_DIR/wstunnel.log" 2>&1 &
echo $! > "$PIDFILE"
sleep 3
kill -0 "$(cat "$PIDFILE")" 2>/dev/null || {
  tail -5 "$STATE_DIR/wstunnel.log" >&2
  teardown_now
  die "transport failed to start"
}

# --- 4. wireguard ----------------------------------------------------------
"$WG_QUICK" up "$CONF" || { teardown_now; die "wg-quick up failed"; }

IFACE=$(vpn_iface) || { teardown_now; die "tunnel interface not found"; }
echo "tunnel interface: $IFACE"

# --- 5. prove it -----------------------------------------------------------
# The byte counter is a hint; the egress address is the promise. Waiting on the
# counter alone once killed a tunnel that had already moved 20 MiB.
printf 'waiting for the tunnel'
i=0
EGRESS=""
while [ $i -lt 30 ]; do
  rx=$(vpn_received "$IFACE" 2>/dev/null || true)
  if [ -n "${rx:-}" ] && [ "$rx" -gt 0 ] 2>/dev/null; then
    printf ' (traffic after %ss)' "$i"; EGRESS=ready; break
  fi
  EGRESS=$(curl -4 -s --max-time 4 https://api.ipify.org 2>/dev/null || true)
  [ "$EGRESS" = "$EXPECTED_IP" ] && { printf ' (egress after %ss)' "$i"; break; }
  printf '.'; sleep 1; i=$((i+1))
done
echo

[ "$EGRESS" = "ready" ] && EGRESS=$(curl -4 -s --max-time 15 https://api.ipify.org)
if [ "$EGRESS" != "$EXPECTED_IP" ]; then
  "$WG" show "$IFACE" >&2 || true
  [ -f "$STATE_DIR/wgstat.debug" ] && { echo "wg said:" >&2; cat "$STATE_DIR/wgstat.debug" >&2; }
  tail -5 "$STATE_DIR/wstunnel.log" >&2
  teardown_now
  die "egress is ${EGRESS:-unknown}, expected $EXPECTED_IP"
fi
echo "egress: $EGRESS"
echo "OK - IPv4 leaves through $EXPECTED_IP"
# The widget exists for the tunnel: show it only once the tunnel is proven up.
[ -d "$HOME/Applications/VPNWidget.app" ] && open "$HOME/Applications/VPNWidget.app" 2>/dev/null || true

echo "off: sudo $(dirname "$0")/vpn-down.sh"
