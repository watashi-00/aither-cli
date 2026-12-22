# aither-cli

Observe a running [Aither](https://github.com/watashi-00/Aither) service
from the terminal: health, readiness, operation metrics, and chat
streams, with a live dashboard.

The CLI is **read-only by design** toward the service. It connects to
the service mode and receives state and events; it never sends
configuration or admin requests. Configuration and extension
management over the service are a future step, after the admin auth
design in
[watashi-00/Aither#206](https://github.com/watashi-00/Aither/issues/206).
The one local exception is `aither extension scaffold`, which only
creates new files on disk and never contacts the service.

## Quickstart

```sh
go build -o aither ./cmd/aither

# Open the harness: banner, tabs, live state. Offline is a state
# inside the interface, not an exit; it reconnects on its own.
./aither

# Scriptable forms stay available:
./aither doctor               # checks with latency and fix hints
./aither doctor --deep        # plus a minimal chat round trip
./aither status --plain       # one snapshot, no dashboard
./aither status --json        # machine-readable snapshot
./aither chat "What is Aither?"
./aither extension scaffold ./my-extension --name my-extension
./aither extension check ./my-extension
./aither extension check ./my-extension --runtime-compatibility 2
./aither devkit list --pr 270
./aither devkit download js-linux-x64 --pr 270
./aither devkit download --all --pr 270
echo "What is Aither?" | ./aither chat --json
```

The harness has three tabs, uplink style: **Overview** (service state,
ping waveform, sequential checks with `r` to rerun, issues), **Metrics**
(request counters by route and status, chat operations, in-flight,
busy rejections, auto-refresh), and **Chat** (prompt with the answer
streaming in). Navigate with arrows or `j`/`k`, switch tabs with `tab`,
`shift+tab`, `1`-`3`, `?` opens help, `q` quits. Chat starts in
navigation mode; `enter` or `i` starts typing, `enter` sends, and `esc`
returns to navigation.

## Configuration

| Flag | Env | Default | Meaning |
| --- | --- | --- | --- |
| `--url` | | `http://127.0.0.1:8080` | service base URL |
| `--token` | `AITHER_TOKEN` | | bearer token, when the service requires one |
| `--plain` | | | styled report without the dashboard |
| `--json` | | | machine-readable JSON output |
| `--no-color` | | | disable ANSI color |

The service binds loopback by default and requires the `Host` to be
`localhost`, `127.0.0.1`, or `[::1]` with the exact service port. In
Docker deployments a bearer token is required unless
`AITHER_SERVICE_ALLOW_NO_AUTH=1` is explicitly set.

## Commands

- `aither devkit list [--pr N] [--version TEXT] [--query TEXT]
  [--state open|closed|all]`: recent pull request devkits from GitHub
  Packages, joined with pull request title, author, state, and head
  commit. A version such as `0.7.0-pr.270.abcdef012345` names the base
  release, pull request, and commit it was built from.
- `aither devkit download [ID...|--all] --pr N [--version TEXT]`:
  download one devkit, several, or every published devkit for the
  selection. Pull request devkits are unmerged code, so the CLI shows
  author and commit first, verifies npm integrity or the Maven SHA-256
  sidecar, verifies metadata embedded in the artifact, and records the
  verified SHA-256 in `metadata.json` next to the file.
- `aither devkit retention`: dry run of the cleanup policy. Keep the
  newest build per devkit for open pull requests, mark superseded
  builds after 7 days, and mark the last build of a closed or merged
  pull request after 14 days. It never deletes. The full publishing
  contract is in [docs/devkits.md](docs/devkits.md).
- `aither doctor [--deep]`: development prerequisites first, then the
  service. Git must be installed with `user.name` and `user.email`
  configured, and `gh` must be installed and authenticated to
  github.com; contributing to Aither assumes both. The doctor also
  warns when the active gh token lacks the `read:packages` scope used
  by GitHub Packages devkits. Service checks cover reachability,
  health, readiness, auth, and metrics, each with latency and a fix
  hint. Exit code is non-zero when an essential check fails. Readiness
  problems warn without failing, since the service is up but a provider
  is not.
- `aither` with no subcommand, or `aither status [--interval 2s]`:
  the bubbletea harness polling `/healthz`, `/readyz`, and `/metrics`.
  The service exposes request counters by route and status, chat
  operation counters, an in-flight gauge, and busy rejections. It
  exposes no latency histogram or uptime, so the CLI does not invent
  them. `--plain` and `--json` print one snapshot instead.
- `aither chat [prompt]`: one prompt to `/v1/chat/stream`, deltas
  printed as they arrive, `--json` for the structured final response.
- `aither extension scaffold PATH [--name NAME] [--version VERSION]
  [--aither-version VERSION] [--compatibility N]`: create an extension
  whose manifest declares three independent versions: the extension
  version, the Aither release it was created or updated against, and
  the extension compatibility contract. Compatibility only moves when
  an existing extension API changes or is removed; adding API does not
  move it.
- `aither extension check [PATH] [--runtime-compatibility N]`: read
  `manifest.lua` as data, without executing it. When the runtime
  compatibility contract passes the declared one, the extension is
  deprecated but still supported and the command exits successfully.
  Only an invalid manifest or a future compatibility contract fails.
- `aither version`: print the CLI version.

## Links

- Aither runtime: https://github.com/watashi-00/Aither
- Project site: https://aither-site.pages.dev
- Service mode guide: https://aither-site.pages.dev/docs/service

Apache-2.0.
