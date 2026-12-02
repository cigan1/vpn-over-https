# Support

This is a single-maintainer project with no support contract.

- **Bugs and feature requests:** open a GitHub issue using one of the templates.
- **Security reports:** follow [SECURITY.md](SECURITY.md), never a public issue.
- **Usage questions:** open an issue labelled `question`.

There is no chat channel, no SLA, and no guarantee that a given macOS version,
network, or proxy will work. The README states what has been verified.

Before opening an issue, run:

```sh
go test ./...
./client/bin/vpnctl status --state "$HOME/Library/Application Support/VPNWidget"
```

and include the output with secrets removed.
