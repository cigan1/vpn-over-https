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
if [ -x "$VPNCTL" ]; then
  set -- dns save --out "$DNS_SNAPSHOT"
  for s in $(services); do set -- "$@" --service "$s"; done
  "$VPNCTL" "$@" || echo "warning: could not snapshot DNS" >&2
else
  echo "warning: $VPNCTL missing; DNS cannot be snapshotted" >&2
fi

: > "$IPV6_SNAPSHOT"
for s in $(services); do
  mode=$(ipv6_mode "$s")
  [ -n "$mode" ] || continue
  printf '%s\t%s\n' "$s" "$mode" >> "$IPV6_SNAPSHOT"
  # There is no IPv6 path through the gateway: carrying it blackholes, leaving
  # it on leaks. Switch it off for the duration and restore it on the way down.
  [ "$mode" = "automatic" ] && networksetup -setv6off "$s" 2>/dev/null || true
done

# --- 2. pin the endpoint before the default route moves --------------------
GW=$(route -n get default | awk '/gateway:/{print $2}')
[ -n "$GW" ] || die "no default gateway found"
echo "physical gateway: $GW"
echo "$GW" > "$STATE_DIR/gateway"

# --- 3. transport ----------------------------------------------------------
[ -f "$PIDFILE" ] && { kill "$(cat "$PIDFILE")" 2>/dev/null || true; rm -f "$PIDFILE"; }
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

printf 'waiting for handshake'
i=0
while [ $i -lt 25 ]; do
  [ "$(vpn_received "$IFACE")" -gt 0 ] 2>/dev/null && { echo " (${i}s)"; break; }
  printf '.'; sleep 1; i=$((i+1))
done
if [ "$i" -ge 25 ]; then
  echo
  "$WG" show "$IFACE" >&2
  tail -5 "$STATE_DIR/wstunnel.log" >&2
  teardown_now
  die "no handshake after 25s"
fi

# --- 5. prove it -----------------------------------------------------------
EGRESS=$(curl -4 -s --max-time 15 https://api.ipify.org)
echo "egress: ${EGRESS:-<empty>}"
if [ "$EGRESS" != "$EXPECTED_IP" ]; then
  teardown_now
  die "egress is ${EGRESS:-unknown}, expected $EXPECTED_IP"
fi
echo "OK - IPv4 leaves through $EXPECTED_IP"
echo "off: sudo $(dirname "$0")/vpn-down.sh"
