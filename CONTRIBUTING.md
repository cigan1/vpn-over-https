# Contributing

## Requirements

- Go 1.24 or newer
- macOS 14 or newer for the widget (`swift build`)
- `sh`, not `bash`, for anything in `client/` and `scripts/`

## Before you open a pull request

```sh
go vet ./...
go test ./... -count=1
for f in client/*.sh scripts/*.sh deploy/*.sh; do sh -n "$f"; done
(cd macos/VPNWidget && swift build -c release)
```

`go test ./...` includes `internal/compliance`, which enforces this repository's
release gate: required community files exist, every GitHub Action is pinned to a
commit SHA, no workflow grants `write-all`, and no secret-shaped file is tracked.
A pull request that breaks any of those fails on purpose.

## Style

- Go: standard library first, table-driven tests, and errors that name the file
  or value at fault.
- Shell: POSIX `sh`, `set -u`, and no word-splitting over names that can contain
  spaces. `# "Thunderbolt Bridge"` is a service name, not two services.
- Comments explain *why* a thing is done. The code already says what it does.

## Tests

Every fix needs a test that fails before it and passes after. If the behaviour is
a shell script, test the Go function that generates its input rather than the
script itself, and keep the script thin.

## Pull requests

- One concern per pull request.
- Describe the failure you observed, not just the change.
- Include the command you ran and its output when the change is behavioural.
- Do not commit build output, `.build/`, or generated snapshots.

## Commit messages

Use a `type: summary` subject line (`feat`, `fix`, `docs`, `chore`, `test`).
The body should say what was broken and how it was observed.
