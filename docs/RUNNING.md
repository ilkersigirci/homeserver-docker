# Running The Stack

Operator quick reference for humans and coding agents. Install
[`just`](https://github.com/casey/just) on each machine where you run recipes,
and run `just` in the Docker checkout to list them.

## Deploy from coding

The Ansible recipes use the inventory, SSH configuration, shared `check_rbw` role,
and pinned uv environment in `~/Repos/Mine/ansible-automations`. Set
`ANSIBLE_AUTOMATIONS_DIR` if the infrastructure checkout is elsewhere. Keep SSH
users, addresses and host membership in that inventory.

Provision Docker and the Compose plugin on the targets first. From the Docker
repository root, install the deployment collection once:

```bash
just ansible-collections
```

After pushing a stack or mapping change to `main`, deploy to a host:

```bash
rbw unlock
just ansible-deploy --limit titan
```

The playbook updates the host's checkout of `main`, writes its `.env` with mode
`0600`, and runs Compose `up`. Use an SSH agent with access to the Git remote.
On `coding`, `~/docker` is the controller's own working checkout and its host
vars skip the Git task, so update it yourself (for example with
`git pull --ff-only`) before deploying.

Store literal secret values in Bitwarden. Map each variable to a vault item in
`ansible/roles/homeserver_rbw_env/defaults/main.yml` for all hosts, or in
`ansible/host_vars/<inventory_hostname>.yml` for one host. Add `field` only when
the vault field name differs from the variable name. Custom fields match by full
name, ignoring case; use canonical names such as `username` or `password` for
built-in fields. A missing, ambiguous or empty field stops the sync before it
writes `.env`.

Run the full deployment once per host to install `compose/profiles.env`. After
changing values in Bitwarden, sync and apply the environment:

```bash
just ansible-deploy --limit titan --tags env,compose
```

Use `--tags checkout`, `--tags env` or `--tags compose` for one phase, and
`--list-hosts` to preview the targets. Without `--limit`, the whole homeserver
group is selected. A full `--check` needs an existing target checkout and
environment, because Compose validates files on disk.

Run a lifecycle action on an existing deployment with
`just ansible-compose <action> --limit titan`; the allowed actions are listed in
`ansible/group_vars/homeserver.yml`. `just ansible <playbook> [args...]` runs any
playbook in `ansible/`, for example the script-based update that also prunes
dangling images:

```bash
just ansible docker_manage.yml --limit titan -e homeserver_docker_manage_action=update
```

## Local operations on one host

Run `just local <action>` from the Docker checkout on the host you want to
manage. [`scripts/docker-manage.sh`](../scripts/docker-manage.sh) defines the
actions. It needs Docker, Docker Compose 5.4.0 or later to pull `pre_start`
images, a configured `.env`, and `MY_HOSTNAME` exported so it selects
`compose/$MY_HOSTNAME.yml`.

The direct Compose equivalent of `just local up` is:

```bash
cd ~/docker
docker compose -f "compose/$MY_HOSTNAME.yml" --env-file .env --env-file compose/profiles.env up -d
```

## Missing `pre_start` Images After Pruning

If startup fails with `No such image` for a `pre_start` hook, check
`docker compose version`. Compose 5.3.x does not pull hook images, and
`docker system prune -a` removes them when no container references them. Upgrade
to Compose 5.4.0 or later, which includes the
[hook image pull fix](https://github.com/docker/compose/releases/tag/v5.4.0).
On an older version, `docker pull` the exact image reference from the error,
including its digest, then retry `just local up`.

## Service Log Rotation

Use [`apps/logrotate.yml`](../apps/logrotate.yml) for services that write log
files under `logs/`. Docker's own log rotation covers only container stdout and
stderr.

## Image Digest Pinning

Pin every image in `apps/*.yml` to an immutable digest (`image:tag@sha256:...`).
Resolve the digest for a tag with:

```bash
scripts/get-image-sha.sh --pinned-only ghcr.io/traefik/traefik:3.7.0-rc.2
```

## Custom Images

Each custom image has a context in `Dockerfiles/<Name>/` and a wrapper
workflow, `.github/workflows/custom-images-<name>.yml`, that calls the shared
`custom-images-build.yml`. GitHub only loads workflows directly under
`.github/workflows`, so wrappers cannot be grouped in a subdirectory. Pushes to
`main` publish an image only when its own context changes, so shared workflow
maintenance does not republish unchanged tags. To add or change an image, follow
the [custom image skill](skills/create-custom-image/SKILL.md).

### Renovate Update Flow

Renovate updates a custom image in two runs, because the Compose update needs
the published tag:

1. Renovate updates `IMAGE_VERSION`, or a dependency and lockfile used by
    `version_tagging.sh`.
2. After that PR is merged, the workflow publishes the new custom image tag.
3. A later Renovate run updates the custom image tag and digest in the Compose file.

Package-derived images map each published image to its release-driving upstream,
so the Compose PR shows that project's release notes instead of this
repository's.

### Renovate Package Rule Placement

Keep `packageRules` in the root `renovate.json` ordered as follows:

1. Shared homeserver custom-image group and package-derived context deny rule.
2. Per-image release rules, alphabetically by image name.
3. Shared package-derived lock-file maintenance rule.
4. Remaining custom-image Compose rules, alphabetically by image name.
5. All other app rules, alphabetically by app name.

For a package-derived custom image, update the shared context and lock-file
denylists, add one exact release-driver rule, and add its Compose upstream rule.
For a wrapper driven by its final `FROM` image, disable the `stage` and `syntax`
dependency types in its Dockerfile rule, and add one rule for its upstream and
published package names. Do not combine unrelated files and packages in one
release-driver rule: list matchers form an allow set, not one-to-one pairs.
Preserve broad disable rules before their narrow allow rules, because later
matching rules override earlier values.

### Public Package Bootstrap

GitHub creates each new GHCR package as private, and package visibility cannot be
changed through the supported Packages REST API.

1. Merge the Dockerfile and image workflow while services still use their existing
    pinned image.
2. Let the workflow publish the first image, then set the new package visibility to
    Public in GitHub.
3. Resolve the public image digest and switch the service to
    `ghcr.io/ilkersigirci/homeserver-<name>:<tag>@sha256:<digest>`.

## Renovate PR Updates

The workflow uses a personal access token with platform commits disabled and a
dedicated Git author. Keep that author stable so Renovate recognizes its commits.

## Renovate Local Checks

Export `RENOVATE_GITHUB_COM_TOKEN` to include GitHub dependency lookups.

```bash
just renovate-validate

# lookup-only; it does not create branches or PRs.
just renovate-local
```

## Destructive Operations

- `down --volumes` and `rm -svf` are intentionally excluded from normal workflows.
- Use them only for explicit cleanup tasks, after confirming data-loss impact on bound volumes and named volumes.
