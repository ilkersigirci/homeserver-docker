# SpiceDB Playground

Builds the pinned official
[SpiceDB Playground](https://github.com/authzed/playground) so that it works
without internet. The page runs its own WebAssembly build of SpiceDB.
It never connects to the deployment's datastore. The official page still
requests external assets when opened. Each script under [`patches/`](patches/)
removes one such dependency and checks when upstream makes it unnecessary.

- [`monaco-from-image.sh`](patches/monaco-from-image.sh): the code editor,
  served by the image
- [`no-google-fonts.sh`](patches/no-google-fonts.sh): no fonts from Google

## Offline use

Use the playground for examples. Its embedded SpiceDB can differ from the
deployed release. Verify policy changes with the authz-center tests against
the deployment image.

**Share** needs a separate backend that this static image does not provide.
Use **Download** and **Load From File** locally. If an empty Expected Relations
tab exports `validation: null`, change that field to `validation: {}` before
loading the YAML. The importer expects a mapping.

## Removal

Each patch is its own removal check: it stops the build when the page no
longer names the host it replaces, because upstream then no longer needs it.
Delete that patch and its entry above. The Dockerfile applies every script
under `patches/`; build steps that belong to one patch are named in its
header. When no patch is left, remove this image: run the official one, and
delete this context, its workflow and its Renovate rules.

The build does not open the page in a browser, so it does not notice a release
that asks another host for something new. After an update, open the page once
with the browser's network panel: it may ask only its own host. Add a patch
for anything else, with the request it ends as its removal check.

The page also names hosts for a chat widget, analytics and error reports. This
release asks none of them when it opens, which that look confirms.

## Updating

`IMAGE_VERSION` selects the official tag and the published tag.

1. Renovate updates the tag and digest in `Dockerfile`.
2. When the build stops in `monaco-from-image.sh`, the page names another
    Monaco release: set `MONACO_VERSION` to it, and the checksum to the SHA-256
    of that release's npm archive.
3. Build from the repository root:

    ```sh
    docker build --progress=plain -t homeserver-spicedb-playground:check Dockerfiles/SpiceDBPlayground
    ```

4. Open the page as [Removal](#removal) describes.
5. Run `uvx prek run --files <changed-files>`.
