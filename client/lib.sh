#!/bin/sh
# Shared helpers for the macOS client scripts.
#
# Every wg command here needs root: `wg show` cannot read a wireguard-go
# interface as a normal user, and a silent empty result there is what previously
# made the teardown skip itself and leave the host without IPv4.
set -u

VPN_DIR="${VPN_DIR:-$(cd "$(dirname "$0")" && pwd)}"
CONF="$VPN_DIR/macbook.conf"
STATE_DIR="$VPN_DIR/state"
PIDFILE="$STATE_DIR/wstunnel.pid"
DNS_SNAPSHOT="$STATE_DIR/dns.json"
IPV6_SNAPSHOT="$STATE_DIR/ipv6.tsv"
# Deployment identity. Kept in ~/.vpn-over-https/config so this repository
# carries nobody's domain or address. See config.example.
CONFIG_FILE="$VPN_DIR/config"
config_get() {
  [ -f "$CONFIG_FILE" ] || return 0
  sed -n "s/^$1=//p" "$CONFIG_FILE" | head -1
}
ENDPOINT_DOMAIN="${ENDPOINT_DOMAIN:-$(config_get ENDPOINT_DOMAIN)}"
EXPECTED_IP="${EXPECTED_IP:-$(config_get EXPECTED_IP)}"
TUNNEL_DNS="${TUNNEL_DNS:-$(config_get TUNNEL_DNS)}"
TUNNEL_DNS="${TUNNEL_DNS:-1.1.1.1}"
WG=/opt/homebrew/bin/wg
WG_QUICK=/opt/homebrew/bin/wg-quick
WSTUNNEL=/opt/homebrew/bin/wstunnel
VPNCTL="$VPN_DIR/bin/vpnctl"
ROUTE="${ROUTE:-/sbin/route}"


die() { echo "error: $*" >&2; exit 1; }

# pin_endpoint GATEWAY IP routes IP through GATEWAY, the physical gateway this
# run captured before the default route moved. A route that is already right
# is left alone: deleting it drops wstunnel's live connection.
pin_endpoint() {
  cur=$("$ROUTE" -n get "$2" 2>/dev/null | awk '/gateway:/{print $2}')
  [ "$cur" = "$1" ] && return 0
  "$ROUTE" -n delete -inet "$2" 2>/dev/null || true
  "$ROUTE" -n add -inet "$2" -gateway "$1"
}

need_root() {
  [ "$(id -u)" -eq 0 ] || die "run with sudo"
}

# vpn_iface prints the utun carrying our client key, or nothing.
vpn_iface() {
  pub=$("$WG" pubkey < "$VPN_DIR/macbook.key") || return 1
  for i in $("$WG" show interfaces 2>/dev/null); do
    if [ "$("$WG" show "$i" public-key 2>/dev/null)" = "$pub" ]; then
      echo "$i"; return 0
    fi
  done
  return 1
}

# vpn_received prints bytes received on an interface.
#
# Uses the machine-readable subcommand. The pretty output reads
# "31.22 MiB received", so parsing for "received: N" silently yields zero on a
# healthy tunnel - which is exactly how a working connection got torn down.
vpn_received() {
  if [ -x "$VPNCTL" ]; then
    "$VPNCTL" wgstat --iface "$1" 2>/dev/null | sed -n 's/^received=\([0-9]*\).*/\1/p'
    return 0
  fi
  # Fallback: each line is "key<TAB>rx<TAB>tx"; sum across peers.
  "$WG" show "$1" transfer 2>/dev/null |
    awk 'NF==3{s+=$2} NF==2{s+=$1} END{print s+0}'
}

# services writes one service name per line. Callers must read it line by line:
# "Thunderbolt Bridge" contains a space, and word splitting silently dropped it.
services_file() {
  networksetup -listallnetworkservices 2>/dev/null | tail -n +2 |
    sed 's/^\*//' | sed '/^$/d' > "$1"
}

ipv6_mode() {
  networksetup -getinfo "$1" 2>/dev/null | awk -F': ' '/^IPv6:/{print tolower($2)}'
}

# teardown_now restores the host. Used by the down path and by every failure
# path in the up script, so a failed start cannot leave DNS or IPv6 altered.
teardown_now() {
  iface=$(vpn_iface 2>/dev/null || true)
  if [ -x "$VPNCTL" ]; then
    if [ -n "${iface:-}" ]; then
      plan=$("$VPNCTL" teardown --state "$STATE_DIR" --endpoint "$EXPECTED_IP" \
        --config "$CONF" --iface "$iface")
    else
      plan=$("$VPNCTL" teardown --state "$STATE_DIR" --endpoint "$EXPECTED_IP" \
        --config "$CONF")
    fi
    echo "--- teardown plan ---"
    printf '%s\n' "$plan"
    echo "----------------------"
    eval "$plan"

    # Something can re-apply resolvers after the plan runs, so restore last and
    # read the values back rather than trusting the write.
    if [ -f "$DNS_SNAPSHOT" ]; then
      "$VPNCTL" dns restore --in "$DNS_SNAPSHOT" --verify || \
        echo "warning: DNS did not restore; run: sudo $VPNCTL dns restore --in $DNS_SNAPSHOT" >&2
    fi

    # Resolver routes were pinned for the tunnel's lifetime; drop them so DNS
    # follows host routing again. Done here, not in the down script, so a
    # failed bring-up cleans up too.
    if [ -f "$STATE_DIR/dnsroutes" ]; then
      while IFS= read -r ns; do
        [ -n "$ns" ] && /sbin/route -n delete -inet "$ns" >/dev/null 2>&1 || true
      done < "$STATE_DIR/dnsroutes"
      rm -f "$STATE_DIR/dnsroutes"
    fi

    # The host is restored, so the next run must capture fresh state rather
    # than inheriting this run's values.
    rm -f "$IPV6_SNAPSHOT"
  else
    echo "warning: $VPNCTL missing, using the built-in teardown" >&2
    "$WG_QUICK" down "$CONF" 2>/dev/null || true
    /sbin/route -n delete -inet 0.0.0.0/1 2>/dev/null || true
    /sbin/route -n delete -inet 128.0.0.0/1 2>/dev/null || true
    /sbin/route -n delete -inet "$EXPECTED_IP" 2>/dev/null || true
    [ -f "$PIDFILE" ] && { kill "$(cat "$PIDFILE")" 2>/dev/null || true; rm -f "$PIDFILE"; }
    pkill -x wstunnel 2>/dev/null || true
    rm -f "$DNS_SNAPSHOT" "$IPV6_SNAPSHOT"
  fi
}

# macOS caches a failed lookup and keeps answering from that cache long after
# the cause is gone. Every DNS change is followed by a flush for that reason.
flush_dns() {
  dscacheutil -flushcache 2>/dev/null || true
  killall -HUP mDNSResponder 2>/dev/null || true
}

# set_tunnel_dns points every service at the resolver carried by the tunnel.
# It is called only after the handshake has been verified: doing it during
# `wg-quick up` is what broke resolution, because the resolver was switched to
# an address the tunnel could not yet reach.
set_tunnel_dns() {
  [ -f "$STATE_DIR/services.txt" ] || return 0
  while IFS= read -r s; do
    [ -n "$s" ] || continue
    networksetup -setdnsservers "$s" "$TUNNEL_DNS" 2>/dev/null || true
  done < "$STATE_DIR/services.txt"
  flush_dns
}

dns_resolves() {
  dscacheutil -q host -a name api.ipify.org 2>/dev/null | grep -q "ip_address"
}
