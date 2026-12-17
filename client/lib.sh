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
DNS_ROUTES="$STATE_DIR/dnsroutes"
IPV6_SNAPSHOT="$STATE_DIR/ipv6.tsv"
NETWATCH_PID="$STATE_DIR/netwatch.pid"
NETWATCH_LOG="$STATE_DIR/netwatch.log"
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
# wg-quick needs bash 4. Its "#!/usr/bin/env bash" finds macOS's bash 3.2
# under any PATH without /opt/homebrew/bin, such as the one the network watch
# gives vpn-down.sh, and it then exits before doing anything. Always run it
# through Homebrew's bash, which wireguard-tools installs.
WG_BASH=/opt/homebrew/bin/bash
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
    # Older clients reject key-prefixed handshakes and emit no counters.
    received=$("$VPNCTL" wgstat --iface "$1" 2>/dev/null | sed -n 's/^received=\([0-9]*\).*/\1/p')
    if [ -n "$received" ]; then echo "$received"; return 0; fi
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

valid_ipv4() {
  printf '%s\n' "$1" | awk -F. '
    NR != 1 || NF != 4 {exit 1}
    {for (i=1; i<=4; i++) if ($i !~ /^(0|[1-9][0-9]?[0-9]?)$/ || $i > 255) exit 1}'
}

system_resolvers() {
  scutil --dns 2>/dev/null | awk '$1 ~ /^nameserver\[[0-9]+\]$/ && $2==":" {print $3}' | sort -u
}

# Keep current resolvers reachable only while WireGuard bootstraps. A failed
# add (particularly EEXIST) does not make another process's route ours.
pin_bootstrap_dns() {
  [ ! -s "$DNS_ROUTES" ] || return 1
  for ns in $(system_resolvers); do
    valid_ipv4 "$ns" || continue
    [ "$ns" != "$EXPECTED_IP" ] || continue
    case "$ns" in 127.*) continue ;; esac
    before=$("$ROUTE" -n get "$ns" 2>/dev/null) || continue
    if printf '%s\n' "$before" | grep -q 'flags:.*HOST'; then continue; fi
    if "$ROUTE" -n add -inet -host "$ns" -gateway "$1" >/dev/null 2>&1; then
      printf '%s\n' "$ns" >> "$DNS_ROUTES" || {
        "$ROUTE" -n delete -inet -host "$ns" -gateway "$1" >/dev/null 2>&1 || true
        return 1
      }
    fi
  done
}

# Existing clients also use the one-IP-per-line file. Never remove a default,
# connected subnet, endpoint or replacement route after a network change.
release_dns_routes() {
  removed_dns=""
  [ -s "$DNS_ROUTES" ] || return 0
  dns_gateway=$(cat "$STATE_DIR/gateway") || return 1
  valid_ipv4 "$dns_gateway" || return 1
  while IFS= read -r ns; do
    valid_ipv4 "$ns" || return 1
    [ "$ns" != "$EXPECTED_IP" ] || continue
    case "$ns" in 127.*) continue ;; esac
    current=$("$ROUTE" -n get "$ns" 2>/dev/null) || return 1
    if printf '%s\n' "$current" | awk -v ip="$ns" -v gw="$dns_gateway" '
      $1=="destination:" && $2==ip {exact=1}
      $1=="gateway:" && $2==gw {gateway=1}
      $1=="flags:" && /HOST/ && /STATIC/ {host=1}
      END {exit !(exact && gateway && host)}'; then
      "$ROUTE" -n delete -inet -host "$ns" -gateway "$dns_gateway" >/dev/null || return 1
      removed_dns="$removed_dns $ns"
    fi
  done < "$DNS_ROUTES"
}

cleanup_dns_routes() {
  release_dns_routes && rm -f "$DNS_ROUTES"
}

