# AI Gateway Access

How an app calls models as its signed-in user. The identity provider issues an
access token for the LLM API, the app sends it, and the AI gateway validates it
and applies that user's policy. The flow is standard OAuth 2.0, so it depends
on neither the provider nor the gateway:
[Bifrost](../Dockerfiles/Bifrost/README.md) and
[LiteLLM](../Dockerfiles/LiteLLM/ARCHITECTURE.md) accept the same token.

## Access tokens

The LLM API is an OAuth 2.0 protected resource, and its tokens are
[RFC 9068](https://www.rfc-editor.org/rfc/rfc9068.html#section-4) JWT access
tokens. A gateway validates one locally and accepts it only with:

- a signature by one of the issuer's published keys, asymmetric algorithms
  only;
- the exact issuer and the LLM API audience;
- the `typ: at+jwt` header, which rejects ID tokens;
- `exp` and a non-empty `sub`;
- the `llm:invoke` permission in the space-delimited `scope` claim.

The issuer is fixed by configuration, so `sub` alone identifies the user
([OIDC claim stability](https://openid.net/specs/openid-connect-core-1_0.html#ClaimStability));
users are never joined by email. Following
[RFC 9700](https://www.rfc-editor.org/rfc/rfc9700.html#section-2.3), the
audience and scope restrict what a token may do, and the user's own
entitlements at the gateway apply within that. Validation is local, so a
revoked token stays valid until `exp`.

## Clients

- An OAuth client requests `llm:invoke` for the LLM API resource
  ([identity providers](#identity-providers)), sends
  `Authorization: Bearer <access token>`, and refreshes the token itself. Grant
  the permission as user-delegated access only, never to client-credentials
  clients.
- Open WebUI ([`apps/open-webui.yml`](../apps/open-webui.yml)) adds
  `llm:invoke` to `OAUTH_SCOPES`, sends the resource in
  `OAUTH_AUTHORIZE_PARAMS`, and forwards the token with
  `auth_type: system_oauth` for chat, images, speech and voice calls.
- A tool that runs without the user's token, such as a
  [Langflow flow](../Dockerfiles/LangflowBackend/README.md#use-a-gateway-from-a-langflow-flow),
  uses the user's own key at the gateway. Token and key share one policy and
  one usage record.

### CLI

OpenCode uses [opencode-oauth](https://github.com/kevinpark1217/opencode-oauth#setup)
for browser sign-in and automatic token refresh without a personal API key.
Register a public OIDC client with authorization code flow, PKCE (S256),
refresh tokens and the redirect URI `http://127.0.0.1:51121/callback`.
Grant it delegated `llm:invoke` access.

Adapt this example in `~/.config/opencode/opencode.jsonc`. Omit `resource`
if the [identity provider](#identity-providers) sets the LLM API audience
through a client scope.

```json
{
  "plugins": [
    {
      "package": "opencode-oauth@0.9.0",
      "options": {
        "provider": "gateway",
        "clientID": "opencode",
        "issuer": "https://id.example.com",
        "scope": "openid offline_access llm:invoke",
        "resource": "https://llm.example.com",
        "port": 51121
      }
    }
  ],
  "providers": {
    "gateway": {
      "name": "AI Gateway",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": { "baseURL": "https://gateway.example.com/v1" }
    }
  }
}
```

Run `opencode auth login gateway` and sign in through the browser.

## Gateways

The `AIGATEWAY_*` variables of
[`defaults/main.yml`](../ansible/roles/homeserver_rbw_env/defaults/main.yml)
name the gateway the clients call. Both gateways read
the same issuer, audience and scope, and each keeps its own users:

| | Bifrost | LiteLLM |
| --- | --- | --- |
| Token settings | `BIFROST_OIDC_*` in [`apps/bifrost.yml`](../apps/bifrost.yml) | `JWT_*` in [`apps/litellm.yml`](../apps/litellm.yml) |
| A user is | a virtual key | an Internal User |
| A new user | reaches no model until an administrator grants access | lists models; a zero budget blocks paid calls |
| The user's own key | that virtual key's value | a virtual key the user owns |
| Model IDs | `<provider>/<model>` | the deployment's model name |
| After the provider rotates its signing key | follows with the next token | needs a restart |
| Tells a model backend who is calling | no | yes |
| Details | [README](../Dockerfiles/Bifrost/README.md#access-tokens) | [ARCHITECTURE](../Dockerfiles/LiteLLM/ARCHITECTURE.md#oauth-20-resource-server) |

Open WebUI also uses its chat connection for document extraction and
[Knowledge](../Dockerfiles/OpenWebUI/README.md#vector-stores). These depend
on the [LiteLLM Files backend](../Dockerfiles/LiteLLM/README.md#files-api).
Its authorization service must recognize the same user IDs as the gateway.
Before switching gateways, verify that the replacement supports those
routes and preserves the caller's identity.

To switch gateways:

1. Point every `AIGATEWAY_*` variable in the vault at the other gateway: its
    base URL, its host, and a key it issued. Then sync the environment and
    redeploy the clients ([RUNNING.md](RUNNING.md#deploy-from-coding)).
2. Grant each user access on the new gateway. Users, grants and usage do not
    move.
3. Keep the model IDs the clients use, such as Open WebUI's `openai/` defaults
    and `langflow/` flows
    ([Langflow notes](../Dockerfiles/LangflowBackend/README.md#open-webui)).

## Identity providers

- PocketID issues RFC 9068 tokens for its APIs: define the API resource, add
  the `llm:invoke` permission, and grant it per client
  ([PocketID APIs](https://pocket-id.org/docs/guides/apis)). Clients
  request it with `resource=https://llm.$BASE_DOMAINNAME`.
- Keycloak 26.2+: on every client that calls a gateway, enable *Use "at+jwt"
  as access token header type* (Advanced → Fine grain OpenID Connect
  configuration). It is off by default, and a gateway rejects the plain `JWT`
  header with 401. Create a client scope named `llm:invoke` with an Audience
  mapper and link it only to clients with service accounts off. Keycloak does
  not implement RFC 8707 `resource`, so leave Open WebUI's
  `OAUTH_AUTHORIZE_PARAMS` unset. Issuer: `https://<host>/realms/<realm>`.
- Pairwise subjects differ per client; configure a shared identity so one
  human maps to one user across applications.
- To switch providers, update each gateway's token settings, LiteLLM's Admin
  UI SSO, and each client's login, such as
  [Langflow's](../Dockerfiles/LangflowBackend/README.md#browser-login). The
  switch changes every `sub`: each user starts again from the gateway's
  defaults, so grant their access again.
