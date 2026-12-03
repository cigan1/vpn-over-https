# vpn-over-https

This project is a self-hosted VPN built for operators who have a Linux host and a Mac. Its
wire traffic is ordinary HTTPS on port 443. It exists to solve one problem: working from a network that
allows only HTTPS through a TLS-inspecting proxy and blocks VPN products by category.

**Status: working, pre-release.** The server stack and a manual macOS client are verified
end to end. The `vpnctl` CLI, the kill switch and the open-source release files are in
progress — see [Status](#status).

| | |
|---|---|
| **Audience** | One operator with a Linux host and a Mac, working from networks that only allow HTTPS |
| **Problem** | Port 443 through an inspecting proxy is the only egress, and commercial VPNs are blocked |
| **Outcome** | The Mac's traffic leaves through your own server, and the network in between sees one HTTPS connection to your domain |
| **Stack** | Caddy (TLS, ACME) → `wstunnel` (loopback) → WireGuard (loopback) → NAT |
| **Licence** | Apache-2.0 |

## Use this when

- You own a Linux host with a public IP and want a trusted egress from restrictive networks.
- The filter allows HTTPS on 443 and terminates TLS with its own CA.
- You want the endpoint on your own domain, with a real certificate.

## Not a fit when

- You need a multi-user product with a dashboard. This is one operator and CLI verbs.
- You are behind a state firewall that blocks by SNI and actively probes servers. A
  TLS-inspecting proxy and a national firewall need opposite designs; this targets the former.
- Your networks block all outbound traffic, including 443.
- You need split tunnelling, site-to-site, or mobile clients. All three are out of scope.

## How it works

```
Mac ──┬── WireGuard (utun, 10.66.0.2) ──┐
      └── wstunnel client ──────────────┤
                                        │  TLS on 443, optionally through an HTTP CONNECT proxy
                                        ▼
                     Caddy   vpn.example.com:443
                     ├── GET /            → static page, 200
                     ├── GET /anything    → 404, identical to an unknown path
                     └── upgrade /<secret> → 127.0.0.1:8081
                                        ▼
                     wstunnel server (restrict-to 127.0.0.1:51820)
                                        ▼
                     WireGuard wg0 10.66.0.0/24 on loopback → NAT → eth0
```

Four design notes that are not obvious and cost real debugging time:

- **DNS is switched after the handshake, never during it.** `wg-quick` sets the
  resolver during `up`, before the tunnel can carry a packet. Every lookup in
  that window fails, macOS caches the failure, and long-lived clients such as
  opencode keep failing with `getaddrinfo ENOTFOUND` long after the tunnel is
  healthy. The profile therefore sets no `DNS`, and the client points the
  resolver at the tunnel only once traffic is proven, then flushes the cache.

- **The transport must be built before WireGuard needs it.** `wstunnel` opens
  its TLS connection lazily, on the first datagram, and the first attempt on a
  restricted network times out for ten seconds before retrying. Whoever
  connects first pays that: measured at 14.5s and 18.9s for the first two
  connections to a new host, then 0.35s. The client runs with
  `--connection-min-idle` and waits for the pool during bring-up, which moved
  the first connection to 0.11s.
- **The leak guard is opt-in for a reason.** It has failed to arm three
  separate ways and once took the tunnel with it, so `vpn-up.sh` no longer arms
  it. The tunnel already fails closed while its interface exists; the guard only
  closes the window where the interface is gone but the host is still online.
  Treat `2 OF 3` in the widget as the accurate reading.
- **DNS must not depend on the tunnel to bootstrap.** Resolver addresses are
  pinned to the physical gateway for the tunnel's lifetime, and the resolver is
  switched only after the handshake. Without that, lookups fail during bring-up,
  macOS caches the failure, and clients hang long after the tunnel is healthy.
- The Caddy matcher must be **path only**. Adding `header Connection *Upgrade*` conditions
  silently returns 404 to `wstunnel`'s upgrade.
- `wg-quick` sets DNS on every network service and does not restore it on `wg-quick down`;
  three services were left on `1.1.1.1` after a verified run. Do not hand DNS to `wg-quick`.
- `wg-quick` adds a host route for the WireGuard endpoint. With a loopback endpoint that
  route points at the LAN gateway, and with catch-all `AllowedIPs` the tunnel's own TCP
  transport then loops and times out. The client must re-point `127.0.0.1` at `lo0` and pin
  the server IP to the physical gateway captured before the default route changes.

## Quickstart

Prerequisites: Ubuntu 22.04/24.04 with root or passwordless sudo, a DNS `A` record for the
endpoint pointing at the host, and inbound TCP 443 open at the provider firewall. Port 80 is
**not** required: certificates are issued with `tls-alpn-01` on 443.

```sh
DOMAIN=vpn.example.com sudo ./deploy/install-server.sh
```

The installer refuses to run if something else already owns 80 or 443, generates the server
key and path secret once, and is safe to re-run.

Expected output:

```
[vpn] wstunnel: active
[vpn] caddy: active
[vpn] wireguard: up

[vpn] server public key: <base64>
[vpn] tunnel path secret: <32 hex>
[vpn] endpoint: wss://vpn.example.com:443
```

Verify from anywhere:

```sh
curl -s -o /dev/null -w '%{http_code}\n' https://vpn.example.com/       # 200
curl -s -o /dev/null -w '%{http_code}\n' https://vpn.example.com/zzz    # 404
```

## macOS client

```sh
brew install wstunnel wireguard-tools wireguard-go

# The repository carries no deployment identity; the client reads it here.
mkdir -p ~/.vpn-over-https
cp config.example ~/.vpn-over-https/config
$EDITOR ~/.vpn-over-https/config   # ENDPOINT_DOMAIN and EXPECTED_IP
chmod 600 ~/.vpn-over-https/config
```

Create the peer on the server, then write a profile whose `Endpoint` is `127.0.0.1:51820`
and run the client beside it:

```sh
wstunnel client --tls-verify-certificate \
  -P "$(cat /etc/vpn-over-https/path-secret)" \
  -L 'udp://51820:127.0.0.1:51820?timeout_sec=0' \
  wss://vpn.example.com:443
```

The profile needs these lines, which [`client/macbook.conf.example`](client/macbook.conf.example)
documents — note the absence of `DNS`:

```ini
[Interface]
Address = 10.66.0.2/32
DNS = 1.1.1.1
MTU = 1280
PostUp = /sbin/route -n delete -inet 127.0.0.1 2>/dev/null || true; /sbin/route -n add -inet 127.0.0.1 -interface lo0; /sbin/route -n add -inet <server-ip> -gateway <captured-gateway>

[Peer]
PublicKey = <server public key>
AllowedIPs = 0.0.0.0/0
Endpoint = 127.0.0.1:51820
PersistentKeepalive = 25
```

`AllowedIPs` carries **IPv4 only**. The reference host has no IPv6 path, so `::/0` would
blackhole IPv6, and omitting it without a block would leak IPv6 outside the tunnel. The
kill switch will close that gap; until it exists, do not rely on this for IPv6 privacy.

## Security notes

- Under TLS inspection the appliance can see that a long-lived WebSocket to one domain
  exists. It cannot read inside it: WireGuard's keys are the real authentication.
- The path secret is visible to an inspecting proxy. It prevents the server being an open
  relay, nothing more. `--restrict-to 127.0.0.1:51820` makes a leaked secret nearly worthless.
- The VPN egress shares an IP with the host's mail server. Traffic that draws abuse reports
  can damage mail reputation.
- Mutual TLS cannot be used on inspected networks: the client certificate is presented to
  the appliance, which then connects without it.
- Whether using this on a given network is permitted is your responsibility.

## Status

| Piece | State |
|---|---|
| Server stack (Caddy, wstunnel, WireGuard, NAT) | Working, verified |
| ACME over `tls-alpn-01` with port 80 closed | Working, verified |
| Probe resistance (`404` on the secret path) | Working, verified |
| Full-tunnel IPv4 egress from macOS | Working, verified |
| `vpnctl` CLI (Go) | `ruleset`, `dns save/restore`, `teardown`, `version` — tested |
| DNS snapshot and exact restore | Implemented and tested |
| Teardown that cannot strand the host | Implemented, unit tested, mutation checked |
| IPv6 leak | Blocked by pf rule and by disabling IPv6 per service while up |
| pf leak guard | **Off by default and experimental.** The ruleset is generated and tested, but arming it has failed repeatedly under a live tunnel; `KILL_SWITCH=1` opts in |
| DNS and IPv6 restored exactly, verified by read-back | Working, verified on a real Mac |
| macOS menu bar widget | Working — lives only while the tunnel is up |
| Community files, CI, Scorecard | `LICENSE`, `MAINTAINERS.md` |

## One command

```sh
sudo vpnctl up      # connect: transport, WireGuard, DNS, egress check
sudo vpnctl down    # disconnect and restore the host
vpnctl status       # state, throughput, egress, guards
```

Run from `~/.vpn-over-https/bin/vpnctl`, or with `VPN_DIR` set when the scripts
live elsewhere. `up` and `down` are the same code paths the shell scripts run;
`vpnctl` dispatches to them so there is one surface to remember.

## Managing peers

Peers live in a config file, not in hand-edited WireGuard text:

```sh
# first enrolment on a host also initialises the deployment config
sudo bin/vpnctl peer add macbook --config /etc/vpn-over-https/config.json \
  --out /tmp --domain vpn.example.com --path-secret "$(cat /etc/vpn-over-https/path-secret)"

sudo bin/vpnctl peer list   --config /etc/vpn-over-https/config.json
sudo bin/vpnctl peer revoke macbook --config /etc/vpn-over-https/config.json
```

The generated profile is written `0600` and the private key never reaches
stdout. Revoking keeps the record so a reappearing key is recognisable, and the
rendered server config stops including it:

```sh
sudo bin/vpnctl render wireguard --private-key /etc/vpn-over-https/keys/server.key
sudo bin/vpnctl render caddy --acme-email admin@example.com
```

## Menu bar widget

A SwiftUI menu bar app showing tunnel state, uptime, throughput, egress
verification and leak-guard status, in the same card layout as the quota widget.

```sh
./scripts/install-widget.sh
```

No root and no daemon: the app runs a bundled `vpnctl status`, which reads
`netstat -ib` and `ifconfig`, both readable by any user. `vpn-up.sh` opens it
and `vpn-down.sh` quits it, so the widget exists only while the tunnel does.

## Development

```sh
go vet ./...
go test ./... -count=1
for f in client/*.sh scripts/*.sh deploy/*.sh; do sh -n "$f"; done
(cd macos/VPNWidget && swift build -c release)
```

`go test ./...` includes `internal/compliance`, which is this repository's release
gate: required community files, a pinned action in every workflow, no
`write-all` permission, no tracked secret-shaped file, and no README verb the CLI
does not implement.

## Support

Bugs and questions go to GitHub issues; vulnerabilities go through
[SECURITY.md](SECURITY.md). There is no support contract and no response-time
promise. See [SUPPORT.md](SUPPORT.md) for what to include.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Every fix needs a test that fails before
it, and pull requests are gated by the compliance tests above.

## Documentation

- [`docs/prd/vpn-over-https.md`](docs/prd/vpn-over-https.md) — the clarified spec, decision log and assumptions
- [`tdd/vpn-over-https.tdd.yaml`](tdd/vpn-over-https.tdd.yaml) — 16 requirements, 52 scenarios

## Licence

Apache-2.0. See [`LICENSE`](LICENSE).
