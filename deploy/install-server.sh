#!/usr/bin/env bash
# vpn-over-https server bootstrap.
#
# Brings up: Caddy (TLS + static site) -> wstunnel (loopback) -> WireGuard (loopback) -> NAT.
# Idempotent: re-running rewrites configs but never regenerates existing keys.
#
# Requires: root, Ubuntu 22.04/24.04, a DNS A record already pointing at this host.
set -Eeuo pipefail

DOMAIN="${DOMAIN:-}"
[ -n "$DOMAIN" ] || { echo "set DOMAIN, e.g. DOMAIN=vpn.example.com $0" >&2; exit 2; }
WG_PORT="${WG_PORT:-51820}"
WS_PORT="${WS_PORT:-8081}"
WG_SUBNET="${WG_SUBNET:-10.66.0.0}"
WG_SERVER_IP="${WG_SERVER_IP:-10.66.0.1}"
WG_MTU="${WG_MTU:-1280}"
CADDY_VERSION="${CADDY_VERSION:-2.11.9}"
WSTUNNEL_VERSION="${WSTUNNEL_VERSION:-11.1.0}"
ETC=/etc/vpn-over-https
SITE_ROOT=/srv/vpn-site

log()  { printf '[vpn] %s\n' "$*"; }
fail() { printf '[vpn] ERROR: %s\n' "$*" >&2; exit 1; }

[[ $EUID -eq 0 ]] || fail "must run as root"

# --- preflight -------------------------------------------------------------
# Refuse if something unrelated already owns 80 or 443. This host also runs
# postfix; the check is deliberately narrow so it never touches port 25/587.
for port in 80 443; do
  if ss -H -ltn "sport = :$port" | grep -q .; then
    unit=$(ss -H -ltnp "sport = :$port" | grep -oE 'users:\(\("[^"]+"' | head -1 | cut -d'"' -f2)
    [[ "${unit}" == "caddy" ]] && continue
    fail "port $port is already bound by ${unit:-an unknown process}; refusing to continue"
  fi
done

ip link show eth0 >/dev/null 2>&1 || fail "expected a public interface named eth0"

log "installing packages"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq wireguard-tools iptables curl ca-certificates >/dev/null

# --- binaries --------------------------------------------------------------
if ! command -v caddy >/dev/null || [[ "$(caddy version 2>/dev/null | grep -oE 'v[0-9.]+' | head -1)" != "v${CADDY_VERSION}" ]]; then
  log "installing caddy ${CADDY_VERSION}"
  tmp=$(mktemp -d)
  curl -fsSL -o "$tmp/caddy.deb" \
    "https://github.com/caddyserver/caddy/releases/download/v${CADDY_VERSION}/caddy_${CADDY_VERSION}_linux_amd64.deb"
  dpkg -i "$tmp/caddy.deb" >/dev/null
  rm -rf "$tmp"
fi

if ! command -v wstunnel >/dev/null; then
  log "installing wstunnel ${WSTUNNEL_VERSION}"
  tmp=$(mktemp -d)
  curl -fsSL -o "$tmp/wstunnel.tar.gz" \
    "https://github.com/erebe/wstunnel/releases/download/v${WSTUNNEL_VERSION}/wstunnel_${WSTUNNEL_VERSION}_linux_amd64.tar.gz"
  tar -xzf "$tmp/wstunnel.tar.gz" -C "$tmp"
  install -m 0755 "$tmp/wstunnel" /usr/local/bin/wstunnel
  rm -rf "$tmp"
fi

# --- state -----------------------------------------------------------------
install -d -m 0700 "$ETC" "$ETC/keys"
install -d -m 0755 "$SITE_ROOT"

if [[ ! -f "$ETC/keys/server.key" ]]; then
  log "generating server key"
  umask 077
  wg genkey > "$ETC/keys/server.key"
  wg pubkey < "$ETC/keys/server.key" > "$ETC/keys/server.pub"
fi
[[ -f "$ETC/path-secret" ]] || { umask 077; openssl rand -hex 16 > "$ETC/path-secret"; }
# Everything below is served by an unprivileged user; drop the key-generation umask.
umask 022
PATH_SECRET=$(cat "$ETC/path-secret")
SERVER_PUB=$(cat "$ETC/keys/server.pub")

