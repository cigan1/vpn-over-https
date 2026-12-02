#!/bin/sh
# Shared helpers for the macOS client scripts.
#
# Every wg command needs sudo: `wg show` cannot read a wireguard-go interface
# as a normal user, and a silent empty result there is what previously made
# down.sh skip the teardown and leave the split routes behind.
set -u

VPN_DIR="${VPN_DIR:-$HOME/.vpn-over-https}"
CONF="$VPN_DIR/macbook.conf"
STATE_DIR="$VPN_DIR/state"
PIDFILE="$STATE_DIR/wstunnel.pid"
DNS_SNAPSHOT="$STATE_DIR/dns.json"
IPV6_SNAPSHOT="$STATE_DIR/ipv6.tsv"
EXPECTED_IP="${EXPECTED_IP:-104.131.180.113}"
WG=/opt/homebrew/bin/wg
WG_QUICK=/opt/homebrew/bin/wg-quick
WSTUNNEL=/opt/homebrew/bin/wstunnel
VPNCTL="$VPN_DIR/bin/vpnctl"

die() { echo "error: $*" >&2; exit 1; }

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

vpn_received() {
  "$WG" show "$1" 2>/dev/null | sed -n 's/.*received: \([0-9]*\).*/\1/p'
}

# services lists macOS network services without the header line.
services() {
  networksetup -listallnetworkservices 2>/dev/null | tail -n +2 | sed 's/^\*//' | sed '/^$/d'
}

# ipv6_mode prints "automatic", "off" or "manual" for a service.
ipv6_mode() {
  networksetup -getinfo "$1" 2>/dev/null | awk -F': ' '/^IPv6:/{print tolower($2)}'
}
