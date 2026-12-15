#!/bin/sh
# Upgrade an already connected Mac without bouncing the transport.
set -u
. "$(dirname "$0")/lib.sh"
need_root
valid_ipv4 "$EXPECTED_IP" && valid_ipv4 "$TUNNEL_DNS" &&
  [ "$EXPECTED_IP" != "$TUNNEL_DNS" ] || die "invalid VPN endpoint or tunnel resolver"
IFACE=$(vpn_iface) || die "no active tunnel for this profile; use vpn-up.sh to connect"
fix_live_dns "$IFACE" || die "DNS repair failed; check the messages above or run sudo $(dirname "$0")/vpn-down.sh"
