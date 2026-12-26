# aither-cli

The development CLI for [Aither](https://github.com/watashi-00/Aither):
pull request devkits from GitHub Packages, extension scaffolding,
compatibility checks and official extension installs, service
observation, document routes, agent runs, and doctor checks for git,
gh, and the service.

The CLI never sends configuration or extension hot-load requests;
the service has no such routes. Document indexing and deletion,
agent runs with named tools, and the admin-scoped persistence retry
are explicit commands with their own scoped tokens. Local actions
are explicit: download
a selected devkit after checksum verification, scaffold a new
extension without overwriting files, or install an official extension
from its GitHub release after checksum verification.

## Install

Download the archive for your platform from the
[latest release](https://github.com/watashi-00/aither-cli/releases/latest),
verify it against `checksums.txt`, extract it, and put `aither` on
your `PATH`. Archives are named `aither_<version>_<os>_<arch>`:
`linux`, `darwin`, and `windows` for `amd64` and `arm64`, as
`.tar.gz` except Windows, which is `.zip`.

```sh
# Linux amd64 example; replace the version and platform as needed.
curl -LO https://github.com/watashi-00/aither-cli/releases/download/v0.1.0/aither_0.1.0_linux_amd64.tar.gz
curl -LO https://github.com/watashi-00/aither-cli/releases/download/v0.1.0/checksums.txt
sha256sum --ignore-missing -c checksums.txt
tar -xzf aither_0.1.0_linux_amd64.tar.gz
./aither version
```

On macOS, verify with `shasum -a 256` against the line for your
archive in `checksums.txt`.

Building from source needs Go, at the version in `go.mod`:

```sh
git clone https://github.com/watashi-00/aither-cli
cd aither-cli
go build -o aither ./cmd/aither
```

## Quickstart

With `aither` on your `PATH`, or `./aither` from the directory that
holds the binary:

```sh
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
./aither agent "Summarize the indexed notes"
./aither documents index --file documents.json
./aither documents retrieve "chunking" --limit 5
./aither persistence status
```

The harness has four tabs: **Devkits**, **Extensions**, **Service**,
and **Doctor**. Navigate with arrows or `j`/`k`, page with
`pgup`/`pgdown`, jump with `home`/`end` or `g`/`G`, switch tabs with
`tab`, `shift+tab`, left/right, `h`/`l`, or `1` to `4`, `?` opens
help, and `q` or `esc` quits.

Devkits lists recent pull requests and published GitHub Packages
versions. `/` filters by pull request, version, author, title, or
commit. `d` downloads the selected devkit and `a` downloads every
devkit published for the same pull request version. The detail pane
shows author, commit, package, and integrity, and warns that pull
request devkits are unmerged code.

Extensions scans the current directory and `extensions/*/manifest.lua`.
`n` scaffolds a new extension, creating the typed path when needed.
`i` installs an official extension by name into `extensions/`, with
checksum and dependency verification and no overwrite.
A deprecated compatibility contract still loads and is shown as a
warning, not a failure. Official extensions also install from the command line by short name, as below.

Service groups the previous **Overview**, **Metrics**, and **Chat**
views under `o`, `m`, and `c`. Offline is a state inside the interface,
not an exit. Chat starts in navigation mode; `enter` or `i` starts
typing, `enter` sends, and `esc` returns to navigation.

Doctor checks git, gh, the `read:packages` scope used for GitHub
Packages, and the service. `r` reruns the checks.

## Configuration

| Flag | Env | Default | Meaning |
| --- | --- | --- | --- |
| `--url` | | `http://127.0.0.1:8080` | service base URL |
| `--token` | `AITHER_TOKEN` | | data-scope or legacy full-access bearer token |
| `--observe-token` | `AITHER_OBSERVE_TOKEN` | | observe-scope token for metrics and persistence status |
| `--tools-token` | `AITHER_TOOLS_TOKEN` | | tools-scope token for agent runs naming tools |
| `--admin-token` | `AITHER_ADMIN_TOKEN` | | admin-scope token for the persistence retry |
| `--plain` | | | styled report without the dashboard |
| `--json` | | | machine-readable JSON output |
| `--no-color` | | | disable ANSI color |
| `--api-base-url` (extension list/install) | `AITHER_EXTENSIONS_API_BASE_URL` | `https://api.github.com` | GitHub API base URL for official extension discovery |
| `--codeload-base-url` (extension list/install) | `AITHER_EXTENSIONS_CODELOAD_BASE_URL` | `https://codeload.github.com` | codeload base URL for development snapshot archives |

The service binds loopback by default and requires the `Host` to be
`localhost`, `127.0.0.1`, or `[::1]` with the exact service port. In
Docker deployments a bearer token is required unless
`AITHER_SERVICE_ALLOW_NO_AUTH=1` is explicitly set. The CLI only sends
a bearer token over TLS (`https://`) or to a loopback address
(`localhost`, `127.0.0.1`, `[::1]`) over plain HTTP, including after a
redirect; a plain-HTTP remote `--url` with a token fails with a clear
error instead of sending the credential in clear text. The same rule
covers the GitHub token on overridden API base URLs.

## Commands

- `aither devkit list [--pr N] [--version TEXT] [--query TEXT]
  [--state open|closed|all]`: recent pull request devkits from GitHub
  Packages, joined with pull request title, author, state, and head
  commit. A version such as `0.7.0-pr.270.abcdef012345` names the base
  release, pull request, and commit it was built from.
- `aither devkit download [ID...|--all] [--pr N] [--version TEXT]`:
  download one devkit, several, or every published devkit for the
  selection. Pull request devkits are unmerged code, so the CLI shows
  author and commit first, verifies npm integrity or the Maven SHA-256
  sidecar, verifies metadata embedded in the artifact, and records the
  verified SHA-256 in `metadata.json` next to the file.
- `aither devkit retention`: dry run of the cleanup policy. Keep the
  newest build per devkit for open pull requests, mark a superseded
  build 7 days after the build that superseded it, and mark the last
  build of a closed or merged pull request 14 days after publication.
  It always plans over the full catalog and never deletes. The full
  publishing contract is in [docs/devkits.md](docs/devkits.md).
- `aither doctor [--deep] [--tui]`: development prerequisites first, then the
  service. Git must be installed with `user.name` and `user.email`
  configured, and `gh` must be installed and authenticated to
  github.com; contributing to Aither assumes both. The doctor also
  warns when the active gh token lacks the `read:packages` scope used
  by GitHub Packages devkits, or when an environment token will be
  used instead and its scope cannot be verified locally. Service
  checks cover reachability, health, readiness, auth, and metrics, each with latency and a fix
  hint. Exit code is non-zero when an essential check fails. Readiness
  problems warn without failing, since the service is up but a provider
  is not.
- `aither` with no subcommand, or `aither devkit`: open the harness
  on Devkits. `--plain` and `--json` list devkits instead.
- `aither status [--interval 2s]`: open Service, grouping Overview,
  Metrics, and Chat. It polls `/healthz`, `/readyz`, and `/metrics`.
  Scriptable `--plain` and `--json` snapshots exit non-zero when the
  service is unreachable or `/healthz` does not answer OK.
  The service exposes request counters by route and status, chat
  operation counters, an in-flight gauge, and busy rejections. It
  exposes no latency histogram or uptime, so the CLI does not invent
  them. `--plain` and `--json` print one service snapshot instead.
- `aither chat [prompt]`: one prompt to `/v1/chat/stream`, deltas
  printed as they arrive, `--json` for the structured final response.
- `aither agent [prompt] [--tool NAME]... [--max-steps N]
  [--max-tool-calls N] [--max-duration-ms N]`: one stateless agent
  run on `/v1/agent/run`. A named tool must be a Lua tool the service
  operator registered and allowlisted, and naming one uses the
  tools-scope token. The result carries the stop reason, step and
  tool counts, tool lifecycle events, and the final response.
- `aither documents index --file documents.json [--options-json JSON]`:
  index a JSON array of `{id, text, metadata}` documents, or an object
  with a `documents` array; `--file -` reads stdin.
- `aither documents delete ID...`: delete documents by ID.
- `aither documents retrieve QUERY [--limit N] [--filter-json JSON]
  [--min-score X]`: retrieve matching documents from `/v1/retrieve`.
- `aither documents embedding-index-status` and
  `aither documents reindex`, each with `[--batch-size N] [--model M]
  [--dimensions N]`: report or run the embedding index migration.
- `aither documents prune-tombstones [--retention-seconds N]
  [--now-epoch-seconds N]`: prune expired document tombstones.
- `aither persistence status`: pending outbox counts, observe scope.
- `aither persistence retry [--force]`: trigger one outbox retry pass
  now instead of waiting for the service interval, admin scope.
- `aither extension`: open the Extensions tab.
- `aither extension scaffold PATH [--name NAME] [--version VERSION]
  [--aither-version VERSION] [--compatibility N]`: create an extension
  whose manifest declares three independent versions: the extension
  version, the Aither release it was created or updated against, and
  the extension compatibility contract. Compatibility only moves when
  an existing extension API changes or is removed; adding API does not
  move it. The scaffold also writes `functions.lua`, the typed
  declaration of the functions the extension provides, named by the
  manifest `functions` field.
- `aither extension check [PATH] [--runtime-compatibility N]`: read
  `manifest.lua` as a Lua table literal, without executing it, and
  require the declared entrypoint module to exist beside it. The
  typed function declaration in the manifest `functions` module is
  parsed and validated the same way and reported with the declared
  `requires` dependencies. When the runtime compatibility contract
  passes the declared one, the extension is deprecated but still
  supported and the command exits successfully. Only an invalid
  manifest, an invalid function declaration, or a future
  compatibility contract fails.
- `aither extension list [--official] [--dir extensions]`: without
  `--official`, list the extensions installed under `--dir`, checking
  each `manifest.lua` and function declaration without executing
  them and reporting the declared functions. Invalid installed
  extensions are reported beside the valid ones and make the command
  exit non-zero. With `--official`, discover
  the extensions of the official repository
  (`watashi-00/aither-extensions`) from GitHub itself, with no
  committed index: the highest stable release per name from the
  releases API, plus root directories on `main` that hold a `manifest.lua` and have
  no release yet, marked `dev`. `--json` prints the discovered entries
  for `--official` and the checked statuses otherwise; plain output is
  the default.
- `aither extension install NAME [--dir extensions] [--force]`: resolve
  the short NAME through the GitHub API. A released extension is a
  release tagged `<name>-v<version>` with assets
  `<name>-<version>.tar.gz` (`manifest.lua` at the archive root) and
  `<name>-<version>.tar.gz.sha256`; install picks the highest stable
  version compatible with the runtime contract, downloads both
  assets, verifies the tarball SHA-256 before
  extracting, extracts with traversal, link, and size checks, and
  checks the staged manifest with the same rules as `extension check`,
  including that its name and version match the release, before moving
  anything into `<dir>/<name>/`. When NAME has no release yet, install
  falls back to a development snapshot: it resolves the head commit of
  `main` through the API, downloads the codeload archive of that exact
  commit, extracts `<name>/` from it, and reports the commit. A
  checksum mismatch, an unsafe archive path, or an invalid or
  unsupported manifest installs nothing and leaves a previous
  installation untouched. Dependencies declared in the manifest
  `requires` list resolve recursively from the same official
  repository and install before the extension that requires them. A
  requirement names the full manifest name it needs
  (`dev.aither.metrics >= 0.1.0`); the final name segment only says
  where the official repository and the install directory keep it,
  so another namespace with the same final segment is a different
  extension and never silently satisfies the requirement. Resolution
  backtracks over version choices: when the highest version of an
  extension declares requirements nothing can satisfy, a lower
  version whose requirements resolve is installed instead. A
  satisfying installed dependency is kept, and a missing,
  incompatible, or cyclic dependency installs nothing.
  An existing `<dir>/<name>` is refused unless
  `--force` replaces it after the new copy validates. The API and
  codeload base URLs default to GitHub and can be overridden with
  `--api-base-url` / `--codeload-base-url` or
  `AITHER_EXTENSIONS_API_BASE_URL` / `AITHER_EXTENSIONS_CODELOAD_BASE_URL`,
  for mirrors and tests. `GH_TOKEN` or `GITHUB_TOKEN`, when set, is sent
  to the API only and raises its rate limit.
- `aither version`: print the CLI version.

## Links

- Aither runtime: https://github.com/watashi-00/Aither
- Official extensions: https://github.com/watashi-00/aither-extensions
- Project site: https://aither-site.pages.dev
- Service mode guide: https://aither-site.pages.dev/docs/service

Apache-2.0.
