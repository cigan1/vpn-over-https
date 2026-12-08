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

if [ -z "${ENDPOINT_DOMAIN:-}" ] || [ -z "${EXPECTED_IP:-}" ]; then
  cat >&2 <<MISSING
error: this Mac has no deployment config at $CONFIG_FILE

Create it with the endpoint and the address traffic should leave through:

  cat > $CONFIG_FILE <<'CONF'
  ENDPOINT_DOMAIN=vpn.example.com
  EXPECTED_IP=203.0.113.10
  TUNNEL_DNS=1.1.1.1
  CONF
  chmod 600 $CONFIG_FILE
MISSING
  exit 1
fi

mkdir -p "$STATE_DIR"
rm -f "$STATE_DIR/wgstat.debug"
# Publish the deployment identity for the widget, which runs unprivileged.
"$VPNCTL" status --state "$STATE_DIR" >/dev/null 2>&1 || true

if IFACE=$(vpn_iface); then
  die "a tunnel is already up on $IFACE; run vpn-down.sh first"
fi

# --- 1. snapshot host state ------------------------------------------------
services_file "$STATE_DIR/services.txt"

if [ ! -x "$VPNCTL" ]; then
  echo "warning: $VPNCTL missing; DNS cannot be snapshotted" >&2
elif [ -f "$DNS_SNAPSHOT" ]; then
  # A snapshot left by an earlier run holds the pre-tunnel resolvers; taking a
  # new one now could capture tunnel DNS if that run never restored.
  echo "note: keeping the DNS snapshot from an earlier run ($DNS_SNAPSHOT)" >&2
else
  set -- dns save --out "$DNS_SNAPSHOT"
  while IFS= read -r s; do
    [ -n "$s" ] && set -- "$@" --service "$s"
  done < "$STATE_DIR/services.txt"
  "$VPNCTL" "$@" || echo "warning: could not snapshot DNS" >&2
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

