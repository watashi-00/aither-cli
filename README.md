# aither-cli

The development CLI for [Aither](https://github.com/watashi-00/Aither):
pull request devkits from GitHub Packages, extension scaffolding,
compatibility checks and official extension installs, service
observation, and doctor checks for git,
gh, and the service.

Service observation is read-only. The CLI never sends configuration
or admin requests to the service. Local actions are explicit: download
a selected devkit after checksum verification, scaffold a new
extension without overwriting files, or install an official extension
after verifying every indexed file checksum.

## Quickstart

```sh
go build -o aither ./cmd/aither

# Open the development harness on Devkits.
./aither

# Commands mirror the tabs:
./aither devkit                  # Devkits tab
./aither devkit list --pr 270
./aither devkit download js-linux-x64 --pr 270
./aither devkit download --all --pr 270
./aither extension               # Extensions tab
./aither extension scaffold ./my-extension --name my-extension
./aither extension check ./my-extension
./aither extension list --official
./aither extension install metrics
./aither extension list
./aither status                  # Service: Overview, Metrics, Chat
./aither doctor                  # scriptable checks
./aither doctor --tui            # Doctor tab
./aither chat "What is Aither?"
```

The harness has four tabs: **Devkits**, **Extensions**, **Service**,
and **Doctor**. Navigate with arrows or `j`/`k`, switch tabs with
`tab`, `shift+tab`, or `1` to `4`, `?` opens help, and `q` quits.

Devkits lists recent pull requests and published GitHub Packages
versions. `/` filters by pull request, version, author, title, or
commit. `d` downloads the selected devkit and `a` downloads every
devkit published for the same pull request version. The detail pane
shows author, commit, package, and integrity, and warns that pull
request devkits are unmerged code.

Extensions scans the current directory and `extensions/*/manifest.lua`.
`n` scaffolds a new extension. A deprecated compatibility contract
still loads and is shown as a warning, not a failure. Official
extensions install from the command line by short name, as below.

Service groups the previous **Overview**, **Metrics**, and **Chat**
views under `o`, `m`, and `c`. Offline is a state inside the interface,
not an exit. Chat starts in navigation mode; `enter` or `i` starts
typing, `enter` sends, and `esc` returns to navigation.

Doctor checks git, gh, GitHub Packages access, and the service. `r`
reruns the checks.

## Configuration

| Flag | Env | Default | Meaning |
| --- | --- | --- | --- |
| `--url` | | `http://127.0.0.1:8080` | service base URL |
| `--token` | `AITHER_TOKEN` | | bearer token, when the service requires one |
| `--plain` | | | styled report without the dashboard |
| `--json` | | | machine-readable JSON output |
| `--no-color` | | | disable ANSI color |
| `--base-url` (extension list/install) | `AITHER_EXTENSIONS_BASE_URL` | official repository raw URL | base URL serving `index.json` and the indexed extension files |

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
- `aither doctor [--deep] [--tui]`: development prerequisites first, then the
  service. Git must be installed with `user.name` and `user.email`
  configured, and `gh` must be installed and authenticated to
  github.com; contributing to Aither assumes both. The doctor also
  warns when the active gh token lacks the `read:packages` scope used
  by GitHub Packages devkits. Service checks cover reachability,
  health, readiness, auth, and metrics, each with latency and a fix
  hint. Exit code is non-zero when an essential check fails. Readiness
  problems warn without failing, since the service is up but a provider
  is not.
- `aither` with no subcommand, or `aither devkit`: open the harness
  on Devkits. `--plain` and `--json` list devkits instead.
- `aither status [--interval 2s]`: open Service, grouping Overview,
  Metrics, and Chat. It polls `/healthz`, `/readyz`, and `/metrics`.
  The service exposes request counters by route and status, chat
  operation counters, an in-flight gauge, and busy rejections. It
  exposes no latency histogram or uptime, so the CLI does not invent
  them. `--plain` and `--json` print one service snapshot instead.
- `aither chat [prompt]`: one prompt to `/v1/chat/stream`, deltas
  printed as they arrive, `--json` for the structured final response.
- `aither extension`: open the Extensions tab.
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
- `aither extension list [--official] [--dir extensions]`: without
  `--official`, list the extensions installed under `--dir`, checking
  each `manifest.lua` without executing it. With `--official`, read
  `index.json` from the official extension repository
  (`watashi-00/aither-extensions`) and list each entry's short name,
  package, version, Aither version, and compatibility. `--json` prints
  the index document for `--official` and the checked statuses
  otherwise; plain output is the default.
- `aither extension install NAME [--dir extensions] [--force]`: resolve
  the short NAME in the official index, download every indexed file
  from the repository raw URL, verify each file against its indexed
  SHA-256, and check the staged manifest with the same rules as
  `extension check` before moving anything into `<dir>/<name>/`
  (`manifest.lua`, `init.lua`, and any nested files). A checksum
  mismatch, a path escaping the extension directory, or an invalid or
  unsupported manifest installs nothing and leaves a previous
  installation untouched. An existing `<dir>/<name>` is refused unless
  `--force` replaces it after the new copy validates. The index base
  URL defaults to the official repository and can be overridden with
  `--base-url` or `AITHER_EXTENSIONS_BASE_URL`, for mirrors and tests.
- `aither version`: print the CLI version.

## Links

- Aither runtime: https://github.com/watashi-00/Aither
- Official extensions: https://github.com/watashi-00/aither-extensions
- Project site: https://aither-site.pages.dev
- Service mode guide: https://aither-site.pages.dev/docs/service

Apache-2.0.
