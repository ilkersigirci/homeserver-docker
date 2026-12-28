"""Forward the OpenAI Files and Vector Stores APIs to the one configured Files service."""

import asyncio
import json
import logging
import os
import re
from contextlib import AsyncExitStack, asynccontextmanager
from datetime import datetime
from http.cookiejar import CookieJar, DefaultCookiePolicy
from uuid import uuid4

import httpx2
from fastapi import APIRouter, Depends, HTTPException, Request, Response
from fastapi.responses import StreamingResponse
from starlette.requests import ClientDisconnect

from litellm.litellm_core_utils.litellm_logging import Logging
from litellm.litellm_core_utils.redact_messages import MESSAGE_REDACTION_ENABLE_HEADERS, should_redact_message_logging
from litellm.llms.custom_httpx.http_handler import get_ssl_configuration
from litellm.proxy._types import UserAPIKeyAuth
from litellm.proxy.auth.user_api_key_auth import user_api_key_auth
from litellm.proxy.common_utils.http_parsing_utils import safe_set_request_parsed_body
from litellm.proxy.litellm_pre_call_utils import (
    LiteLLMProxyRequestSetup,
    get_chain_id_from_headers,
    key_and_team_logging_fields,
)
from litellm.proxy.openai_files_endpoints import files_endpoints as files
from litellm.proxy.spend_tracking.spend_tracking_utils import (
    _sanitize_request_body_for_spend_logs_payload,
    stores_full_prompts_in_spend_logs,
)


@asynccontextmanager
async def _lifespan(app):
    # Reuse connections for range reads and polling. Never share backend cookies between callers.
    async with httpx2.AsyncClient(
        trust_env=False,
        verify=get_ssl_configuration(),
        cookies=CookieJar(policy=DefaultCookiePolicy(allowed_domains=[])),
    ) as client:
        app.state.files_http = client
        yield


router = APIRouter(lifespan=_lifespan)
_UPLOAD = "files.create"
_FILES = {
    "": {"GET": "list", "POST": "create"},
    "/{file_id}": {"GET": "retrieve", "DELETE": "delete"},
    "/{file_id}/content": {"GET": "content"},
}
_CONTENT = "vector_stores.files.content"
_PATHS = {
    "": {"GET": "list", "POST": "create"},
    "/options": {"GET": "options"},
    "/{vector_store_id}": {"GET": "retrieve", "POST": "update", "DELETE": "delete"},
    "/{vector_store_id}/search": {"POST": "search"},
    "/{vector_store_id}/files": {"GET": "files.list", "POST": "files.create"},
    "/{vector_store_id}/files/{file_id}": {"GET": "files.retrieve", "POST": "files.update", "DELETE": "files.delete"},
    "/{vector_store_id}/files/{file_id}/content": {"GET": "files.content"},
    "/{vector_store_id}/files/{file_id}/retry": {"POST": "files.retry"},
    "/{vector_store_id}/file_batches": {"POST": "file_batches.create"},
    "/{vector_store_id}/file_batches/{batch_id}": {"GET": "file_batches.retrieve"},
    "/{vector_store_id}/file_batches/{batch_id}/cancel": {"POST": "file_batches.cancel"},
    "/{vector_store_id}/file_batches/{batch_id}/files": {"GET": "file_batches.list_files"},
}


def _json_object(raw: bytes) -> dict:
    try:
        value = json.loads(raw)
    except ValueError:
        return {}
    return value if isinstance(value, dict) else {}


async def _team_names(operation: str, body: bytes) -> bytes:
    """Decorate only the groups authorized by Files, using SCIM's existing team aliases."""
    from litellm.proxy.proxy_server import prisma_client

    if prisma_client is None:
        return body
    payload = _json_object(body)
    options = operation == "vector_stores.options"
    stores = payload.get("data", []) if operation == "vector_stores.list" else [payload]
    if options:
        ids = set(payload.get("group_ids", [])) | set(payload.get("share_group_ids", []))
    else:
        ids = {row.get("group_id") or row.get("shared_group_id") for row in stores} - {None}
    if not ids:
        return body

    logger = logging.getLogger(__name__)
    try:
        # Project just these two columns. A full Team record can contain a large roster.
        async with asyncio.timeout(1):
            teams = await prisma_client.db.litellm_teamtable.group_by(
                by=["team_id", "team_alias"], where={"team_id": {"in": [f"keycloak-{key}" for key in ids]}}
            )
    except Exception as exc:
        logger.warning("Knowledge team names unavailable (%s)", type(exc).__name__)
        return body
    names = {team["team_id"].removeprefix("keycloak-"): team["team_alias"] for team in teams if team["team_alias"]}
    if len(names) < len(ids):
        logger.debug("Missing %d knowledge team aliases", len(ids) - len(names))
    if options:
        payload["group_names"] = names
    else:
        for row in stores:
            key = row.get("group_id") or row.get("shared_group_id")
            if key in names:
                row["group_name"] = names[key]
    return json.dumps(payload, separators=(",", ":")).encode()


