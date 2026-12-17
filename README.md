# vpn-over-https

[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/cigan1/vpn-over-https/badge)](https://scorecard.dev/viewer/?uri=github.com/cigan1/vpn-over-https)
[![PR validation](https://github.com/cigan1/vpn-over-https/actions/workflows/pr-validation.yml/badge.svg?branch=main)](https://github.com/cigan1/vpn-over-https/actions/workflows/pr-validation.yml)
[![Release](https://img.shields.io/github/v/release/cigan1/vpn-over-https)](https://github.com/cigan1/vpn-over-https/releases)
[![License](https://img.shields.io/github/license/cigan1/vpn-over-https)](LICENSE)

This project is a self-hosted VPN built for operators who have a Linux host and a Mac. Its
wire traffic is ordinary HTTPS on port 443. It exists to solve one problem: working from a network that
allows only HTTPS through a TLS-inspecting proxy and blocks VPN products by category.

This is v0.1.0, a pre-release. The server stack and the macOS client scripts are
verified end to end on a real Mac, and `vpnctl up`/`down` run those same scripts. The pf leak guard exists but is off by default
because it is not yet reliable. See [Status](#status).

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
- **Wi-Fi resolver routes are temporary.** A `/32` route to `1.1.1.1` takes
  precedence over both WireGuard `/1` routes, even when macOS says it uses
  the VPN resolver. After bootstrap the client removes its temporary routes,
  checks the resolver's actual interface, makes a fresh DNS query and verifies
  HTTPS egress after the switch. If these checks fail, it tears down the VPN.
  The transport dials the pinned IP with the configured TLS name and HTTP Host
  so reconnects do not need DNS through a broken tunnel.
- **Changing networks disconnects the VPN.** The tunnel's `/1` routes outlive
  the network they were built on. After a Wi-Fi switch the transport's source
  address is gone and the server route still names the old gateway, so every
  packet goes into a tunnel that cannot reach the server and nothing loads.
  `vpn-up.sh` therefore starts `vpnctl netwatch`, which reads the default route,
  the server route and the Mac's addresses on that interface every two seconds.
  Once a route has left the network the tunnel was built on, or the address the
  tunnel started from is gone, for three readings, it runs `vpn-down.sh` and
  posts a notification. The address check catches a switch between two networks
  that use the same gateway address, which most home routers do. Plugging in
  Ethernet while Wi-Fi stays up also moves the default route, so that
  disconnects too. Traffic then leaves directly until you reconnect. While
  the kill switch is armed the watch stays off, so leaving the network keeps
  traffic blocked instead. The watch logs to `state/netwatch.log`.
- The Caddy matcher must be **path only**. Adding `header Connection *Upgrade*` conditions
  silently returns 404 to `wstunnel`'s upgrade.
- `wg-quick` sets DNS on every network service and does not restore it on `wg-quick down`;
  three services were left on `1.1.1.1` after a verified run. Do not hand DNS to `wg-quick`.
- Keep `wg-quick` out of routing. It adds a host route for the WireGuard endpoint, and with
  a loopback endpoint that route sends `127.0.0.1` to the LAN gateway. It also starts a route
  monitor that adds the route again through the new gateway each time the gateway changes.
  A `PostUp` that re-points `127.0.0.1` at `lo0` therefore lasts until the first network
  change; on 2026-12-16 loopback stayed broken after a Wi-Fi switch until the route was
  deleted by hand. The profile sets `Table = off`, and `vpn-up.sh` refuses one without it.
  `vpn-up.sh` pins the server IP to the physical gateway captured before the routes change,
  then adds `0.0.0.0/1` and `128.0.0.0/1` on the tunnel interface itself.
- `wg-quick` needs bash 4. Its `#!/usr/bin/env bash` finds macOS's bash 3.2 under any PATH
  without `/opt/homebrew/bin`, and the network watch runs `vpn-down.sh` with such a PATH.
  `wg-quick down` exited at once, its error went to `/dev/null`, and wireguard-go and the
  route monitor kept running after a teardown that logged `disconnected`. The scripts run
  wg-quick through `/opt/homebrew/bin/bash`. The teardown's `vpnctl wgdown` step then checks
  that the interface and the monitor are gone, and names whichever one is still running.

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

# Client scripts and the CLI, from a checkout of this repository.
cp client/lib.sh client/vpn-up.sh client/vpn-down.sh client/vpn-fix-dns.sh ~/.vpn-over-https/
mkdir -p ~/.vpn-over-https/bin
go build -o ~/.vpn-over-https/bin/vpnctl ./cmd/vpnctl

# So that `sudo vpnctl` works. sudo does not search directories you add to PATH.
sudo ln -sf ~/.vpn-over-https/bin/vpnctl /usr/local/bin/vpnctl
```

The client also expects these files in `~/.vpn-over-https`: `macbook.conf` (the
WireGuard profile below), `macbook.key` (its private key, one line), and `secret` (the
tunnel path secret the server installer printed). Make each `chmod 600`.

Create the peer on the server, then write a profile whose `Endpoint` is `127.0.0.1:51820`
and run the client beside it:

```sh
wstunnel client --tls-verify-certificate \
  -P "$(cat /etc/vpn-over-https/path-secret)" \
  -L 'udp://51820:127.0.0.1:51820?timeout_sec=0' \
  wss://vpn.example.com:443
```

The profile needs these lines, which [`client/macbook.conf.example`](client/macbook.conf.example)
documents. It has no `DNS` line, and `vpn-up.sh` will not start without `Table = off`:

```ini
[Interface]
Address = 10.66.0.2/32
MTU = 1280
Table = off

[Peer]
PublicKey = <server public key>
AllowedIPs = 0.0.0.0/0
Endpoint = 127.0.0.1:51820
PersistentKeepalive = 25
```

`AllowedIPs` carries **IPv4 only**. The reference host has no IPv6 path, so `::/0` would
blackhole IPv6, and omitting it without a block would leak IPv6 outside the tunnel.
`vpn-up.sh` switches IPv6 off on every network service while the tunnel is up and restores
each service's setting afterwards.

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
| `vpnctl` CLI (Go) | `up`, `down`, `status`, `record`, `peer`, `render`, `dns`, `teardown`, `netwatch`, `leakguard`, `ruleset`, `wgstat`, `version`; unit tested |
| DNS snapshot and exact restore | Implemented and tested |
| Teardown that cannot strand the host | Implemented, unit tested, mutation checked |
| Disconnect on a network change | Implemented; unit tested and mutation checked against real route output, and run end to end as root in a Linux container with a scripted routing table; not yet observed through a live Wi-Fi switch |
| IPv6 leak | Blocked by disabling IPv6 per service while up (and by pf when the guard is armed) |
| pf leak guard | **Off by default and experimental.** The ruleset is generated and tested, but arming it has failed repeatedly under a live tunnel; `KILL_SWITCH=1` opts in |
| DNS and IPv6 restored exactly, verified by read-back | Working, verified on a real Mac |
| macOS menu bar widget | Working — lives only while the tunnel is up |
| Community files, CI, Scorecard | All present; CI, CodeQL and Scorecard run on every change to `main` |

## One command

```sh
sudo vpnctl up      # connect: transport, WireGuard, DNS, egress check
sudo vpnctl down    # disconnect and restore the host
vpnctl status       # state, throughput, egress, guards
```

`vpnctl` finds the scripts one directory above its real location, so the
`/usr/local/bin` symlink from the install step works. Set `VPN_DIR` when the scripts
live elsewhere. `up` and `down` are the same code paths the shell scripts run;
`vpnctl` dispatches to them so there is one surface to remember.

## Green indicator, no internet

If you upgraded the scripts with the tunnel already running, repair the
previous client's DNS routes without disconnecting:

```sh
sudo ~/.vpn-over-https/vpn-fix-dns.sh
```

This checks the active profile and removes only recorded resolver host routes
that still point at the saved gateway. It checks DNS and HTTPS through the VPN
and restores the removed routes if verification fails. New connections do
this handoff automatically. The widget's **DNS via tunnel** check now uses
the actual route, not just the configured DNS address.

Start the recorder **before connecting**, from the checkout on the Mac. It
builds its own copy of `vpnctl` with Go, asks for sudo to read WireGuard and
pf, and returns after saving the first sample. It works with an existing client
install. Pass the client directory as an argument if it differs from the default.

```sh
./scripts/record-vpn.sh
cd ~/.vpn-over-https
sudo ./vpn-up.sh
# Try the failing app for 20–30 seconds. You can disconnect at any time:
sudo ./vpn-down.sh
```

The recorder runs independently for five minutes, sampling every five seconds.
It does **not** disconnect the VPN. Allow ten seconds after disconnecting to
capture recovery. The printed path under `qa-results/` holds a private, local
text log. Read it with `less` even if the connection is still down. It includes
IP addresses, but omits keys, proxy URLs, response bodies and raw process logs.

Compare the samples before, during and after the outage:

- `ipify` and `apple` make fresh IPv4 HTTPS requests without an HTTP proxy.
  `fixed` repeats the ipify request using the first working server IP, keeping
  TLS verification. If `fixed` works and the others report `curl=6`, check DNS.
  `direct_tunnel_dns` queries the configured resolver when macOS lists it,
  so a cached lookup cannot hide an unreachable resolver.
- With the VPN up, `low` and `high` (routes to 66.0.0.1 and 151.101.1.69)
  should both use the WireGuard `utun`. `endpoint` should use the physical
  network and `loopback` should use `lo0`. Compare `dns` with `resolvers`:
  a resolver pinned to the physical gateway bypasses the VPN and may be
  unreachable there.
- If `tx` grows while `rx` stops and `handshake_age` climbs, check
  `established443` (wstunnel's sockets) and `endpoint_tcp443` (a new TCP
  connection). If both HTTPS checks work, compare the failing app's proxy
  settings and destination with these direct checks.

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
Egress verification is cached for up to 15 seconds. A failed refresh clears the
previous verification and shows `UNKNOWN`. Run `./scripts/install-widget.sh`
to update the widget's bundled probe after upgrading.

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
