#!/bin/sh
# Arm the leak guard, probe what it actually broke, then always flush.
#
# Run with sudo. Safe by construction: the guard is removed on exit even if a
# probe hangs, and the tunnel itself is left alone.
set -u
# Under sudo, HOME is /var/root; the real user's files live elsewhere.
USER_HOME=$(eval echo "~${SUDO_USER:-$USER}")
VPNCTL="$USER_HOME/.vpn-over-https/bin/vpnctl"
[ -x "$VPNCTL" ] || VPNCTL=/usr/local/bin/vpnctl
STATE="$USER_HOME/.vpn-over-https/state"
[ -d "$STATE" ] || STATE="$USER_HOME/Library/Application Support/VPNWidget"
ENDPOINT=$(sed -n "s/^EXPECTED_IP=//p" "$USER_HOME/.vpn-over-https/config" 2>/dev/null | head -1)
[ -n "$ENDPOINT" ] || { echo "set EXPECTED_IP in ~/.vpn-over-https/config"; exit 1; }

flush() { "$VPNCTL" leakguard disable --state "$STATE" >/dev/null 2>&1 || true; }
trap flush EXIT INT TERM

IFACE=$(ifconfig | awk '/^utun[0-9]+:/{name=$1} /inet 10\.66\.0\.2/{gsub(":","",name); print name; exit}')
[ -n "$IFACE" ] || { echo "no tunnel interface with 10.66.0.2 found"; exit 1; }
echo "interface: $IFACE"

echo "== arming =="
"$VPNCTL" leakguard enable --iface "$IFACE" --endpoint "$ENDPOINT" --state "$STATE" || exit 1

echo "== loaded rules =="
pfctl -a com.apple/vpnoverhttps -sr 2>&1 | head -16

echo "== is pf enabled =="
pfctl -s info 2>&1 | head -3

echo "== default route =="
route -n get default 2>&1 | awk '/interface|gateway/'

echo "== ipv4 egress (5s) =="
curl -4 -sS --max-time 5 https://api.ipify.org; echo "  exit=$?"

echo "== dns (5s) =="
dscacheutil -q host -a name api.ipify.org 2>&1 | head -3

echo "== tcp to endpoint (5s) =="
nc -z -G 5 "$ENDPOINT" 443 && echo "  endpoint reachable" || echo "  endpoint blocked"

echo "== per-rule counters (who matched) =="
pfctl -a com.apple/vpnoverhttps -vsr 2>&1 | grep -E "^pass|^block|^@" | head -20

echo "== tunnel counters =="
netstat -ib 2>/dev/null | awk -v i="$IFACE" '$1==i {print; exit}'

flush
echo "== flushed =="