# Pin the resolvers to the physical gateway as well. Once the tunnel's routes
# are installed, a query to 1.1.1.1 is routed into the tunnel - which cannot
# carry it until the handshake completes. DNS then depends on the very thing it
# is needed to bootstrap, every lookup in that window fails, macOS caches the
# failure, and clients hang long after the tunnel is healthy.
for ns in $(scutil --dns 2>/dev/null | sed -n 's/.*nameserver\[[0-9]*\] : //p' |
            grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' | sort -u); do
  /sbin/route -n add -inet "$ns" -gateway "$GW" 2>/dev/null || true
  printf '%s\n' "$ns" >> "$STATE_DIR/dnsroutes"
done

# Pin the endpoint to the physical gateway before the transport starts, so
# wstunnel's connection never depends on a route change made mid-handshake.
pin_endpoint "$GW" "$EXPECTED_IP" >/dev/null 2>&1 || true

# Older profiles re-pinned the endpoint in PostUp from /tmp/vpn-gw. Nothing
# writes that file, so it holds whatever gateway an earlier network had.
if grep -q '/tmp/vpn-gw' "$CONF" 2>/dev/null; then
  echo "warning: $CONF reads the gateway from /tmp/vpn-gw; remove the endpoint" >&2
  echo "         route from its PostUp line (see client/macbook.conf.example)" >&2
fi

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
  --connection-min-idle 2 \
  -P "$(cat "$VPN_DIR/secret")" \
  -L 'udp://51820:127.0.0.1:51820?timeout_sec=0' \
  wss://$ENDPOINT_DOMAIN:443 > "$STATE_DIR/wstunnel.log" 2>&1 &
echo $! > "$PIDFILE"
sleep 3
kill -0 "$(cat "$PIDFILE")" 2>/dev/null || {
  tail -5 "$STATE_DIR/wstunnel.log" >&2
  teardown_now
  die "transport failed to start"
}

# Let the pool establish before WireGuard comes up.
#
# wstunnel opens its TLS connection lazily on the first datagram, and on this
# network that first attempt times out after ten seconds and retries. When the
# first datagram comes from WireGuard, the cost lands on the user's first
# request: measured at 14.5s and 18.9s for the first connections to a new host,
# then 0.35s once the transport existed. --connection-min-idle pre-builds the
# connection so that cost is paid here instead.
w=0
PID=$(cat "$PIDFILE")
while [ $w -lt 15 ]; do
  if lsof -nP -p "$PID" -iTCP:443 2>/dev/null | grep -q ESTABLISHED; then break; fi
  sleep 1; w=$((w+1))
done
if [ $w -ge 15 ]; then
  echo "warning: transport pool not established after 15s; continuing" >&2
else
  echo "transport: ready after ${w}s"
fi

# --- 4. wireguard ----------------------------------------------------------
"$WG_QUICK" up "$CONF" || { teardown_now; die "wg-quick up failed"; }
# Check the endpoint route after PostUp has run and repair it if a hook moved it.
pin_endpoint "$GW" "$EXPECTED_IP" || { teardown_now; die "could not pin $EXPECTED_IP to $GW"; }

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

# Always take a patient reading at the end. The loop's probes are short so it
# can react quickly, but the verdict must not rest on a four second attempt.
# stderr and the exit code are kept: suppressing them once left "egress is
# unknown" with no way to tell a DNS failure from a TLS stall.
EGRESS=$(curl -4 -s --max-time 20 https://api.ipify.org 2>"$STATE_DIR/egress.err")
CURL_RC=$?
if [ "$EGRESS" != "$EXPECTED_IP" ]; then
  "$WG" show "$IFACE" >&2 || true
  [ -f "$STATE_DIR/wgstat.debug" ] && { echo "wg said:" >&2; cat "$STATE_DIR/wgstat.debug" >&2; }
  echo "curl exit: $CURL_RC" >&2
  [ -s "$STATE_DIR/egress.err" ] && { echo "curl said:" >&2; cat "$STATE_DIR/egress.err" >&2; }
  echo "resolution:" >&2
  dscacheutil -q host -a name api.ipify.org 2>&1 | head -3 >&2
  echo "routes:" >&2
  /sbin/route -n get default 2>&1 | awk '/gateway|interface/' >&2
  /sbin/route -n get "$EXPECTED_IP" 2>&1 | awk '/gateway|interface/' >&2
  tail -5 "$STATE_DIR/wstunnel.log" >&2
  teardown_now
  die "egress is ${EGRESS:-unknown}, expected $EXPECTED_IP"
fi
# --- 6. DNS ---------------------------------------------------------------
# Only now, with the tunnel carrying traffic, is it safe to point the system
# resolver into it. Switching earlier leaves a window where nothing resolves,
# which macOS caches and applications like opencode never recover from.
set_tunnel_dns
if dns_resolves; then
  echo "dns: resolving through the tunnel ($TUNNEL_DNS)"
else
  "$VPNCTL" dns restore --in "$DNS_SNAPSHOT" >/dev/null 2>&1 || true
  flush_dns
  echo "warning: resolution failed after the DNS switch; reverted to the host resolvers" >&2
fi

# --- 7. arm the leak guard (OPT-IN, off by default) -----------------------
# The guard has failed to arm three times for three different reasons and, in
# one case, took the tunnel down with it. It is off by default until someone can
# reproduce and test a failure safely on a network where losing connectivity is
# cheap. Set KILL_SWITCH=1 to try it.
#
# The tunnel itself fails closed: while the interface exists, routes send
# everything into it, so a dead transport blackholes rather than leaks. The guard
# only closes the narrower window where the interface is gone but the host is
# still online.
if [ "${KILL_SWITCH:-0}" = "1" ]; then
  resolver_args=""
  for ns in $(scutil --dns 2>/dev/null | sed -n 's/.*nameserver\[[0-9]*\] : //p' |
              grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' | sort -u); do
    resolver_args="$resolver_args --resolver $ns"
  done
  if "$VPNCTL" leakguard enable --iface "$IFACE" --endpoint "$EXPECTED_IP" --state "$STATE_DIR" $resolver_args; then
    sleep 1
    # Verify with a direct probe and retry: this network drops the occasional
    # connection for ten seconds, and flushing a working guard over a transient
    # is worse than taking twenty seconds to be sure.
    AFTER=""
    attempt=0
    while [ $attempt -lt 4 ]; do
      AFTER=$(curl -4 -sS --max-time 10 https://api.ipify.org 2>/dev/null || true)
      [ "$AFTER" = "$EXPECTED_IP" ] && break
      attempt=$((attempt+1))
      [ $attempt -lt 4 ] && { printf '  egress check retry %s\n' "$attempt"; sleep 3; }
    done
    if [ "$AFTER" = "$EXPECTED_IP" ]; then
      echo "kill switch: armed"
    else
      # The tunnel was working before the guard was armed, so flush the guard
      # and leave the tunnel up: losing a working connection to a failed
      # hardening step is the wrong trade.
      "$VPNCTL" leakguard disable --state "$STATE_DIR" || true
      echo "warning: kill switch blocked egress (got ${AFTER:-unknown}); guard flushed, tunnel left up" >&2
    fi
  else
    echo "warning: kill switch could not be armed" >&2
  fi
fi

echo "egress: $EGRESS"
echo "OK - IPv4 leaves through $EXPECTED_IP"
# The widget exists for the tunnel: show it only once the tunnel is proven up.
[ -d "$HOME/Applications/VPNWidget.app" ] && open "$HOME/Applications/VPNWidget.app" 2>/dev/null || true

echo "off: sudo $(dirname "$0")/vpn-down.sh"
