# LiteLLM

This image builds the pinned official `BerriAI/litellm` release without the
Enterprise source tree.

## Image contents

- [`scripts/`](scripts/) holds build tooling: `strip_enterprise.py` removes
  Enterprise source and package entries before installation.
- [`patches/permanent/`](patches/permanent/) unlocks LiteLLM's native JWT
  auth, SSO, and [other license-gated features](#unlocked-features) and copies
  token users' email and name onto their Internal User.
- [`src/`](src/) contains the [token validator](ARCHITECTURE.md),
  [caller identity callback](#caller-identity), [model metadata hook](#upstream-model-metadata)
  and [Files and Vector Stores routes](#files-api).
- [`patches/temporary/`](patches/temporary/) holds
  [temporary upstream workarounds](#temporary-upstream-workarounds).
- [`tests/`](tests/) holds the `verify_*.py` and Admin UI
  `verify_*.integration.test.tsx` build checks of the retained customizations,
  and the [integration tests](#integration-tests).

## Unlocked features

The image has no license, so `premium_user` is always false. Permanent patches
remove license gates only where the feature runs on MIT code outside
`litellm/enterprise/`, one feature at a time; forcing `premium_user` true would
also switch on unreviewed behavior and enterprise-backed code that is not here.

- [`premium-features.patch`](patches/permanent/premium-features.patch) unlocks
  per-model budgets on keys, teams, and users, key regeneration and scheduled
  rotation, team admins, premium key/team metadata (tags, guardrails,
  policies, logging, prompts, pass-through routes, secret manager settings),
  SCIM v2, the GCS Pub/Sub and Azure Storage loggers, audit log writes
  (`litellm_settings.store_audit_logs`), and region outage alert settings.
- [`premium-ui.patch`](patches/permanent/premium-ui.patch) enables the matching
  Admin UI controls in the components that render them. The session token's
  `premium_user` claim stays false, so these stay locked: UI access control
  (saving it clears the SSO settings; use `ui_access_mode` in the config),
  allowed IPs (filter at the edge), email branding, organizations, and the
  audit log viewer.
- Enterprise code is absent, so no patch can provide the `/audit` read API
  (query `LiteLLM_AuditLog` instead), `team_member_key_duration`, per-key
  disabled callbacks, `DISABLE_ADMIN_ENDPOINTS`, managed files and vector
  stores, the email v2 system, or the legacy moderation callbacks.

## Temporary upstream workarounds

Each patch's header records the upstream problem, any upstream reports, what
the patch changes, and its removal check.

- [`decision-model-turn.patch`](patches/temporary/decision-model-turn.patch):
  one contextual Decisions call per request with `decision_input: latest_turn`
- [`jwt-jwks-ssl.patch`](patches/temporary/jwt-jwks-ssl.patch):
  JWKS fetch TLS settings
- [`model-info-access.patch`](patches/temporary/model-info-access.patch):
  direct-ID `/model/info` scope
- [`responses-websocket-budget.patch`](patches/temporary/responses-websocket-budget.patch):
  Responses WebSocket per-model budgets
- [`responses-proxy-retrieve-stream.patch`](patches/temporary/responses-proxy-retrieve-stream.patch):
  resumed background streams of `litellm_proxy` deployments
- [`responses-streaming.patch`](patches/temporary/responses-streaming.patch):
  wildcard native streaming
- [`responses-disconnect-logging.patch`](patches/temporary/responses-disconnect-logging.patch):
  cancelled Responses streams the provider ends without a terminal event
- [`otel-propagation.patch`](patches/temporary/otel-propagation.patch):
  provider trace context
- [`image-generation-headers.patch`](patches/temporary/image-generation-headers.patch):
  request headers kept out of image generation bodies

Each workaround's removal check is the [integration test](#integration-tests)
named after it, `tests/integration/test_<patch>.py`. Every build runs that test
with the patch, and [`audit.py`](tests/integration/audit.py) runs it again with
only that patch taken out of the installed LiteLLM. The build fails when the
test passes without the patch, or when a patch has no test: upstream has then
fixed the bug, or the test does not cover it. Remove a fixed patch, its source
hashes, and its entry above, and keep its test, which then guards against the
bug's return. The Dockerfile applies every patch under `patches/`, so removal
needs no Dockerfile step.

## Integration tests

[`tests/integration/`](tests/integration/) tests the image's proxy as its
clients use it, with what upstream's own
[`tests/integration`](https://github.com/BerriAI/litellm/tree/main/tests/integration)
uses: a real proxy, a real PostgreSQL database, and a scripted upstream. Each
build starts the installed LiteLLM as [`apps/litellm.yml`](../../apps/litellm.yml)
does, and [`upstream.py`](tests/integration/upstream.py) stands in for
everything outside it: model providers, the files backend, the OIDC issuer,
and the OTLP collector.

A test asserts what a client or a provider sees, never which LiteLLM function
did the work or how a patch fixes a bug. A check of LiteLLM's internals keeps
failing after upstream fixes the bug elsewhere on the request path, and so
keeps a workaround that is no longer needed. Otherwise write a test as
upstream's [`tests/AGENTS.md`](https://github.com/BerriAI/litellm/blob/main/tests/AGENTS.md)
asks. The `verify_*.py` build checks cover the image's contents and the
permanent customizations in-process.

[`config.yaml`](tests/integration/config.yaml) repeats the settings of
[`configs/litellm/config.yaml`](../../configs/litellm/config.yaml), which the
build context cannot read; change both together.

To run single tests while writing them, build the stage that holds their tools
and mount the tests into it:

```sh
docker build --target integration-test-tools -t homeserver-litellm:integration-test-tools Dockerfiles/LiteLLM
docker run --rm --user 0 --entrypoint pytest \
  --volume "$PWD/Dockerfiles/LiteLLM/tests/integration:/litellm/tests/integration:ro" \
  homeserver-litellm:integration-test-tools /litellm/tests/integration/test_<name>.py
```

## Files API

With the Files backend enabled in [the deployment](../../apps/litellm.yml)
and [the gateway](../../configs/litellm/config.yaml), the
[Files and Vector Stores routes](src/files_vector_stores.py) use one
OpenAI-compatible service. Its base URL includes the API version. The
gateway credential must match the service. Other installations keep
LiteLLM's native Files routes.

Send the OpenAI SDK's ordinary Files requests, including parser options
in `extra_body` and the output format in `extra_query`. Preserve
Content-Length on multipart uploads. The backend validates form fields.
It does not support team-enforced expiration, so the gateway refuses
those uploads. This deployment dedicates the Files paths to that service.
Provider selection, managed storage and model routing belong on a
separate native gateway.

The gateway adds team names to vector store lists, details and sharing
options from the existing SCIM sync. It looks up only groups returned by
Files. If a team name is missing, check the synced team alias and group
ID mapping. Access decisions stay with Files.

### File ownership

[Files API](ARCHITECTURE.md#files-api-ownership) authorizes each operation
using the authenticated key's sanitized identity. Client headers and
multipart fields cannot select credentials. For delegation use a single
nonempty `on_behalf_of` query parameter. Leave
`general_settings.user_header_mappings` unset to keep the authenticated
user ID.

### Vector Stores

[`vector-stores.patch`](patches/permanent/vector-stores.patch) mounts
[`files_vector_stores.py`](src/files_vector_stores.py) before the provider
routes. Store, attachment, batch and search operations at `/v1/vector_stores`
and `/vector_stores` use the configured OpenAI `files_settings` backend.
The proxy rebuilds identity headers and forwards the query, body and
response, including the Files service's `/options` discovery extension.
Missing backend credentials or URL return 503.

[Manage Vector Stores](patches/permanent/vector-stores-ui.patch) uses the
dashboard's OpenAI client to list the caller's stores alongside LiteLLM
registry entries. Rows marked **API** come from Files. Click an ID for
details and search. **Test Vector Store** lists only these stores because
the search route always goes to Files.

Create and change Files stores through the OpenAI API or Open WebUI.
LiteLLM's **Create Vector Store** and **Add Vector Store** use its own
provider workflows. Registry actions and key grants apply to those
connections only.

Copy a store ID (`vs_…`) into the **Logs** ID search for the selected time
range. The proxy records each forwarded operation as `vector_stores.*`
with the caller, HTTP status, duration and store ID when available. List
requests have no store ID. The gateway assigns zero cost to these requests.
Embedding calls are accounted for separately.

With full prompt storage enabled, successful operations show sanitized
JSON in **Request & Response**. Searches also show the query, scores and
retrieved passages in **Vector Store Requests**. The top-level response ID
identifies the log entry. The Files response, including its own ID, is under
`body`. Errors and file content downloads keep only operation metadata.
For file content downloads the gateway logs the status
and elapsed time when the backend sends headers. A successful status does
not confirm a completed transfer. Originals and PDF previews support byte ranges.

LiteLLM's key and team storage restrictions and message redaction apply to
both views. Anyone allowed to read these log details can see saved passages
even after store access is revoked. Disable prompt storage for tenants
whose document text must stay out of logs.

## Caller identity

By default LiteLLM forwards the client's `user` and `safety_identifier`.
Before routing to any backend that acts for a user, enable the
[caller identity callback](src/caller_identity.py) on every gateway instance.

```yaml
litellm_settings:
  callbacks: caller_identity.stamp
```

The callback removes both client fields from Responses and Chat Completions
for **every deployment**, including providers that use them for tracking.
Only deployments with `caller_identity: true` receive a `safety_identifier`.
It comes from the authenticated key's or token's `user_id`, the same identity
used for [file ownership](#file-ownership).

```yaml
- model_name: agent
  litellm_params:
    model: openai/agent
    api_base: http://agent:8000/v1
    api_key: os.environ/AGENT_API_KEY
  model_info:
    caller_identity: true
```

A caller without a user ID sends neither field. Keep the backend API key
private to the gateway and require a verified user before acting as a
[Files API administrator](ARCHITECTURE.md#files-api-ownership) for that user.
The deployment flag alone has no effect without the callback.

[`verify_caller_identity.py`](tests/verify_caller_identity.py) calls the real
Responses and Chat Completions routes as a user key and a service-account key
that both send forged values, and checks what the provider receives.

## Upstream model metadata

An OpenAI-compatible API can describe its models in fields of its own on
`GET /v1/models`. LiteLLM builds that list itself and drops them.
[`upstream_model_metadata.py`](src/upstream_model_metadata.py), which the image
runs through LiteLLM's `LITELLM_WORKER_STARTUP_HOOKS`, adds them back for any
deployment whose `model_info` sets `upstream_model_metadata: true`, and does
nothing for other deployments:

```python
for model in client.models.list():
    model.model_extra  # every field the API lists for the model
```

LiteLLM's own fields win, and callers still see only the models they may use.
Each proxy process reads an API's list at most once in 30 seconds, for all its
callers and models, following LiteLLM's TLS settings (`SSL_VERIFY`,
`SSL_CERT_FILE`). While the API does not answer, its last list stands and a
warning is logged.

One wildcard deployment covers every model of an API, now and later. Add it in
the Admin UI under **Model Management → Add Model**:

| Field | Value |
| --- | --- |
| Provider | LiteLLM Gateway |
| LiteLLM Model Name(s) | **Custom Model Name (Enter below)**, then `litellm_proxy/*` |
| Public Model Name | `team-a/*` |
| API Base | The API's `/v1` URL as LiteLLM reaches it |
| API Key | The API's key, or `DUMMY` for an API without one |
| Advanced Settings → Model Info | `{"supports_native_streaming": true, "upstream_model_metadata": true}` |

- `litellm_proxy` is LiteLLM's name for the provider type, the only one whose API
  it asks for a model list; `openai/*` lists OpenAI's public models instead. The
  Public Model Name alone sets the prefix, and the **All LiteLLM Gateway Models
  (Wildcard)** choice hides that field.
- Without `supports_native_streaming`, LiteLLM does not know the models stream
  and fakes it.
- Add `"caller_identity": true` to the Model Info of an API that acts for
  [the calling user](#caller-identity).
- One wildcard covers one API address. Entries with the same Public Model Name are
  replicas: LiteLLM balances requests between them, and the metadata comes from
  the first opted-in deployment that lists the model. Give APIs with different
  models different prefixes.
- A more specific name wins, so `team-a/staging/*` or `team-a/report` can point
  elsewhere; set `upstream_model_metadata: true` on each separate entry that
  should keep upstream fields. Delete per-model entries that a wildcard replaces.
  Access to `team-a/*` alone does not list the models of such a separate entry.
- A new model is callable at once, and listed when LiteLLM's model list cache
  expires, after about 17 minutes, or on a restart. An API that does not answer at
  that moment holds the list up for 15 seconds, and its models leave the list
  until it does.

[`verify_upstream_model_metadata.py`](tests/verify_upstream_model_metadata.py)
lists the models of the real proxy app, with a local API behind wildcard and
single deployments.

## Image

One patched source build publishes `homeserver-litellm`, which replaces
upstream's `litellm` image. Like upstream's, it is one image for every
component and runs as uid 65532: upstream's `docker-entrypoint.sh` runs the
proxy by default, or the component its first argument names (`gateway`,
`backend`, `ui`, `migrations`, and the `metrics` and `collector` sidecars),
with upstream's ports and defaults, so upstream's Helm chart can run it in
place of `ghcr.io/berriai/litellm`. The `ui` component serves the patched
dashboard through nginx with upstream's `nginx.conf`. The image includes the SAML and Bedrock realtime extras and the
in-container PgBouncer. It leaves out the LiteAdmin MCP connector, which needs an
Enterprise license to host, the optional LiteAdmin Slack agent
(`--admin-agent`), and the opt-in Rust HTTP server (`litellm-gateway`, from the
`litellm-proxy` package), which runs none of the patched Python code.

### Compose

`apps/litellm.yml` runs the default `proxy` component. `apps/litellm-stack.yml`
follows upstream's componentized Helm chart, with each service running the
image's component named by its command. `litellm-migrate` exits once the
migrations and request-log indexes are in place. The gateway serves the LLM
API, the backend serves the management API, SSO, and MCP, and the UI serves the
dashboard. On the shared hostname, Traefik sends inference requests to the
gateway, dashboard pages and navigation assets to the UI, and other routes to
the backend. Features LiteLLM loads on first use, such as SCIM, run on the
component that receives them.
[`verify_components.py`](tests/verify_components.py) checks that each component
serves the routes the patches and configuration use.

Valkey is required even with one replica each, because the gateway and backend
are separate processes. Through the `REDIS_*` settings, LiteLLM shares rate
limits, spend counters, auth cache invalidation, SSO PKCE state, and job locks.
A key deleted, blocked, or changed on the backend takes effect on every gateway
at once. If Valkey is unreachable at startup, LiteLLM logs a warning and keeps
that state per process.

Both files set `LITELLM_OFFLINE_MODE`, so LiteLLM fetches nothing on its own:
the model cost map, Anthropic beta headers, blog posts, policy templates, and
auto-router presets come from the image's LiteLLM release, and the
latest-release check, breached-password check, and Hugging Face tokenizer
downloads are skipped (those token counts fall back to tiktoken). Configured
destinations, such as LLM providers and the identity provider, are unaffected.

Both files use the same database and configuration; include only one per host.
When switching, remove the old containers, for example with
`up -d --remove-orphans`, so their Traefik routers do not conflict. The gateway
and backend omit `container_name`; raise `deploy.replicas` to scale them. Each
process opens its own Prisma pool of two connections per physical CPU core, plus
one; before replicas approach PostgreSQL's `max_connections`, enable upstream's
in-container PgBouncer on the gateway with `LITELLM_PGBOUNCER_ENABLED`, as the
chart's `database.connectionPool` does. Leave `service.instance.id` unset so the
OpenTelemetry SDK assigns each process its own ID.

## Updating

1. Clone the official `BerriAI/litellm` `v<version>` tag into a fresh temporary
    directory. Set `IMAGE_VERSION` and its resolved `UPSTREAM_COMMIT` in
    `Dockerfile`. Compare upstream's `litellm/deploy/docker/Dockerfile` and
    `docker-entrypoint.sh`, Python/workspace metadata, and UI build with our
    stages; refresh base pins as needed. Check the gateway and backend route
    allowlists under `litellm/runtime/` and the dashboard's exported assets
    against the Traefik rules in `apps/litellm-stack.yml`.
2. Refresh `base-sources.sha256` for every patched file from pristine upstream
    source. Run `scripts/strip_enterprise.py <checkout>` to remove proprietary
    source and its package/workspace entries, preserving unrelated dependency
    pins. Adapt the script if upstream's layout changed.
3. Apply `patches/permanent/` and then `patches/temporary/`, each in name order,
    with `patch --batch --forward --fuzz=0 -p1` inside the checkout. Resolve drift
    by editing upstream code and regenerating separate diffs; follow the
    [removal criteria](#temporary-upstream-workarounds) above. Keep
    authorization, model access, budgets, rate limits, and admin-only UI access
    intact; never enable `premium_user` globally.
4. Run `tests/verify_oss.py <patched-checkout>`, then build from the repository root:

    ```sh
    docker build --progress=plain -t homeserver-litellm:check Dockerfiles/LiteLLM
    ```

    The build rebuilds the OSS dashboard, runs all `verify_*.py` checks against
    the installed proxy, and runs the [integration tests](#integration-tests) and their
    audit of the workarounds. Fix failures without skipping checks or accepting
    patch fuzz. Verify startup with an isolated configuration if entrypoint or
    migration behavior changed; do not restart the live stack for a patch rebase.

    While iterating, add `--build-arg MATURIN_PEP517_ARGS="--profile ci"` to
    compile the Rust native module with upstream's unoptimized `ci` profile; the
    final build and the publish workflow keep the release profile. Test Rust
    patches with `cargo test -p <crate>` in the patched checkout's `litellm/rust`,
    which pins upstream's toolchain.
5. Run `uvx prek run --files <changed-files>`.

Renovate proposes version bumps; each needs the source commit, hashes, patches,
and build checks refreshed. A version-only bump fails the source commit check.
The shared [custom-image workflow](../../docs/RUNNING.md#custom-images)
publishes `homeserver-litellm:<IMAGE_VERSION>` after merge; keep Compose
references on their published `tag@digest` until the rebuilt image exists and
Renovate resolves the new digest.
