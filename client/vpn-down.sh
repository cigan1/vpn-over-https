#!/bin/sh
# Tear the VPN down and restore the host.
#
# The command list comes from `vpnctl teardown`, which is unit tested for the
# failure that broke this in the field: a teardown that skips itself when the
# tunnel interface cannot be identified, leaving the split routes in place and
# the host with no IPv4 until a re-login.
set -u
. "$(dirname "$0")/lib.sh"
need_root

teardown_now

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