# --- wireguard -------------------------------------------------------------
log "writing wireguard config"
cat > /etc/wireguard/wg0.conf <<EOF
[Interface]
Address = ${WG_SERVER_IP}/24
ListenPort = ${WG_PORT}
MTU = ${WG_MTU}
PrivateKey = $(cat "$ETC/keys/server.key")
PostUp = sysctl -qw net.ipv4.ip_forward=1; iptables -C INPUT -i eth0 -p udp --dport ${WG_PORT} -j DROP 2>/dev/null || iptables -I INPUT -i eth0 -p udp --dport ${WG_PORT} -j DROP; iptables -C FORWARD -i wg0 -o eth0 -j ACCEPT 2>/dev/null || iptables -I FORWARD 1 -i wg0 -o eth0 -j ACCEPT; iptables -C FORWARD -i eth0 -o wg0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || iptables -I FORWARD 1 -i eth0 -o wg0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT; iptables -t nat -C POSTROUTING -s ${WG_SUBNET}/24 -o eth0 -j MASQUERADE 2>/dev/null || iptables -t nat -A POSTROUTING -s ${WG_SUBNET}/24 -o eth0 -j MASQUERADE
PostDown = iptables -D INPUT -i eth0 -p udp --dport ${WG_PORT} -j DROP 2>/dev/null || true; iptables -D FORWARD -i wg0 -o eth0 -j ACCEPT 2>/dev/null || true; iptables -D FORWARD -i eth0 -o wg0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || true; iptables -t nat -D POSTROUTING -s ${WG_SUBNET}/24 -o eth0 -j MASQUERADE 2>/dev/null || true
EOF
chmod 0600 /etc/wireguard/wg0.conf

# append peers from the peer store, so peers survive a rewrite of this file
if [[ -f "$ETC/peers.d/peers.conf" ]]; then
  cat "$ETC/peers.d/peers.conf" >> /etc/wireguard/wg0.conf
fi

# --- wstunnel --------------------------------------------------------------
log "writing wstunnel unit"
cat > /etc/systemd/system/wstunnel.service <<EOF
[Unit]
Description=wstunnel server (VPN over HTTPS transport)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
DynamicUser=yes
ExecStart=/usr/local/bin/wstunnel server --restrict-to 127.0.0.1:${WG_PORT} --restrict-http-upgrade-path-prefix ${PATH_SECRET} ws://127.0.0.1:${WS_PORT}
Restart=always
RestartSec=2
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ProtectHome=yes
CapabilityBoundingSet=
AmbientCapabilities=

[Install]
WantedBy=multi-user.target
EOF

# --- caddy -----------------------------------------------------------------
log "writing caddy config and site"
cat > /etc/caddy/Caddyfile <<EOF
{
	email ${ACME_EMAIL:-admin@example.com}
	admin off
}

${DOMAIN} {
	root * ${SITE_ROOT}

	tls {
		issuer acme {
			disable_http_challenge
		}
	}

	@tunnel path /${PATH_SECRET} /${PATH_SECRET}/*
	reverse_proxy @tunnel 127.0.0.1:${WS_PORT} {
		flush_interval -1
	}

	file_server
	header {
		Strict-Transport-Security "max-age=31536000; includeSubDomains"
		X-Content-Type-Options "nosniff"
		Referrer-Policy "no-referrer"
		-Server
	}
	log {
		output file /var/log/caddy/${DOMAIN}.log
		format json
	}
}
EOF

cat > "${SITE_ROOT}/index.html" <<'EOF'
<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Remote Access</title>
<meta name="viewport" content="width=device-width,initial-scale=1"></head>
<body style="font-family:system-ui,sans-serif;max-width:34rem;margin:12vh auto;padding:0 1.5rem;line-height:1.6;color:#1b1b1b">
<h1 style="font-size:1.4rem;font-weight:600">Remote Access</h1>
<p>This host provides secure remote access for authorised devices. There is no public content here.</p>
<p style="color:#666;font-size:.9rem">If you reached this page by mistake, you can safely close it.</p>
</body>
</html>
EOF

install -d -m 0755 /var/log/caddy
chown -R caddy:caddy /var/log/caddy 2>/dev/null || true

# --- start -----------------------------------------------------------------
log "starting services"
systemctl daemon-reload
systemctl enable --now wstunnel.service >/dev/null
wg-quick down wg0 2>/dev/null || true
systemctl enable wg-quick@wg0 >/dev/null
wg-quick up wg0
systemctl restart caddy
sleep 4

# --- verify ----------------------------------------------------------------
log "verifying"
systemctl is-active --quiet wstunnel && log "wstunnel: active" || fail "wstunnel failed to start"
systemctl is-active --quiet caddy    && log "caddy: active"    || fail "caddy failed to start"
ip link show wg0 >/dev/null && log "wireguard: up"              || fail "wireguard interface missing"

echo
log "server public key: ${SERVER_PUB}"
log "tunnel path secret: ${PATH_SECRET}"
log "endpoint: wss://${DOMAIN}:443"
