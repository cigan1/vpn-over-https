#!/bin/sh
# Tear the VPN down and put the machine back the way it was found.
#
# The command list comes from `vpnctl teardown`, which is unit tested for the
# failure that broke this in the field: a teardown that skips itself when the
# tunnel interface cannot be identified, leaving the split routes in place and
# the host with no IPv4.
set -u
. "$(dirname "$0")/lib.sh"
need_root

IFACE=$(vpn_iface 2>/dev/null || true)

# The plan is unconditional; --iface only adds an extra best-effort teardown.
if [ -x "$VPNCTL" ]; then
  if [ -n "$IFACE" ]; then
    PLAN=$("$VPNCTL" teardown --state "$STATE_DIR" --endpoint "$EXPECTED_IP" \
      --config "$CONF" --iface "$IFACE")
  else
    PLAN=$("$VPNCTL" teardown --state "$STATE_DIR" --endpoint "$EXPECTED_IP" \
      --config "$CONF")
  fi
  printf '%s\n' "$PLAN"
  eval "$PLAN"
else
  # Fallback if the binary is missing: never skip the routes.
  echo "warning: $VPNCTL missing, using the built-in teardown" >&2
  /opt/homebrew/bin/wg-quick down "$CONF" 2>/dev/null || true
  /sbin/route -n delete -inet 0.0.0.0/1 2>/dev/null || true
  /sbin/route -n delete -inet 128.0.0.0/1 2>/dev/null || true
  /sbin/route -n delete -inet "$EXPECTED_IP" 2>/dev/null || true
  [ -f "$PIDFILE" ] && { kill "$(cat "$PIDFILE")" 2>/dev/null || true; rm -f "$PIDFILE"; }
  pkill -x wstunnel 2>/dev/null || true
fi

# Verify the thing the operator cares about, rather than assuming it.
if /sbin/route -n get default >/dev/null 2>&1; then
  echo "default route: $(/sbin/route -n get default | awk '/interface:/{print $2}')"
fi
if curl -4 -s --max-time 8 https://api.ipify.org >/dev/null 2>&1; then
  echo "IPv4: restored"
else
  echo "IPv4: STILL BROKEN - default route missing or blackholed" >&2
  exit 1
fi
echo "torn down"
