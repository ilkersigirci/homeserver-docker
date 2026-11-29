---
name: create-docker-service
description: Create and wire Docker Compose service fragments from the repository snippet, including host include, access model, healthcheck, and validation.
---

# Create Docker Service

Read [Architecture](../../ARCHITECTURE.md) and the `Docker Service Template`
snippet in `.vscode/snippets/dockercompose.json`. Work from the repository root.

## Steps

1. Use `compose/$MY_HOSTNAME.yml` as the host file. Stop and ask only if
    `MY_HOSTNAME` is unset or the file is missing.
2. Create `apps/<service>.yml` from the snippet. Pin the image as described in
    [Image Digest Pinning](../../RUNNING.md#image-digest-pinning), align profiles
    with the host's groups, and mount paths under `$REPO_PATH/`. Keep the snippet's
    hardening; explain any exception, such as a required root identity, in a
    comment in the app file. Use plain `$VARIABLE` references for host environment
    values in service fragments and overlays.
3. Replace the snippet's `healthcheck.disable: true` with an exec-form probe, as
    in [`apps/arcane.yml`](../../../apps/arcane.yml). If `curl` is unavailable, use
    another reliable in-container check. Keep `disable: true` only when no
    reliable probe exists, with a short inline reason.
4. Choose the access model:
    - External HTTP(S): attach to `t3_proxy`, add `expose`, and add Traefik labels.
    - Internal only: no Traefik labels; prefer private networks and no host ports.
    - Publish `ports` only when explicitly required.
5. Add `- ../apps/<service>.yml` near related services in the host file.
6. Prepare writable bind mounts for a non-root service:
    - For repository bind sources, prefer a tracked `.gitkeep`, so the clone
      creates the source owned by `PUID:PGID` and no hook is needed.
    - Otherwise add a root `pre_start` hook that chowns only the paths the
      service writes, as in [`apps/karakeep.yml`](../../../apps/karakeep.yml). Use
      numeric UID/GID values, and add no `.gitkeep` for paths a hook initializes.
    - Never chown read-only mounts, shared external media, or repository roots
      recursively. For a shared external mount, chown only its root when the
      service must create children, and exclude nested read-only mounts.
    - Provision bind sources outside `$REPO_PATH` beforehand with the intended
      ownership, declare them in long syntax with `bind.create_host_path: false`,
      and verify mount-backed storage with `findmnt` or `mountpoint`.
7. Validate with `just local up`. Confirm reachability matches the access model
    and the healthcheck turns `healthy` within its start period.
