# Filestash image

## External plugin archives

The [Dockerfile](Dockerfile) pins the personal-use SFTP and Virtual
Filesystem plugin archives by SHA-256. The [VFS patch](backend/patches/virtualfs.patch)
uses the connector's own mounts and directory confinement. Its distribution
omits the enterprise middleware package. The OpenID mapping admits admins
and marks writable mounts. Only the stateless MCP transport grants writes
for individual calls. The [MCP handler](backend/src/plugin/plg_handler_mcp/streamable.go)
uses the official Go SDK for the protocol and Skills extension.

### Check for an upstream change

1. Download the ZIP from the Dockerfile URL into a temporary directory.
    A cached Docker build can reuse the approved archive without checking
    what the publisher serves today.
2. Compare the archive's `sha256sum` with the Dockerfile. Run
    `git log -p -- Dockerfile` from this directory to see earlier pins.
3. If the digest differs, find the approved ZIP on the NAS under
    `backups/filestash/plugins/<sha256>/`. Unpack it into `old/` and the fresh
    download into `new/`. Run `diff -ru old/ new/` to review the source and
    license. A change to ZIP timestamps alone can alter the digest.
4. Update the checksum and any affected patches together. Build the image,
    check SFTP key authentication and nonempty directory protection or
    MCP consent, write boundaries and atomic saves, then save the approved ZIP
    under its new digest. These backups are manual and stay
    outside Git. Keep the previous copy for comparison and recovery.

## Updating Filestash

Renovate lists a new upstream runtime on its dashboard and opens the pull
request once approved. In that pull request, set `IMAGE_VERSION` in the
[Dockerfile](Dockerfile) to the commit on the new runtime's `/about` page.
The build stops while the runtime and the source differ. Review the
[backend](backend/patches/) and [frontend](frontend/patches/) patches
against their removal criteria.
The [plugin dependencies](backend/deps/go.mod) join the upstream module
in a Go workspace. When changing a dependency or the upstream pin, copy
the resulting `/src/go.work.sum` from the build stage back to
[the workspace checksums](backend/go.work.sum) and review the diff.

Check the [Filestash build history](https://github.com/ilkersigirci/homeserver-docker/actions/workflows/custom-images-filestash.yml) after pushing changes.
See the [NAS guide](../../docs/filestash/README.md) for deployment and recovery.

## Frontend development

Clone [Filestash](https://github.com/mickael-kerjean/filestash) and check
out the Dockerfile's `IMAGE_VERSION`. From this directory, apply the
frontend patches to the clone, link the sources into it and give it the
image's epub.js:

```sh
git -C <clone> apply "$PWD"/frontend/patches/*.patch
cp -rsn "$PWD"/frontend/src/. <clone>/public/assets/
docker build --target epubjs --output <clone>/public/assets/lib/vendor/epub .
```

`frontend/dev.py serve --tree <clone>` serves the clone on a disposable
Filestash, so an edit shows on reload. Repeat the second command after
adding a file to `frontend/src/`. After editing an upstream file, replace
the diff in its patch with the output of `git diff -U2 HEAD -- <files>`.

The build runs the Go tests only. Before pushing a frontend change, run
`frontend/dev.py smoke --tree <clone>`, or `--image` with a local build.
