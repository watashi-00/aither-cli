# Releasing aither-cli

Releases are cut from tags. Pushing a `v*` tag runs the release
workflow, which builds with goreleaser for linux, darwin, and
windows on amd64 and arm64, injects the version into
`aither version`, and publishes the archives with `checksums.txt`.

## Next release preparation

The main branch is prepared for the next release but is not tagged
or published. Since v0.1.0 it carries:

- extension scaffolding targeting Aither 0.9.0, with typed function
  declarations;
- bearer tokens sent only over TLS or to loopback, including after
  redirects;
- `documents` commands for index, delete, retrieve, embedding index
  status, reindex, and tombstone pruning;
- `persistence status` and the admin-scoped `persistence retry`;
- `agent` for one stateless service agent run, with named
  operator-allowlisted tools under the tools scope;
- scoped tokens: `--observe-token`, `--tools-token`, and
  `--admin-token`, each with an environment fallback, while
  `--token` keeps working as the data-scope or legacy token;
- installing an official extension from the Extensions tab with
  `i`, beside the existing command line install.

A minor version bump fits this set. The version number is chosen
when the tag is cut; nothing on main claims a release that does
not exist yet, and the README install example keeps naming the
latest published release until then.

## Checklist

1. `go vet ./...` and `go test ./...` green on main.
2. Cross-build the release matrix locally or let the tag workflow
   do it: `GOOS`/`GOARCH` for linux, darwin, windows on amd64 and
   arm64, `CGO_ENABLED=0`.
3. Tag `vX.Y.Z` on the exact main commit and push the tag.
4. Confirm the release workflow published every archive and
   `checksums.txt`, download one archive, verify its checksum,
   and run `aither version` from it.
5. Update the README install example to the new version.