# start_netwatch IFACE GATEWAY disconnects the VPN when the Mac leaves the
# network the tunnel was built on. Left up, the tunnel's /1 routes outlive that
# network: after a Wi-Fi switch every packet goes into a transport that can no
# longer reach the server, and nothing loads until vpn-down.sh runs.
start_netwatch() {
  stop_netwatch
  "$VPNCTL" netwatch --state "$STATE_DIR" --endpoint "$EXPECTED_IP" \
    --iface "$1" --gateway "$2" </dev/null >"$NETWATCH_LOG" 2>&1 &
  echo $! > "$NETWATCH_PID"
  sleep 1
  if kill -0 "$(cat "$NETWATCH_PID")" 2>/dev/null; then
    echo "network watch: disconnects if this Mac leaves $1 via $2"
    return 0
  fi
  rm -f "$NETWATCH_PID"
  echo "warning: network watch did not start; a network change will leave the tunnel dead" >&2
  tail -3 "$NETWATCH_LOG" >&2
  return 1
}

# stop_netwatch stops the watcher the pidfile names, but only if that pid is
# still a watcher: a recycled pid must not be killed. The watcher gives up its
# pidfile before it runs vpn-down.sh, and never stops itself through its child.
stop_netwatch() {
  nw_pid=$(cat "$NETWATCH_PID" 2>/dev/null)
  rm -f "$NETWATCH_PID"
  case "$nw_pid" in ''|*[!0-9]*) return ;; esac
  [ "$nw_pid" != "$PPID" ] || return
  if ps -p "$nw_pid" -o command= 2>/dev/null | grep -q 'vpnctl netwatch'; then
    kill "$nw_pid" 2>/dev/null
  fi
}

# wait_for_ipv4 reports whether plain IPv4 works after a teardown. A Wi-Fi
# switch can leave the new network still joining when the routes are already
# back, and one eight-second probe then calls a healthy host broken. Give it
# about half a minute, and say which part is missing if it never answers.
wait_for_ipv4() {
  for attempt in 1 2 3; do
    if curl -4 -s --max-time 8 https://api.ipify.org >/dev/null 2>&1; then
      echo "IPv4: restored"
      return 0
    fi
    [ "$attempt" -eq 3 ] || sleep 3
  done
  if ! "$ROUTE" -n get default >/dev/null 2>&1; then
    echo "IPv4: no default route; the network may still be joining. Run this again once Wi-Fi is connected." >&2
  elif ! dscacheutil -q host -a name api.ipify.org 2>/dev/null | grep -q '^ip_address'; then
    echo "IPv4: STILL BROKEN - the default route is up, but DNS lookups fail" >&2
  else
    echo "IPv4: STILL BROKEN - the default route is up, but HTTPS does not connect" >&2
  fi
  return 1
}

# teardown_now restores the host. Used by the down path and by every failure
# path in the up script, so a failed start cannot leave DNS or IPv6 altered.
teardown_now() {
  # A watcher left running would tear down the next session.
  stop_netwatch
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

    # The host is restored, so the next run must capture fresh state rather
    # than inheriting this run's values.
    rm -f "$IPV6_SNAPSHOT"
  else
    echo "warning: $VPNCTL missing, using the built-in teardown" >&2
    "$WG_BASH" "$WG_QUICK" down "$CONF" || true
    /sbin/route -n delete -inet 0.0.0.0/1 2>/dev/null || true
    /sbin/route -n delete -inet 128.0.0.0/1 2>/dev/null || true
    /sbin/route -n delete -inet "$EXPECTED_IP" 2>/dev/null || true
    [ -f "$PIDFILE" ] && { kill "$(cat "$PIDFILE")" 2>/dev/null || true; rm -f "$PIDFILE"; }
    pkill -x wstunnel 2>/dev/null || true
    rm -f "$DNS_SNAPSHOT" "$IPV6_SNAPSHOT"
  fi
  cleanup_dns_routes || echo "warning: could not remove bootstrap DNS routes; see $DNS_ROUTES" >&2
  flush_dns
}

# macOS caches a failed lookup and keeps answering from that cache long after
# the cause is gone. Every DNS change is followed by a flush for that reason.
flush_dns() {
  dscacheutil -flushcache 2>/dev/null || true
  killall -HUP mDNSResponder 2>/dev/null || true
}

