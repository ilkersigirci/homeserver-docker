# Homeserver Docker

Compose-based homelab repository for running services across multiple machines (`titan`, `nas`, `remoteserver`, and others).

![Services](./resources/services.png)

Each machine has an entry Compose file in `compose/` that includes service
fragments from `apps/`, selected by Compose profiles. See
[Architecture](docs/ARCHITECTURE.md) for the repository map and invariants.

## Deploy from the controller

From this checkout on `coding`, run `just ansible-deploy --limit titan`
to update the target checkout, sync its environment and apply Compose. See the
[deployment runbook](docs/RUNNING.md#deploy-from-coding) for setup and other targets.

## Quick Start

On the host you want to manage, export `MY_HOSTNAME` and start the stack from
its configured Docker checkout.

```bash
just local up
```

See the [local operations runbook](docs/RUNNING.md#local-operations-on-one-host) for prerequisites and actions.

## Documentation

Start with [Running The Stack](docs/RUNNING.md) and
[Architecture](docs/ARCHITECTURE.md). [AGENTS.md](AGENTS.md) lists every doc by
task, for people and coding agents.