async def _request_details(request: Request) -> dict:
    # LiteLLM persists only proxy_server_request.body. A GET has no JSON body of its own.
    fields = {"limit", "order", "before", "after", "filter", "include_permissions", "on_behalf_of"}
    return _sanitize_request_body_for_spend_logs_payload({
        "method": request.method,
        "path": request.url.path,
        "query": {k: v for k, v in request.query_params.items() if k in fields},
        "body": _json_object(await request.body()) if request.method == "POST" else {},
    })


async def _log(
    request: Request, user: UserAPIKeyAuth, upstream: httpx2.Response | None, call_id: str, start: datetime, original: bool
) -> None:
    """Emit a single pass-through event, including payloads only when full prompt storage is allowed."""
    from litellm.proxy.proxy_server import proxy_config, proxy_logging_obj

    end = datetime.now()
    operation = request.scope["route"].name
    status = upstream.status_code if upstream is not None else 503
    store_id = request.path_params.get("vector_store_id")
    event = Logging(
        model=operation, messages=[], stream=False, call_type="pass_through_endpoint",
        start_time=start, litellm_call_id=call_id, function_id="",
        litellm_trace_id=get_chain_id_from_headers(dict(request.headers)),
        kwargs=dict(key_and_team_logging_fields(user, proxy_config)),
    )
    tenant = LiteLLMProxyRequestSetup.get_tenant_logging_metadata(user)
    # Gate both viewers together. Native vector redaction masks passages but retains the query.
    capture = (
        upstream is not None
        and upstream.is_success
        and operation.startswith("vector_stores.")
        and operation != _CONTENT
        and stores_full_prompts_in_spend_logs(tenant)
        and not should_redact_message_logging({"standard_callback_dynamic_params": event.standard_callback_dynamic_params})
        and not any(request.headers.get(name) for name in MESSAGE_REDACTION_ENABLE_HEADERS)
    )
    created = operation == "vector_stores.create" and status < 300
    response = _json_object(upstream.content) if upstream is not None and (capture or created) else {}
    if created:
        store_id = response.get("id")
    tags = [operation.partition(".")[0], f"http:{status}"]
    if store_id:
        tags.append(store_id)
    if original:
        tags.append("format:original")
    params = LiteLLMProxyRequestSetup.add_user_api_key_auth_to_request_metadata(
        {"metadata": {"tags": tags, **tenant}, "no-log": not capture}, user, "metadata"
    )
    # LiteLLM uses the result's top-level ID as the spend row's unique key.
    result: dict = {"id": call_id}
    if capture:
        details = await _request_details(request)
        params["proxy_server_request"] = {"body": details}
        result["body"] = _sanitize_request_body_for_spend_logs_payload(response)
        if operation == "vector_stores.search" and isinstance(response.get("data"), list):
            question = details["body"].get("query", "")
            event.model_call_details["vector_store_request_metadata"] = [{
                "vector_store_id": store_id, "custom_llm_provider": "openai",
                "start_time": start.timestamp(), "end_time": end.timestamp(),
                "query": "\n".join(question) if isinstance(question, list) else question,
                "vector_store_search_response": result["body"],
            }]
    event.update_environment_variables(litellm_params=params, optional_params={}, custom_llm_provider="openai")
    # Embeddings are billed separately.
    event.model_call_details["response_cost"] = 0.0
    if status < 400:
        await event.dispatch_success_handlers(
            result=result, start_time=start, end_time=end, cache_hit=False,
        )
    else:
        await proxy_logging_obj.post_call_failure_hook(
            request_data={**event.model_call_details, "litellm_logging_obj": event, "metadata": params["metadata"]},
            original_exception=HTTPException(status, "Files backend request failed."),
            user_api_key_dict=user,
            dispatched_call_type=event.call_type,
        )


async def _lifetime():
    # A disconnect can precede iteration. Close the response to return its connection to the pool.
    async with AsyncExitStack() as stack:
        yield stack


async def preserve_upload(request: Request) -> None:
    # LiteLLM auth accepts a cached body for opaque pass-through requests. No
    # form field can select a model, credential or upstream for this route.
    safe_set_request_parsed_body(request, {})


def backend_headers(configured: dict, user: UserAPIKeyAuth) -> httpx2.Headers:
    headers = httpx2.Headers({
        name: value for name, value in (configured.get("extra_headers") or {}).items()
        if not name.lower().startswith("x-litellm-user_api_key_")
    })
    headers["Authorization"] = f"Bearer {configured['api_key']}"
    key = LiteLLMProxyRequestSetup.get_sanitized_user_information_from_key(user_api_key_dict=user)
    for field in ("user_api_key_user_id", "user_api_key_team_id", "user_api_key_auth_metadata"):
        if (value := key.get(field)) is not None:
            headers[f"x-litellm-{field}"] = json.dumps(value) if isinstance(value, dict) else str(value)
    return headers


