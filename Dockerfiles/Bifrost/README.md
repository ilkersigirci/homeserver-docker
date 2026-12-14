# Bifrost

Builds the pinned official Bifrost release with OIDC sign-in, which upstream
ships only in its Enterprise build. [`src/oidc.go`](src/oidc.go) is the whole
feature; [`oidc.patch`](oidc.patch) hooks it into the server's middleware chain
and puts a sign-in button on the login page.

Protocol handling uses `go-oidc` and `golang.org/x/oauth2`. Everything after
sign-in is native Bifrost: a caller acts through a virtual key and an
administrator through a dashboard session, so governance, budgets, rate limits
and logs need no changes and the patch adds no tables or migrations.

## Access tokens

On inference routes one of the stack's
[access tokens](../../docs/AI_GATEWAY.md#access-tokens), sent as
`Authorization: Bearer`, acts as its user's virtual key.

- The first valid token of a user creates their virtual key, named after their
  email or name and their `sub`. The name comes from the token's `email` or
  `name` claim, or from the provider's UserInfo endpoint when the token has
  neither, as with PocketID. The key allows no provider, so the user lists no
  models and reaches none until an administrator allows providers, their keys
  and models on it under Governance → Virtual Keys, with any budgets and rate
  limits. MCP servers follow Bifrost's default for a new key: only those
  allowed for every key.
- The key's ID derives from the issuer and `sub`. Renaming the key keeps it
  attached to its user. Deactivate a key to block its user; a deleted key is
  created again, without access, by the user's next token.
- The key's own value is the user's personal key for tools that run without
  their token. Both credentials share the key's policy and usage.
- A token that names the configured issuer is accepted or refused, never
  passed on: `401 invalid_token`, `403 insufficient_scope`, or `503` while the
  provider's discovery document cannot be read. Every other credential reaches
  Bifrost's native authentication untouched.
- Signing keys are cached, and replaced by the provider's current ones when a
  token names an unknown key ID. A retired key therefore stays trusted until
  the first token signed with its successor arrives; restart Bifrost to drop
  it at once.

## Dashboard login

The login page offers the authorization code flow with PKCE, state and nonce.
A member of the admin group gets the session a password login creates, for one
day: the group is read at sign-in only. A refused sign-in shows a generic
error; the reason is in the container log. The password login stays as the
break-glass path while the provider is down, unless a switch turns it off.

Two switches change the login page, both off by default:

- `BIFROST_OIDC_SSO_ONLY` leaves the provider as the only way to a dashboard
  session: the page drops its password form, and Bifrost refuses a password
  login. While the provider is down nobody can sign in, so turn the switch off
  and recreate the container. The admin username and password stay valid as
  an `Authorization` header on API calls, Bifrost's own credential for
  scripts: keep the password long and random. Sessions that already exist
  last until they expire or sign out.
- `BIFROST_OIDC_AUTO_REDIRECT` sends the login page straight to the provider.
  The page stays after a refused sign-in and after signing out, and when
  opened as `/login?auto_redirect=false`, which reaches the password form.

## Configuration

[`apps/bifrost.yml`](../../apps/bifrost.yml) sets the `BIFROST_OIDC_*`
variables that the head of [`src/oidc.go`](src/oidc.go) documents. The issuer
enables the feature; access tokens and the dashboard login are then configured
independently, and a half-configured login stops the boot.

- Dashboard login: create an OIDC client in the provider with
  `BIFROST_OIDC_REDIRECT_URL` as its callback URL, and store its ID and secret
  in the vault fields [`ansible/host_vars/rpi0.yml`](../../ansible/host_vars/rpi0.yml)
  maps.
- Access tokens: clients and the provider are set up as for any gateway
  ([clients](../../docs/AI_GATEWAY.md#clients),
  [identity providers](../../docs/AI_GATEWAY.md#identity-providers)). The
  dashboard login client needs no API grant.
- Model IDs name Bifrost providers: the `openai/` defaults of
  [`apps/open-webui.yml`](../../apps/open-webui.yml) need a provider named
  `openai`, and Langflow flows a provider named `langflow`
  ([Langflow notes](../LangflowBackend/README.md#expose-a-langflow-flow-through-bifrost)).
- `client.header_filter_config` in
  [`config.json`](../../configs/bifrost/config.json) names the only caller
  header Bifrost passes on, to every provider: the
  [Langflow session header](../LangflowBackend/README.md#conversation-history).

Traefik adds no authentication in front of Bifrost. Inference is closed to
callers without a key or token only while `client.enforce_auth_on_inference`
in [`config.json`](../../configs/bifrost/config.json) is true.

## Updating

`IMAGE_VERSION` selects the official `transports/<version>` tag and the
published image tag; `UPSTREAM_COMMIT` pins that tag's peeled commit. The build
verifies `base-sources.sha256`, applies the patch with zero fuzz, builds and
type-checks the dashboard, and runs the `TestOIDC*` tests in
[`src/oidc_test.go`](src/oidc_test.go) against a fake provider and a real
SQLite config store.

1. Update the release tag and peeled commit in `Dockerfile`. Match the base
    images, build commands and runtime stage to upstream's
    `transports/Dockerfile`, and set `GO_OIDC_VERSION` to the latest `go-oidc`
    release.
2. Refresh `base-sources.sha256` from the pristine source and rebase
    `oidc.patch` onto it. `src/oidc.go` calls unexported upstream helpers; the
    compiler reports any that moved.
3. Build from the repository root and fix failures without skipping tests or
    accepting patch fuzz:

    ```sh
    docker build --progress=plain -t homeserver-bifrost:check Dockerfiles/Bifrost
    ```

4. Run `uvx prek run --files <changed-files>`, then apply the patch again:
    the hooks rewrite blank context lines.

Keep the Compose reference on its published `tag@digest` until the rebuilt
image is published and Renovate resolves the new digest. Remove this image when
an official open-source release provides equivalent OIDC support.
