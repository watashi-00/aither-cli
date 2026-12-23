# Pull request devkits

Aither development kits for pull requests are published to GitHub
Packages. They replace the old R2 devkit channel because package
versions belong to the repository and pull request workflow, carry
their own access control, and can be listed through the GitHub API.

A devkit is unmerged code. The CLI always shows the pull request,
author, and commit before downloading, verifies the package checksum,
verifies metadata embedded in the artifact, and records the verified
SHA-256 next to the downloaded file.

## Catalog

| Id | Package type | Package |
| --- | --- | --- |
| `js-linux-x64` | npm | `@watashi-00/aither-devkit-js-linux-x64` |
| `js-linux-arm64` | npm | `@watashi-00/aither-devkit-js-linux-arm64` |
| `js-win32-x64` | npm | `@watashi-00/aither-devkit-js-win32-x64` |
| `js-darwin-arm64` | npm | `@watashi-00/aither-devkit-js-darwin-arm64` |
| `java` | Maven | `io.github.watashi-00:aither-devkit-java` |

The Java artifact carries the native bundle for every supported
platform. Each JavaScript artifact carries one platform bundle.

## Version contract

Every pull request build uses one version across the catalog:

```text
<base-version>-pr.<pull-request>.<short-commit>
0.7.0-pr.270.abcdef012345
```

The short commit is the first 12 hexadecimal characters of the pull
request head commit. The CLI joins package versions to pull requests
by number and marks a build current only when its commit still matches
the pull request head.

## Embedded metadata

Every artifact embeds the same metadata shape:

```json
{
  "id": "js-linux-x64",
  "kind": "js",
  "platform": "linux-x64",
  "base_version": "0.7.0",
  "pr_number": 270,
  "commit": "abcdef0123456789",
  "author": "watashi-00"
}
```

npm artifacts carry it as `aitherDevkit` in `package/package.json`.
The Java artifact carries it as `aither-devkit.json` at the jar root.
The CLI rejects an artifact whose embedded id, kind, platform, base
version, pull request, commit, or author does not match the selected
package version. For npm it also rejects a tarball whose
`package.json` name or version is not the selected package version.

## Checksums

npm downloads use the registry `dist.integrity` value. The CLI accepts
SHA-512 and SHA-256 integrity and rejects a mismatch before writing
the artifact.

Maven downloads require a `.sha256` sidecar next to the jar:

```text
aither-devkit-java-0.7.0-pr.270.abcdef012345.jar
aither-devkit-java-0.7.0-pr.270.abcdef012345.jar.sha256
```

The sidecar contains the SHA-256 hex digest, optionally followed by
whitespace and the file name; when a file name is present it must name
the selected jar.

Installed files land under:

```text
.aither/devkits/pr-270/0.7.0-pr.270.abcdef012345/js-linux-x64/
```

`metadata.json` in the same directory records the pull request,
author, commit, package, version, verified SHA-256, and download time.
Existing artifacts are not replaced unless `--force` is passed.

## Authentication

GitHub Packages requires authentication even for public packages. The
CLI reads `GH_TOKEN`, then `GITHUB_TOKEN`, then the token from the
configured `gh` account. The token needs `read:packages` for listing
and downloading. It is kept in memory and never printed.

`aither doctor` checks that git and gh are configured and warns when
the active gh token lacks `read:packages`.

## Commands

```bash
aither devkit list
aither devkit list --pr 270
aither devkit list --version 0.7.0 --state open
aither devkit download js-linux-x64 --pr 270
aither devkit download --all --pr 270
aither devkit retention
```

`--version` matches a substring of the full package version, so a base
release, `pr.270`, or a commit prefix all filter the same listing.
`--query` matches pull request title, author, devkit id, and commit.
`--state closed` includes merged pull requests. Listing follows the
GitHub pagination for pull requests, packages, and package versions,
so filters see the full catalog before `--limit` is applied.
Download selection is by `--pr` and `--version` only, and the newest
matching build is the most recently published one.

## Retention policy

Package versions are not kept forever:

- keep the newest build per devkit for an open pull request;
- delete a superseded build 7 days after the build that superseded it
  was published;
- delete the last build of a closed or merged pull request 14 days
  after it was published;
- never treat a release version as a pull request devkit.

`aither devkit retention` is the dry run for this policy. It always
plans over the full catalog, lists candidates and reasons, and never
deletes. Deletion belongs to a maintainer workflow
with `delete:packages`, because GitHub limits
deletion of public package versions with many downloads and keeps a
30 day restore window.
