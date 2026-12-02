#!/bin/sh
# Tear the VPN down and restore the host.
#
# The command list comes from `vpnctl teardown`, which is unit tested for the
# failure that broke this in the field: a teardown that skips itself when the
# tunnel interface cannot be identified, leaving the split routes in place and
# the host with no IPv4 until a re-login.
#
# DNS is restored twice on purpose. `wg-quick up` backgrounds a route monitor
# that can re-apply the tunnel resolver after the interface is gone, so the
# final write happens after a settle and the result is reported, not assumed.
set -u
. "$(dirname "$0")/lib.sh"
need_root

# Flush the guard first: while it is armed, a half-torn-down routing table is
# exactly when a block-all is most likely to strand the machine.
"$VPNCTL" leakguard disable --state "$STATE_DIR" >/dev/null 2>&1 || true

teardown_now

# Let anything the tunnel left running settle, then put DNS back for the last
# time and report what the system actually holds.
if [ -f "$STATE_DIR/dns.json" ]; then
  sleep 2
  "$VPNCTL" dns restore --in "$STATE_DIR/dns.json" || true
fi

flush_dns

if /sbin/route -n get default >/dev/null 2>&1; then
  echo "default route: $(/sbin/route -n get default | awk '/interface:/{print $2}')"
fi
if curl -4 -s --max-time 8 https://api.ipify.org >/dev/null 2>&1; then
  echo "IPv4: restored"
else
  echo "IPv4: STILL BROKEN - default route missing or blackholed" >&2
  exit 1
fi

if [ -f "$STATE_DIR/services.txt" ]; then
  while IFS= read -r s; do
    [ -n "$s" ] || continue
    v=$(networksetup -getdnsservers "$s" 2>/dev/null | tr '\n' ' ')
    echo "DNS $s: ${v:-none set}"
  done < "$STATE_DIR/services.txt"
fi
[ -f "$STATE_DIR/dns.json" ] && rm -f "$STATE_DIR/dns.json"
# Take the widget down with the tunnel.
osascript -e 'tell application id "com.vpnoverhttps.widget.app" to quit' 2>/dev/null \
  || killall VPNWidgetApp 2>/dev/null || true

echo "torn down"
