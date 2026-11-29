# Immich on NAS and Titan

Immich is split across two hosts. NAS runs the API and data services, and Titan
(CT 102) runs the background worker and CUDA machine learning.

## Storage paths

Set `IMMICH_DATA_PATH`, `IMMICH_THUMBS_PATH` and `DIR_PHOTOS` on each host to the
paths that host sees. Titan needs write access as UID/GID 1000 to the data and
thumbnail paths, and access to the external libraries under `DIR_PHOTOS`. Its
Proxmox bind mounts must expose those paths at the same locations inside CT 102.

## Titan startup

Before CT 102 starts, its Proxmox host must mount `Tank-Services`,
`Jet-Services` and `Tank-Critical` from the NAS. CT 102's systemd drop-in
requires those mounts, and its pre-start check reads the Immich storage markers.
If startup fails after a NAS outage, restore the host mounts and check them
before retrying `pct start 102`:

```bash
/usr/local/sbin/ct102-check-immich-storage
```

## Database access

The worker reaches PostgreSQL and Valkey on the NAS over the LAN. PostgreSQL
uses password authentication. Valkey trusts every client that can reach the LAN.