async def forward(
    request: Request,
    user: UserAPIKeyAuth = Depends(user_api_key_auth),
    stack: AsyncExitStack = Depends(_lifetime, scope="request"),
) -> Response:
    """Use the authenticated caller, the configured target and the original query."""
    configured = files.files_config and files.get_files_provider_config(custom_llm_provider="openai")
    if not configured or not configured.get("api_base") or not configured.get("api_key"):
        raise HTTPException(503, "No OpenAI Files backend configured.")
    if any(not re.fullmatch(r"[A-Za-z0-9_-]{1,512}", value) for value in request.path_params.values()):
        raise HTTPException(404, "Unknown vector store resource.")
    query = request.query_params
    delegates = query.getlist("on_behalf_of")
    if any(k.startswith("on_behalf_of[") for k in query) or (
        delegates and (len(delegates) != 1 or not delegates[0].strip())
    ):
        raise HTTPException(400, "Expected one nonempty on_behalf_of query parameter.")
    route = request.scope["route"]
    upload = route.name == _UPLOAD
    content = route.name in (_CONTENT, "files.content")
    original = content and query.get("format") == "original"
    seekable = original or (route.name == _CONTENT and query.get("format") == "preview")
    headers = backend_headers(configured, user)
    if upload:
        # This Files service does not support expiry. Never silently weaken a team policy.
        if (user.team_metadata or {}).get("enforced_file_expires_after") is not None:
            raise HTTPException(400, "The Files service does not support enforced expiration.")
        media = request.headers.get("content-type", "")
        length = request.headers.get("content-length", "")
        if media.partition(";")[0].strip().lower() != "multipart/form-data":
            raise HTTPException(415, "Expected a multipart file.")
        if not re.fullmatch(r"[0-9]+", length):
            raise HTTPException(411, "Content-Length is required.")
        headers["Content-Length"] = length
        headers["Content-Type"] = media
    else:
        headers["Content-Type"] = "application/json"
    if content:
        headers["Accept-Encoding"] = "identity"
    if seekable and "range" in request.headers:
        headers["Range"] = request.headers["range"]
    suffix = route.path.removeprefix("/openai").removeprefix("/v1").format_map(request.path_params)
    url = configured["api_base"].rstrip("/") + suffix
    call_id = str(uuid4())
    start = datetime.now()
    # Files hashes and persists the upload before returning its ID. Match
    # WebUI's five-minute read budget without extending connection or write timeouts.
    timeout = httpx2.Timeout(60, read=300) if upload else 60
    try:
        upstream = await stack.enter_async_context(
            request.app.state.files_http.stream(
                request.method,
                url,
                params=query.multi_items(),
                timeout=timeout,
                content=request.stream() if upload else await request.body(),
                headers=headers,
            )
        )
        # The index can contain an entire document. Neither representation
        # needs parsing or buffering for the metadata-only log.
        stream = content and upstream.is_success
        if not stream:
            await upstream.aread()
    except ClientDisconnect:
        raise HTTPException(400, "Upload cancelled.") from None
    except httpx2.HTTPError:
        upstream = None
    try:
        await _log(request, user, upstream, call_id, start, original=original)
    except Exception as exc:
        # Losing a log must never turn a committed write into a retry.
        logging.getLogger(__name__).warning("Could not log vector store request %s (%s)", call_id, type(exc).__name__)
    if upstream is None:
        # A lost response can follow a committed write. Suppress automatic SDK retries.
        error_headers = {"x-litellm-call-id": call_id}
        if request.method != "GET":
            error_headers["x-should-retry"] = "false"
        raise HTTPException(503, "Files backend unavailable.", headers=error_headers)
    allowed = {"content-type", "x-should-retry", "openai-poll-after-ms", "retry-after"}
    if stream:
        allowed.update({"content-length", "content-encoding", "cache-control"})
    if seekable:
        allowed.update({"accept-ranges", "content-range"})
    response_headers = {key: value for key, value in upstream.headers.items() if key in allowed}
    response_headers["x-litellm-call-id"] = call_id
    if stream:
        return StreamingResponse(upstream.aiter_raw(), upstream.status_code, response_headers)
    body = upstream.content
    if upstream.is_success and route.name in {"vector_stores.options", "vector_stores.list", "vector_stores.retrieve"}:
        body = await _team_names(route.name, body)
    return Response(body, upstream.status_code, response_headers)


def register(resource: str, paths: dict, prefixes: tuple[str, ...]) -> None:
    for prefix in prefixes:
        for suffix, methods in paths.items():
            for method, action in methods.items():
                name = f"{resource}.{action}"
                router.add_api_route(
                    f"{prefix}/{resource}{suffix}",
                    forward,
                    methods=[method],
                    name=name,
                    tags=[resource],
                    dependencies=[Depends(preserve_upload)] if name == _UPLOAD else [],
                    include_in_schema=prefix == "/v1",
                )


register("vector_stores", _PATHS, ("/v1", ""))
# Other deployments of this image keep LiteLLM's native provider routing.
if os.getenv("FILES_API_BASE_URL"):
    register("files", _FILES, ("/v1", "", "/openai/v1"))
