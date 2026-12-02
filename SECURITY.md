# Security policy

## Supported versions

This project is pre-release. Only the `main` branch is supported; there are no
backported fixes.

## Reporting a vulnerability

Report privately through GitHub's **Security → Report a vulnerability** form on
this repository. Do not open a public issue for a suspected vulnerability.

Please include: the affected file or component, the commit, what an attacker
can achieve, and the smallest reproduction you can produce.

This is a single-maintainer project, so no response time is promised. Reports
are triaged as they arrive, and a fix is released before any public write-up.

## Scope

In scope: the `vpnctl` binary, the client scripts, the menu bar widget, the
server bootstrap script, and the pf ruleset generator.

Out of scope: vulnerabilities in WireGuard, Caddy, `wstunnel`, or macOS itself —
report those upstream. Misconfiguration of a third-party server is also out of
scope.

## What this project cannot protect you from

A TLS-inspecting appliance can see that a long-lived WebSocket to one domain
exists. It cannot read inside the tunnel, but it can classify and block the
domain. Whether using this on a given network is permitted is your
responsibility, not a security property of the software.