# route_into_tunnel IFACE sends all IPv4 into the tunnel with two /1 routes,
# which win over the default route without replacing it. The profile sets
# Table = off, so wg-quick adds no routes of its own. Left to wg-quick, the
# routes came with a route monitor that re-added a host route for the
# endpoint, 127.0.0.1, through the current gateway whenever the gateway
# changed, sending loopback to the Wi-Fi router. A /1 left by an earlier
# session is replaced, not treated as a conflict: the teardown removes both
# unconditionally, so they are always ours.
route_into_tunnel() {
  for net in 0.0.0.0/1 128.0.0.0/1; do
    "$ROUTE" -n delete -inet "$net" >/dev/null 2>&1 || true
    "$ROUTE" -n add -inet "$net" -interface "$1" >/dev/null || return 1
  done
}

# set_tunnel_dns points every service at the resolver carried by the tunnel.
# It is called only after the handshake has been verified: doing it during
# `wg-quick up` is what broke resolution, because the resolver was switched to
# an address the tunnel could not yet reach.
set_tunnel_dns() {
  [ -s "$STATE_DIR/services.txt" ] || return 1
  while IFS= read -r s; do
    [ -n "$s" ] || continue
    networksetup -setdnsservers "$s" "$TUNNEL_DNS" || return 1
  done < "$STATE_DIR/services.txt"
  flush_dns
}

# A cached host lookup is not evidence that a resolver can answer through
# WireGuard. Check routing before sending a question, then bypass the cache.
probe_tunnel_dns() {
  dns_iface=$("$ROUTE" -n get "$TUNNEL_DNS" 2>/dev/null | awk '/interface:/{print $2}')
  if [ "$dns_iface" != "$1" ]; then
    echo "DNS route for $TUNNEL_DNS uses ${dns_iface:-no interface}, expected $1" >&2
    return 1
  fi
  if ! dig -4 +short +tries=2 +time=3 "@$TUNNEL_DNS" api.ipify.org A |
       grep -Eq '^([0-9]+\.){3}[0-9]+$'; then
    echo "DNS: no answer from $TUNNEL_DNS on $1" >&2
    return 1
  fi
  # Cloudflare can also tell us which public IP the DNS query came from.
  case "$TUNNEL_DNS" in
    1.1.1.1|1.0.0.1)
      source_ip=$(dig -4 +short +tries=2 +time=2 "@$TUNNEL_DNS" whoami.cloudflare CH TXT |
                  sed -n 's/^"\([0-9.]*\)"$/\1/p')
      if [ -n "$source_ip" ] && [ "$source_ip" != "$EXPECTED_IP" ]; then
        echo "DNS: resolver sees a different public IP than the VPN exit" >&2
        return 1
      fi
      [ -z "$source_ip" ] || echo "dns: Cloudflare confirmed the VPN exit IP"
      ;;
  esac
}

verify_system_dns() {
  for attempt in 1 2 3; do
    [ "$(system_resolvers)" = "$TUNNEL_DNS" ] && return 0
    [ "$attempt" -eq 3 ] || sleep 1
  done
  echo "DNS: macOS is not using $TUNNEL_DNS exclusively" >&2
  return 1
}

activate_tunnel_dns() {
  cleanup_dns_routes && probe_tunnel_dns "$1" && set_tunnel_dns && verify_system_dns
}

# Repair a session started by an older client without touching its interface,
# DNS settings or restore snapshots. Roll back only the routes removed here.
fix_live_dns() (
  verify_system_dns || exit 1
  removed_dns=""
  trap '
    for ns in $removed_dns; do
      "$ROUTE" -n add -inet -host "$ns" -gateway "$dns_gateway" >/dev/null ||
        echo "warning: could not restore the route to $ns" >&2
    done
    flush_dns
  ' EXIT
  trap 'exit 1' HUP INT TERM
  release_dns_routes || exit 1
  flush_dns
  probe_tunnel_dns "$1" && verify_system_dns || exit 1
  observed=$(curl -q -4 -fsS --noproxy '*' --max-time 12 https://api.ipify.org) || exit 1
  [ "$observed" = "$EXPECTED_IP" ] || exit 1
  rm -f "$DNS_ROUTES" || exit 1
  trap - EXIT HUP INT TERM
  echo "OK - DNS ($TUNNEL_DNS) via $1 and VPN IPv4 egress verified"
)
