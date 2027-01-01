# AGENTS

Primary entrypoint for coding agents working in this repository, and the
index of every doc by task.

Start with [Running The Stack](docs/RUNNING.md) and
[Architecture](docs/ARCHITECTURE.md), then read the doc for the task:

- Deployment, local operations, custom images and Renovate, including
  [package-rule placement](docs/RUNNING.md#renovate-package-rule-placement):
  [docs/RUNNING.md](docs/RUNNING.md)
- Repository map, boundaries and invariants: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)
- Public ingress and Cloudflare: [docs/EDGE_NETWORKING.md](docs/EDGE_NETWORKING.md)
- Docker egress policy: [docs/EGRESS_CONTROL.md](docs/EGRESS_CONTROL.md)
- [AI Gateway](docs/AI_GATEWAY.md) covers access tokens, clients and switching gateways.
  Use its [single MCP connection](docs/AI_GATEWAY.md#mcp-for-coding-agents)
  for all MCP servers, including private artifact publishing.
- Telemetry and OTEL: [docs/OBSERVABILITY.md](docs/OBSERVABILITY.md)
- Headscale startup and OIDC recovery: [apps/headscale.yml](apps/headscale.yml)
- Home Assistant: [docs/home-assistant/](docs/home-assistant/README.md)
- Frigate: [docs/frigate/](docs/frigate/README.md)
- Filestash themes, OIDC, SFTP and private sites: [docs/filestash/](docs/filestash/README.md)
- Quartz publishing: [docs/quartz/](docs/quartz/README.md)
- Immich: [docs/immich/](docs/immich/README.md)
- Bambuddy and OrcaSlicer: [docs/bambuddy/](docs/bambuddy/README.md)
- VersityGW access and IAM provisioning: [docs/versitygw/](docs/versitygw/README.md)
- New service fragments: [docs/skills/create-docker-service/SKILL.md](docs/skills/create-docker-service/SKILL.md)
- Custom images: [docs/skills/create-custom-image/SKILL.md](docs/skills/create-custom-image/SKILL.md)
- Database backups: `scripts/database/postgres-backup.sh --help`

Documentation rules (KISS and DRY):

- Config files, scripts and workflows are the source of truth. Docs cover only
  what those files cannot show: why a choice was made, steps outside the
  repository (vault fields, UI actions, target hosts), relationships between
  files, and failure handling.
- Do not restate values, ports, addresses, environment variables, vault
  mappings, entity IDs, file contents or snippets that a tracked file defines.
  Link to the file, or to one existing example of a pattern.
- Explain a non-obvious setting in a comment next to it, not in a doc.
- Keep service-specific docs in `docs/<service>/`. `docs/RUNNING.md` stays
  stack-wide.
- Describe the current state only: no history, narrative or duplicate
  examples. Remove obsolete text when touching related docs.

Validation:

- After code, config, or documentation edits, run uvx prek on the changed files
  before handing the work back:
  `uvx prek run --files <changed-files>`
- If a hook cannot be run, mention the blocker and any narrower validation that was
  completed.
