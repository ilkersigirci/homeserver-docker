# Langflow through OpenAI-compatible gateways

Langflow keeps its native `POST /api/v1/responses` route. The custom backend
implements the supported Responses API contract below for standard clients, whether
they call Langflow directly or through a gateway such as Bifrost or LiteLLM.

```text
OpenAI client or Open WebUI
        |
        | /v1/responses
        v
Optional OpenAI-compatible gateway
        |
        | /api/v1/responses
        v
      Langflow
```

## Image contents

[`openai-responses.patch`](patches/openai-responses.patch) makes the
[base image's](Dockerfile) Responses-shaped endpoint wire compatible with
standard OpenAI clients:

- canonical string or message-array `input`, mapped onto Langflow's
  [session chat history](#conversation-history); stock Langflow accepts only a
  string and rejects message arrays with HTTP 422;
- `input_file.file_id` references and caller `instructions` exposed to flow
  components through the run context; flow authors choose how to use them;
- `input_image.image_url` and `input_image.file_id` content resolved by
  OpenaiFilesAPI into native vision inputs, including the image detail setting;
- OpenAI-standard `Authorization: Bearer` authentication in addition to
  Langflow's `x-api-key`;
- canonical typed Responses SSE events with monotonic sequence numbers,
  replacing legacy `response.chunk` data and the `[DONE]` terminator. The
  image build validates the events against the OpenAI SDK's event models and
  its stream accumulator;
- caller-owned function tools through the explicit **Client Tools Model** component,
  with standard `function_call` / `function_call_output` round trips;
- tool calls that the flow already ran kept out of the output unless the
  caller asks for them, as described in the [endpoint contract](#endpoint-contract).

The image also installs pinned `lfx-openai`, `lfx-openai-compatible`, and
`langchain-openai`, so these providers work without the host package mount.
The mount remains available for additional bundles. The **Responses Input**,
**OpenaiFilesAPI**, and **Client Tools Model** components are loaded from `/app/custom_components` through
`LANGFLOW_COMPONENTS_PATH`.

## Browser login

Traefik's `traefik-oidc-auth` plugin, registered in
[`apps/traefik.yml`](../../apps/traefik.yml), handles Langflow's browser login
through the `langflow-oidc` middleware in
[`coding.yml`](../../configs/traefik3/rules.specific/coding.yml). It
runs the authorization-code flow with PKCE, keeps the encrypted session
cookie, refreshes tokens, and sets `Authorization: Bearer <ID token>` on
upstream requests. Langflow's native external auth validates the issuer, the
audience (`LANGFLOW_CLIENT_ID`), and the signature, then provisions the local
user from the token claims. The backend must stay reachable only through
Traefik.

`langflow-responses-rtr` is the exception: `/api/v1/responses` requests that
carry an API key skip browser OIDC so OpenAI clients and gateways can run
saved flows.

Register `https://langflow.<DOMAINNAME>/oidc/callback` in PocketID. The
Langflow client needs login scopes only; flows call the gateway with
[personal keys](#use-a-gateway-from-a-langflow-flow). For another provider,
such as Keycloak, update the middleware's `Provider` settings and
`LANGFLOW_EXTERNAL_AUTH_*` in [`apps/langflow.yml`](../../apps/langflow.yml).

Langflow provisions regular users and leaves their roles unchanged on login.
Saved flows embed component code. When an image changes a template, the
default `custom_component_admin_only` policy can block those flows with HTTP
403. Keep the owner a regular user. As an administrator, use Langflow's
[upgrade check and selected repairs](https://docs.langflow.org/upgrade-check)
with the installed component bundles. Back up the database before applying
repairs in maintenance mode.

## Endpoint contract

Use one of these base URLs:

- Inside this Compose project: `http://langflow-backend:7860/api/v1`
- Through Traefik: `https://langflow.example.com/api/v1`

Send `POST /responses` with a Langflow API key as either
`Authorization: Bearer <key>` or `x-api-key: <key>`. The `model` value is the
flow's endpoint name or ID; the flow must contain Chat Input and Chat Output
components. Langflow exposes no `/v1` routes, Chat Completions, or
OpenAI-compatible `/models` endpoint, so clients and gateways need the
Responses API and an explicit model mapping. The supported subset accepts text, image URLs
(including base64 image data URLs), image file IDs, and document file IDs. Caller-provided
function tools require the [Client Tools Model](#client-owned-tools) component.
For images, connect OpenaiFilesAPI as described below and enable vision in
the client model's capabilities.

Tools that the flow's components run are part of the flow, not tools the
caller selected. OpenAI clients, Open WebUI among them, run every
`function_call` they receive, and LiteLLM's Chat Completions bridge turns them
into `tool_calls` that Chat clients run, so the response carries only the
answer. To receive the flow's tool calls, send Langflow's
`"include": ["tool_call.results"]`. Each result then arrives as a Langflow
`tool_call` item: after the assistant message when streaming, before it
otherwise.

Gateways may forward caller headers, so the
endpoint ignores `X-LANGFLOW-GLOBAL-VAR-*` overrides; use Langflow's `/run`
API for per-request variables.

## Conversation history

Langflow [groups chat history by session](https://docs.langflow.org/memory#session-id-and-chat-memory).
With an `X-Langflow-Session-Id` header, its value is the session, and each of
its responses gets a unique ID. Without the header, a request with
`previous_response_id` continues that response's session, and any other request
starts a new session. A response ID from a header-named session is not a
session, so continue that conversation with the same header.

When the flow owner's key sends a `safety_identifier`, as LiteLLM's
[caller identity](#expose-a-langflow-flow-through-litellm) does, Langflow's
end-user scoping prefixes the session with that user. End users who send the
same session name or response ID therefore never read or replace each
other's sessions. Other keys' `safety_identifier` is ignored.

A request with `previous_response_id` adds its input to the session. Otherwise
the input is the whole conversation, and with the header the session's stored
messages for this flow and caller are replaced by the request's earlier turns.
The session therefore mirrors the client's conversation, including edited and
regenerated messages; concurrent requests in one conversation and flow can
interleave.

For ordinary flows, a message-array `input` must end with a user message. Its text becomes the
Chat Input message, so components receive only the current question. Earlier
user and assistant messages are stored in the run's session before the flow
starts, as ordinary Langflow chat history, including their image URLs. A file
ID is resolved only for its own run, so stored turns leave out image file IDs,
and messages containing only file IDs are not stored; their IDs remain in the
run's [file references](#file-references). With end-user session scoping
(`LANGFLOW_SERVING_END_USER_HEADER`) enabled, earlier messages in `input` are
rejected with HTTP 400.

Use the stock **Agent** component's built-in chat memory, which Langflow
[recommends for most flows](https://docs.langflow.org/memory#chat-memory-options).
Connect Chat Input to the Agent's **Input**, through OpenaiFilesAPI when the
flow [uses file references](#use-external-files-and-playground-attachments-in-one-flow),
put the flow's system instructions in **Agent Instructions**, and set
**Number of Chat History Messages** (advanced). The Agent reads the session's earlier
messages, up to that limit, and skips the message it is answering. Playground
runs and API requests therefore get the same history behavior. The Agent
lists only tool-capable models; the **OpenAI Compatible** provider marks a
gateway's models as tool-capable.

**Message History** reads the same history but also returns the current
message, which Chat Input stores before other components run.

### Caller instructions

Langflow chat history has no system role, so `instructions` and system or
developer messages are not stored. Responses Input's **Instructions** output
joins them in input order. Open WebUI sends its system prompts as
`instructions`, and LiteLLM's Chat Completions bridge sends leading chat
system messages the same way. Flows ignore them unless the author connects
this output; leave it unconnected to keep API runs identical to Playground
runs, where it is empty. To apply them, add a
`{caller_instructions}` variable to a **Prompt Template** that holds the
flow's instructions, connect **Instructions** to it, and connect the prompt
to **Agent Instructions**. Custom Python components can read
`self.ctx.get("responses_instructions", "")`.

## Search a knowledge base

For a flow that always consults one shared collection, connect **Chat Input →
Responses → Vector Store Search → model**. Set **Vector Store ID**, the
LiteLLM base URL including `/v1` and an administrator service key from a
secret global variable. Choose one to ten passages. Enable
[caller identity](../LiteLLM/README.md#caller-identity) on its gateway route.

The component searches with the authenticated end user's `on_behalf_of`
and the current question. A request without that identity, including the
Playground, is refused. The output is a new message with the question and
filename-labelled excerpts. Keep it out of saved history. Access is checked
on every invocation. Use the file component below for individual attachments.
A store already attached in Open WebUI is searched by the UI for this turn.
Avoid connecting a second search of the same collection in the flow.

## File references

Upload through an external OpenAI-compatible Files API, then include the
returned ID in the Responses request:

```json
{
  "model": "FirstFlow",
  "input": [
    {
      "role": "user",
      "content": [
        {"type": "input_text", "text": "Summarize this document."},
        {"type": "input_file", "file_id": "file-abc123"}
      ]
    }
  ]
}
```

Chat Input receives the last user message's text. The endpoint performs no
file I/O; the request's input, with its file references, reaches the flow
through the run context, and [OpenaiFilesAPI](#use-external-files-and-playground-attachments-in-one-flow)
resolves them. For other handling, such as forwarding the IDs to a model
endpoint that recognizes them, add **Responses → Responses Input**; its
**Input** output is a JSON object with these fields:

- `input`: the original validated input string or message array, preserving
  file references and their message associations.
- `file_ids`: IDs from all input messages in order, including repeated IDs.

Custom Python components read the same input through
`self.ctx.get("responses_input", [])`. This context belongs to the current
run; resend IDs on requests that need them. In the Playground or other run
endpoints it is empty, and **Input** returns `{"input": [], "file_ids": []}`.

Only non-empty `file_id` references are accepted. Inline `file_data` and
`file_url` inputs are rejected with HTTP 400. Keep Chat Input and Chat Output
in the flow.

### Use external files and Playground attachments in one flow

Add **Responses → OpenaiFilesAPI** between Chat Input and the model:

```mermaid
flowchart LR
    ChatInput[Chat Input] -->|Chat Input| Files[OpenaiFilesAPI]
    Files -->|Message| Model[OpenAI or another model]
    Model --> ChatOutput[Chat Output]
```

1. Connect Chat Input's **Chat Message** to OpenaiFilesAPI's **Chat Input**.
2. Connect OpenaiFilesAPI's **Message** to the model's **Input**, replacing
    the direct Chat Input connection. Keep the model connected to Chat Output.
3. Set **Files API Base URL** to LiteLLM's endpoint including `/v1`. Store a
    LiteLLM service-account key with
    [Files API administrator access](../LiteLLM/ARCHITECTURE.md#files-api-ownership)
    in a Langflow secret global variable for **Files API Key**.

Enable [caller identity](../LiteLLM/README.md#caller-identity) on the flow's
LiteLLM deployment. Give the flow owner's Langflow API key only to LiteLLM.
The component sends the authenticated user as `on_behalf_of`, so Files API
applies that user's access to each request. External file IDs require a
user. Without one, an administrator key could read any file by ID. Playground
uploads use the key's own files.

The component resolves external file IDs and uploads Playground documents
(`pdf`, `docx`, `doc`, `pptx`, `ppt`, `xlsx`, `xls`) to the same Files API with
`purpose=user_data`. It uses Langflow's storage readers for local and S3
attachments, preserving their access checks. Upload IDs are cached through
Langflow's configured cache, scoped to endpoint, credential, user,
storage path and content hash. Cache expiration or a missing remote file
causes a new upload. Workers can reuse uploads through a shared cache.

The OpenAI SDK waits for processing before fetching each distinct file's
content. **Processing Timeout** bounds extraction waiting; **Request Timeout**
bounds individual requests. The content endpoint must implement the shared extraction service's
`format` extension: `/files/{id}/content?format=markdown` returns the markdown its
parser made of the document (`text/markdown`), whatever the file type. A
raw-download-only OpenAI Files endpoint is insufficient. The component adds that
markdown with the filename, excluding transport IDs. It
removes resolved native documents from the outgoing attachment list so
Langflow does not parse them again. Original input messages are not mutated.
When Chat Input stores messages, the resolved text is saved for chat memory.

HTTP failures, failed extraction, empty text, and content that is not
`text/markdown` stop the flow. **Maximum Document Characters** limits the combined extracted
text without truncation; use a retrieval flow for larger documents. The
component performs no extraction itself.

For Responses images, the component adds the last user turn's `input_image`
parts to the Message as native image blocks. HTTP(S) URLs and base64 image
data URLs are forwarded to the model without downloading them in Langflow.
An image part must provide exactly one `image_url` or `file_id`; `detail`
accepts `auto`, `low`, or `high`. The selected model must support vision.

Image file IDs use the same Files API credential. The component fetches each
distinct ID's original bytes with `/files/{id}/content`, which returns the
original upload when no `format` is asked for, without waiting for document
extraction.
PNG, JPEG, WebP, and GIF content becomes an inline image for the underlying
model. **Maximum Image Bytes** bounds their combined download size per run;
failed downloads, unsupported media, and empty images stop the flow. Resolved
URLs live in the run context and preserve each reference's detail and turn.
**Client Tools Model** replays every turn, so image file IDs in its history and
tool results are resolved. Other flows answer the latest turn from
[stored history](#conversation-history), so only that turn's image file IDs are
downloaded.

After upgrading the backend image, update the **OpenaiFilesAPI** component
in existing flows and save: Langflow embeds component code in saved flows.
Keep its existing connections and Files API settings.

With no external IDs, supported documents, or Responses images, it returns
the original Chat Input Message without HTTP requests or Files API settings.
Playground images and other attachment types keep Langflow's native handling.

SDK requests follow Langflow's SSRF policy for SDK clients, as its model
providers do: DNS-pinned and without redirects. For a Files API on a private
address, add its host to `LANGFLOW_SSRF_ALLOWED_HOSTS`.

## Open WebUI

Open WebUI reaches flows through its gateway's Responses API
([`apps/open-webui.yml`](../../apps/open-webui.yml)), and each chat keeps one
Langflow session. The gateway is Bifrost or LiteLLM
([AI gateway access](../../docs/AI_GATEWAY.md#gateways)):

- The connection sets `"responses_model_ids": ["langflow/*"]`
  ([image patch](../OpenWebUI/README.md#image-contents)), so `langflow/*`
  models use the Responses API while other models keep Chat Completions. Name
  flows `langflow/<flow>` on either gateway: a
  [LiteLLM deployment](#expose-a-langflow-flow-through-litellm), or a model of
  the [Bifrost provider](#expose-a-langflow-flow-through-bifrost) `langflow`.
- The same connection sends the chat ID as `X-Langflow-Session-Id: {{CHAT_ID}}`,
  and the gateway's own settings forward it. LiteLLM's `model_group_settings`
  in [`configs/litellm/config.yaml`](../../configs/litellm/config.yaml) sends
  caller `x-` headers to `langflow/*` models only. Bifrost's
  `client.header_filter_config` in
  [`configs/bifrost/config.json`](../../configs/bifrost/config.json) sends
  this one header to the provider of every model.

Keep Open WebUI's system model (`SYSTEM_MODEL_EXTERNAL`) on a regular model;
otherwise title generation would also run the flow and replace its session.

## Client-owned tools

Use **Responses → Client Tools Model** when Open WebUI or another caller owns
execution, following [LangChain's tool-calling model](https://docs.langchain.com/oss/python/langchain/models#tool-calling).
Wire the flow as follows:

```text
Chat Input → OpenaiFilesAPI → Client Tools Model → Chat Output
OpenAI (Language Model output) ──────↑
```

Connect Client Tools Model directly to Chat Output: its pending calls travel
on the Message it returns, so the endpoint accepts caller tools only from flows
wired this way. Select **Language Model** on the stock OpenAI component's output. Put the flow's
system prompt on **Client Tools Model**, which also receives the caller's
Responses instructions. Keep the Files API base URL and credential on
OpenaiFilesAPI. Saved flows embed component source: refresh OpenaiFilesAPI and
add Client Tools Model after upgrading the backend image. For document flows,
include this direction in the flow's system prompt: "Use extracted document text
provided in the input directly. Request client tools only for additional
information." Choose a model capable of following instructions with the caller's
full tool catalog; transport compatibility does not guarantee tool-selection
quality.

The component binds the caller's tools with LangChain `bind_tools` and runs one
model turn. It returns pending calls to the caller without executing them. The caller executes its tools and
resends the full conversation, including the assistant `function_call` items
and matching `function_call_output` items. Parallel calls are grouped in one
LangChain `AIMessage`; results become `ToolMessage`s with their original IDs.
Malformed or incomplete transcripts fail before flow execution. Function tool
schemas are checked with the OpenAI SDK; explicit `strict` settings pass through
to the model provider. Before emitting calls, the component checks tool names,
unique IDs, finite JSON arguments, `tool_choice`, and `parallel_tool_calls`.
The caller remains responsible for validating arguments and authorizing tool
execution against its own tool definitions.

This path uses the supplied conversation, without a second tool-history store.
It requires stateless replay; omit `previous_response_id`. Responses objects are
not stored or retrievable, and responses report `store=false`. Native Chat
Input/Output message history remains controlled by the flow's storage settings.
Open WebUI's
`ENABLE_RESPONSES_API_STATEFUL=false` is its default. Playground runs have no
caller tools and invoke the same model with the current input. For native
Langflow agent memory and server-executed tools, use the stock Agent instead.

The endpoint accepts `metadata` and `user` labels and echoes them in the response.
It accepts `safety_identifier` as the end user for [session scoping](#conversation-history)
and [Files API ownership](#use-external-files-and-playground-attachments-in-one-flow).
With Client Tools Model, `temperature`, `top_p`, and `max_output_tokens` are bound
to the selected LangChain model; provider restrictions still apply. Other flows
configure generation parameters in their model component.

Unsupported options return HTTP 400 before the flow runs. These include background
mode, `store=true`, structured output formats, reasoning controls, deferred or
programmatic tools, and file references in tool results. Tool results support
strings or text/image parts; callers must extract documents before returning them
as tool results. Plain-text format and disabled truncation are accepted. Missing
flows return 404, and untyped execution failures return 500.

The Responses endpoint supports both JSON and SDK-compatible SSE. Client Tools
Model streams text through Langflow's native token streaming, as stock model
components do, and emits complete function arguments when the turn ends. Tool
calls are validated then, so a turn with invalid calls fails after its text has
streamed. Tool-only turns contain only function calls in both JSON and SSE. Closing a stream cancels and awaits the
flow task. Usage is Chat Output's native total over the model components
before it, in the OpenAI SDK's usage schema. Langflow keeps no cache or
reasoning breakdowns, so those counters are zero. Server-executed tool traces
stay separate and never become pending client calls.

Verify a deployed flow using the OpenAI SDK and an API key in `OPENAI_API_KEY`:

```bash
python tests/verify_client_tools.py --base-url https://litellm.example.com/v1 --model langflow/FirstFlow
```

This checks JSON and SSE, call-ID correlation, and a final answer using a random
tool result. It executes no external tool or business operation.

Keep Open WebUI's built-in tools available. Model routing and access remain in
the gateway; this integration needs no Open WebUI model record or per-model
tool disable override. Files API document and image IDs are resolved by OpenaiFilesAPI;
images remain vision inputs. Playground documents are uploaded to the same
Files API for extraction.

## Gateways

### Use a gateway from a Langflow flow

1. Get the user's own key at the gateway: a
    [personal LiteLLM virtual key](../LiteLLM/ARCHITECTURE.md#personal-virtual-keys),
    or the value of the user's
    [Bifrost virtual key](../Bifrost/README.md#access-tokens).
2. Configure Langflow's stock **OpenAI Compatible** model provider once with
    the gateway's Base URL, ending in `/v1`, and that key. Langflow stores
    both as the user's own global variables and lists the models the key may
    use.

The gateway may run on another machine, so use its HTTPS name. That name
resolves to a LAN address, which Langflow blocks by default, so
`LANGFLOW_SSRF_ALLOWED_HOSTS` ([`apps/langflow.yml`](../../apps/langflow.yml))
lists the gateway's host.

**Design choice.** Open WebUI forwards each user's OAuth token to the gateway,
but Langflow runs flows server-side (API calls, webhooks, background jobs)
where no user token exists. Acting for users with one shared deployment
credential would need custom trust code in both the gateway and Langflow, and
that credential, reachable from flow code, could spend any user's budget. A
personal key uses only native features of both products and can spend only
its owner's budget. The trade-off: each user holds a key.

### Expose a Langflow flow through LiteLLM

In LiteLLM's Admin UI, create an **OpenAI** deployment with a custom model
name starting with `langflow/`, the only deployments that receive a caller's
[session header](#conversation-history)
([`configs/litellm/config.yaml`](../../configs/litellm/config.yaml)). Preserve
existing fields and add:

- **Model Info**: `{"mode": "responses", "supports_function_calling": true, "supports_native_streaming": true, "caller_identity": true}`.
- **LiteLLM Params**: remove `tools`, `tool_choice`, and `parallel_tool_calls`
  from `additional_drop_params` for flows wired with Client Tools Model.

The equivalent static configuration is:

```yaml
model_list:
  - model_name: langflow/FirstFlow
    litellm_params:
      model: openai/FirstFlow
      api_base: https://langflow.example.com/api/v1
      api_key: os.environ/LANGFLOW_API_KEY
    model_info:
      mode: responses
      supports_function_calling: true
      supports_native_streaming: true
      caller_identity: true # The end user who owns the session and files
```

Only enable caller tools after the backend and saved flow have been upgraded.
Flows without Client Tools Model reject nonempty caller tool lists; keep their
LiteLLM tool capability disabled and retain their parameter drops.

LiteLLM sends Responses requests, such as Open WebUI's, to the flow
unchanged; `mode: responses` lets Chat Completions callers reach it through
LiteLLM's bridge. Leave `use_chat_completions_api` off
([endpoint contract](#endpoint-contract)).
The flow runs as the Langflow API key's owner, so its nested LiteLLM calls use
that owner's key and budget. Use the flow owner's key: the endpoint trusts
caller identity only from it. Control who may call the flow with LiteLLM model
access.

Clients can then use LiteLLM's normal Responses endpoint and their own
credential:

```bash
curl -fsS "https://litellm.example.com/v1/responses" \
  --no-buffer \
  -H "Authorization: Bearer $LITELLM_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "langflow/FirstFlow",
    "input": "Who are you?",
    "stream": true
  }'
```

### Shared flows

To offer a flow to many users, run it as a service and charge callers a
tariff:

1. In LiteLLM, create a key with no personal owner (e.g. alias
    `shared-flows`), limited to the models the flow uses and capped with
    `max_budget`, `budget_duration`, and RPM/TPM limits. The cap bounds
    runaway or underpriced flows.
2. In Langflow, publish the flow from a dedicated account whose OpenAI
    Compatible provider uses that key, and put that account's Langflow API key
    in the LiteLLM deployment.
3. Set `input_cost_per_token` and `output_cost_per_token` on the deployment.
    Each caller is charged from the usage Langflow reports, which may not
    include every internal call, so price with margin.

Caller spend on the flow model is the chargeback; the `shared-flows` key's
spend is the actual cost. Callers' own model restrictions do not apply inside
the flow.

### Expose a Langflow flow through Bifrost

In Bifrost's dashboard, add a custom provider named `langflow`, the prefix
[Open WebUI](#open-webui) expects, with the OpenAI format and Base URL
`https://langflow.example.com/api`; Bifrost appends `/v1/responses`. Allow its
Responses, Responses stream and List models requests only.

- Add the flow owner's Langflow API key to the provider, with the flows'
  endpoint names as the key's models. Langflow has no model listing, so
  Bifrost's own listing with the key fails, and it lists those names instead,
  as `langflow/<flow>`.
- On each user's virtual key, allow the provider, its key and the flows the
  user may call ([access tokens](../Bifrost/README.md#access-tokens)).
- Bifrost does not tell the flow who is calling, and passes on a
  `safety_identifier` as the caller sent it. Langflow believes that value from
  the flow owner's key ([conversation history](#conversation-history)), so
  any caller can name any end user. Expose through Bifrost only flows that do
  not act on their caller's identity; a flow that does, such as for
  [file references](#file-references), stays behind LiteLLM.

Clients then call Bifrost's Responses endpoint with `langflow/<flow>` and
their own credential, as in the [LiteLLM example](#expose-a-langflow-flow-through-litellm).
