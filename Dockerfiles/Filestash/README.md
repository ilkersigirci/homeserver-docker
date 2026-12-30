# Filestash image

## External plugin archives

The build downloads one external plugin, the SFTP gateway.
The [Dockerfile](Dockerfile#L15) pins its ZIP by SHA-256 with `ADD --checksum`.
If the publisher replaces the ZIP at that URL, Docker rejects it before
unpacking it or applying the [gateway](backend/patches/sftp-gateway.patch)
and [removal](backend/patches/sftp-remove.patch) patches.

### Check for an upstream change

1. Download the ZIP from the Dockerfile URL into a temporary directory.
    A cached Docker build can reuse the approved archive without checking
    what the publisher serves today.
2. Run `sha256sum plg_gateway_sftp.zip` and compare it with the Dockerfile.
    To see earlier pins, run `git log -p -G 'plg_gateway_sftp\.zip' -- Dockerfile`
    from this directory.
3. If the digest differs, find the approved ZIP on the NAS under
    `backups/filestash/plugins/<sha256>/`. Unpack it into `old/` and the fresh
    download into `new/`. Run `diff -ru old/ new/` to review the source and
    license. A change to ZIP timestamps alone can alter the digest.
4. Update the checksum and any affected patches together. Build the image,
    test key authentication and nonempty directory protection, then save the
    approved ZIP under its new digest. These backups are manual and stay
    outside Git. Keep the previous copy for comparison and recovery.

## Updating Filestash

Match the source revision to the commit on the upstream runtime's `/about`
page. The custom binary reports its own build revision. Verify the source
archive checksum and review the [backend](backend/patches/) and
[frontend](frontend/patches/) patches against their removal criteria.
Check the [Filestash build history](https://github.com/ilkersigirci/homeserver-docker/actions/workflows/custom-images-filestash.yml) after pushing changes.
Wait for the [browser checks](frontend/smoke.py) before rolling out an
image. They run after publication against the published digest. A failure
leaves that image in the registry. To reproduce it on a Linux Docker host,
follow the Chromium step in the workflow and pass the local image name
to the script. It uses disposable storage and a separate login.
See the [NAS guide](../../docs/filestash/README.md) for deployment and recovery.
