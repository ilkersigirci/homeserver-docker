# SpiceDB Playground

The [upstream Playground](https://github.com/authzed/playground) runs in the
browser. This image serves Monaco locally and removes the Google Fonts request.
It builds the editor and the `zed` terminal against the same SpiceDB release.
Upstream ships separate WebAssembly binaries that can lag behind the server.

## Organization example

Optionally mount one **public, synthetic** validation file read-only at
`/usr/share/nginx/html/static/organization.yaml`. Anyone who can open the
page can download it. Include the schema inline. The browser cannot resolve
a local `schemaFile` reference.

On first use, **Organization** opens in an empty workspace. Saved edits
survive a reload. Choose **Organization** from the document menu to reload
the mounted example. Without a file, the built-in examples still work.
Use **Download** and **Load From File** to exchange experiments offline.
There is no sharing backend or connection to a running SpiceDB instance.

## Updating

1. Match `SPICEDB_VERSION` to the server. Renovate tracks it, the Playground
    release (`IMAGE_VERSION`) and the CLI (`ZED_VERSION`). For changed source
    archives, verify the release and update the Dockerfile checksums. On a
    Playground update, check the commit of its `examples` submodule too.
2. Build from the repository root. Source patches must apply without fuzz.
    Drop each patch when upstream supplies that capability.

    ```sh
    docker build --progress=plain -t homeserver-spicedb-playground:check Dockerfiles/SpiceDBPlayground
    ```

3. In a fresh browser profile, verify that only the Playground host receives
    requests. Run the assertions, try a check in the terminal, then edit the
    schema and reload. Verify the edit survives and the menu restores the
    example. Check a second instance without the mount for a blank workspace.
4. Run `uvx prek run --files <changed-files>`. CI tags by `IMAGE_VERSION`.
    Pin the new published digest even when only WebAssembly or patches changed.
