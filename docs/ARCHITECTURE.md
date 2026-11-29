# Architecture

Repository map, boundaries and invariants.

## Hosts

- Proxmox LXC: `dell`, `coding`, `titan` and `nas`
- Bare metal: `l13` (Lenovo laptop) and `rpi0` to `rpi3` (Raspberry Pi 4)
- Oracle Cloud VM: `remoteserver` and `remoteserver2`

## Codemap

- `compose/<host>.yml`: one entry file per host. Its `include` list selects the
  host's services; add or remove a service there.
- `compose/fragments/`: shared network definitions and host-specific service
  overlays. `compose/profiles.env` holds the default profiles.
- `apps/`: active service fragments. Change one service in `apps/<service>.yml`
  and its `configs/<service>/`.
- `apps-not-used/`: parked fragments, kept instead of deleted while a service is
  unused. Move a fragment between `apps/` and here to park or unpark it, and keep
  host includes aligned.
- `configs/`: versioned service configuration mounted into containers. Ingress,
  routing and TLS live in `apps/traefik.yml` and `configs/traefik3/`.
- `ansible/`: fleet deployment playbooks, environment mappings and Compose
  actions. The infrastructure inventory supplies target addresses and users.
- `justfile`: command names. `just local <action>` and the backup jobs call
  `scripts/docker-manage.sh`.
- `scripts/`: operational entrypoints and maintenance helpers, including
  database backups in `scripts/database/`.
- `Dockerfiles/`: custom images, when upstream images are not enough.
- `appdata/`, `data/`, `logs/`, `backups/`: runtime state and artifacts.
- `docs/`: runbooks, policies and service docs. Writing rules are in
  [`AGENTS.md`](../AGENTS.md).

## System Boundaries

- Edge: only the remoteserver hosts take public traffic. See
  [Edge Networking](EDGE_NETWORKING.md).
- Private: all other workloads stay on the LAN or Tailscale.
- Docker API: containers use the socket-proxy services, never the raw Docker
  socket.
- Egress: web apps that need controlled outbound HTTP(S) use the optional Squid
  proxy. See [Egress Control](EGRESS_CONTROL.md).
- Observability: each host's OTEL collector agent forwards telemetry to central
  backends. See [Observability](OBSERVABILITY.md).

## Invariants

- Host files compose services; app files define them. Select services with host
  includes and profiles, never by duplicating a service per host.
- Host `include` entries reference only `compose/fragments/` or `apps/` files.
  Merge a base app fragment and its `compose/fragments/` overlay in one long-form
  `include.path` list before importing it into the host model.
- Bind mounts use repository-based paths (`$REPO_PATH/...`).
- Prefer hardened container defaults (`read_only`, `no-new-privileges`, dropped
  capabilities). Explain an exception in a comment in the app file.
- Prefer exec-form healthchecks (`CMD`). A timed-out `CMD-SHELL` check leaves its
  child process to the container's PID 1. Set `init: true` when the app runs as
  PID 1 and needs a shell check or starts child processes. Never set it on
  s6-overlay images (linuxserver.io, Frigate, Home Assistant), which must run as
  PID 1.
