"""Forward the OpenAI Vector Stores API to the one configured Files service."""

import json
import logging
import re
from datetime import datetime
from uuid import uuid4

import httpx2
from fastapi import APIRouter, Depends, HTTPException, Request, Response

from litellm.litellm_core_utils.litellm_logging import Logging
from litellm.litellm_core_utils.redact_messages import MESSAGE_REDACTION_ENABLE_HEADERS, should_redact_message_logging
from litellm.llms.custom_httpx.http_handler import get_ssl_configuration
from litellm.proxy._types import UserAPIKeyAuth
from litellm.proxy.auth.user_api_key_auth import user_api_key_auth
from litellm.proxy.litellm_pre_call_utils import LiteLLMProxyRequestSetup, key_and_team_logging_fields
from litellm.proxy.openai_files_endpoints import files_endpoints as files
from litellm.proxy.spend_tracking.spend_tracking_utils import (
    _sanitize_request_body_for_spend_logs_payload,
    stores_full_prompts_in_spend_logs,
)

router = APIRouter(tags=["Vector Stores"])
_PATHS = {
    "": {"GET": "list", "POST": "create"},
    "/options": {"GET": "options"},
    "/{vector_store_id}": {"GET": "retrieve", "POST": "update", "DELETE": "delete"},
    "/{vector_store_id}/search": {"POST": "search"},
    "/{vector_store_id}/files": {"GET": "files.list", "POST": "files.create"},
    "/{vector_store_id}/files/{file_id}": {"GET": "files.retrieve", "POST": "files.update", "DELETE": "files.delete"},
    "/{vector_store_id}/files/{file_id}/content": {"GET": "files.content"},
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
    request: Request, user: UserAPIKeyAuth, upstream: httpx2.Response | None, call_id: str, start: datetime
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
        kwargs=dict(key_and_team_logging_fields(user, proxy_config)),
    )
    tenant = LiteLLMProxyRequestSetup.get_tenant_logging_metadata(user)
    # Gate both viewers together. Native vector redaction masks passages but retains the query.
    capture = (
        upstream is not None
        and upstream.is_success
        and operation != "vector_stores.files.content"
        and stores_full_prompts_in_spend_logs(tenant)
        and not should_redact_message_logging({"standard_callback_dynamic_params": event.standard_callback_dynamic_params})
        and not any(request.headers.get(name) for name in MESSAGE_REDACTION_ENABLE_HEADERS)
    )
    created = operation == "vector_stores.create" and status < 300
    response = _json_object(upstream.content) if upstream is not None and (capture or created) else {}
    if created:
        store_id = response.get("id")
    tags = ["vector_stores", f"http:{status}"]
    if store_id:
        tags.append(store_id)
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
            original_exception=HTTPException(status, "Vector store request failed."),
            user_api_key_dict=user,
            dispatched_call_type=event.call_type,
        )


async def forward(request: Request, user: UserAPIKeyAuth = Depends(user_api_key_auth)) -> Response:
    """Use the authenticated caller, the configured target and the original query."""
    configured = files.files_config and files.get_files_provider_config(custom_llm_provider="openai")
    if not configured or not configured.get("api_base") or not configured.get("api_key"):
        raise HTTPException(503, "No OpenAI Files backend configured.")
    if any(not re.fullmatch(r"[A-Za-z0-9_-]{1,512}", value) for value in request.path_params.values()):
        raise HTTPException(404, "Unknown vector store resource.")
    # As on /files, reject an ambiguous delegate before sending anything.
    files._file_backend_fields(request.query_params)
    data = {"extra_headers": configured.get("extra_headers")}
    files.add_user_information_headers(data, user, "openai")
    headers = httpx2.Headers(data["extra_headers"])
    headers["Authorization"] = f"Bearer {configured['api_key']}"
    headers["Content-Type"] = "application/json"
    suffix = request.scope["route"].path.partition("/vector_stores")[2].format_map(request.path_params)
    url = configured["api_base"].rstrip("/") + "/vector_stores" + suffix
    call_id = str(uuid4())
    start = datetime.now()
    try:
        async with httpx2.AsyncClient(timeout=60, trust_env=False, verify=get_ssl_configuration()) as client:
            upstream = await client.request(
                request.method,
                url,
                params=request.query_params.multi_items(),
                content=await request.body(),
                headers=headers,
            )
    except httpx2.HTTPError:
        upstream = None
    try:
        await _log(request, user, upstream, call_id, start)
    except Exception as exc:
        # Losing a log must never turn a committed write into a retry.
        logging.getLogger(__name__).warning("Could not log vector store request %s (%s)", call_id, type(exc).__name__)
    if upstream is None:
        # A lost response can follow a committed write. Suppress automatic SDK retries.
        error_headers = {"x-litellm-call-id": call_id}
        if request.method != "GET":
            error_headers["x-should-retry"] = "false"
        raise HTTPException(503, "Files backend unavailable.", headers=error_headers)
    response = Response(
        content=upstream.content,
        status_code=upstream.status_code,
        headers={
            key: value
            for key, value in upstream.headers.items()
            if key in {"content-type", "x-should-retry", "openai-poll-after-ms", "retry-after"}
        },
    )
    response.headers["x-litellm-call-id"] = call_id
    return response


for prefix in ("/v1/vector_stores", "/vector_stores"):
    for suffix, methods in _PATHS.items():
        for method, action in methods.items():
            router.add_api_route(
                prefix + suffix,
                forward,
                methods=[method],
                name=f"vector_stores.{action}",
                include_in_schema=prefix.startswith("/v1/"),
            )
