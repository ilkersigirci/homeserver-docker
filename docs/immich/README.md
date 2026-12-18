# Immich

Dell runs an independent instance. The NAS and Titan run the other instance
together. The originals live on local ZFS on the NAS. The worker on Titan
(CT 102) scans them over SMB and updates Immich's library. The album job on
the NAS groups photos by the paths returned by Immich's API. It relies on
Titan's scan to know which files are online.

## Configuration

Both instances inherit [shared settings](../../compose/fragments/immich/system.env).
Keep [Dell overrides](../../compose/fragments/immich/dell.yml) separate from
[settings shared by the NAS and Titan](../../compose/fragments/immich/nas-titan.env).
Recreate the NAS API and Titan worker together when those settings change.
After removing an [environment override](https://docs.immich.app/install/environment-variables/#system-config),
check the admin UI. A saved database value takes precedence over the default.

Register [Immich's web redirects](https://docs.immich.app/administration/oauth/)
for both origins on the same Pocket ID client. Keep an administrator session
open during credential rotation. [Sync the environment](../RUNNING.md#deploy-from-coding)
on all three hosts and recreate the affected containers. Test sign-in in a
private window before signing out.

Restrict the [NAS database ports](../../compose/fragments/immich/nas.yml)
to Titan at the network firewall. Valkey accepts unauthenticated clients.

## Storage and recovery

The NAS and Titan must resolve the same **container paths** to the same files.
Their host paths differ. The worker needs write access to the data, backups
and thumbnails, and read access to both external libraries. On Dell, verify
the server user can open the Intel render device before testing transcoding.

The [album job](../../apps/immich.yml) deletes empty albums owned by its
user, including manually created albums. An album can disappear while its
offline assets are still in Trash.

If many assets suddenly appear offline, stop the album job on the NAS and
the worker on Titan. Leave Trash intact. Restore the mounts and verify both
libraries inside CT 102. Restart the worker and rescan both libraries in
**Administration → External Libraries** before the
[retention window](../../compose/fragments/immich/system.env) expires.
Resume the album job once the assets are online.

Before CT 102 starts, its Proxmox host must mount `Tank-Services`,
`Jet-Services` and `Tank-Critical`. After a NAS outage, restore the shares
and run the storage check on the Proxmox host before retrying `pct start 102`.

```bash
/usr/local/sbin/ct102-check-immich-storage
```

## Upgrades

1. Check the PostgreSQL major version on each instance separately. Back up
    the database and originals. Stop the Titan worker before upgrading the NAS.
2. For a PostgreSQL major upgrade, stop Immich and PostgreSQL. Run the
    [upgrade image](https://immich.app/blog/v4-migration#postgresql-19) before
    switching to the regular [database image](../../apps/immich.yml). For a
    nonstandard cluster directory, point `PGDATAOLD` at the existing cluster
    and use an empty destination on the same mount. Verify the asset count
    before starting Immich. If it differs, stop and check the selected cluster.
3. Let the NAS API finish migrations and index rebuilds before starting
    the matching worker and machine learning service on Titan. The first
    model and album client downloads need internet access.
4. Check sign-in, smart search, the next scheduled album run and a new
    database backup on each upgraded instance.
