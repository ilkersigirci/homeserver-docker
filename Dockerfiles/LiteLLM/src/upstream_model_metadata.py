"""Keep an upstream API's own model fields in ``GET /v1/models``.

LiteLLM builds the list itself and drops every field OpenAI does not define.
A deployment whose ``model_info`` sets ``upstream_model_metadata: true`` keeps
the fields that its upstream API lists for that model. LiteLLM has left out the
models the caller may not see by then, and its own values win.

``LITELLM_WORKER_STARTUP_HOOKS`` runs ``install`` in each proxy process.
"""

import asyncio
import functools
import time
from collections.abc import Awaitable, Callable

import httpx
from litellm._logging import verbose_proxy_logger
from litellm.llms.custom_httpx.http_handler import get_ssl_configuration
from litellm.proxy import proxy_server

MODEL_INFO_FLAG = "upstream_model_metadata"
MAX_AGE_SECONDS = 30
_ROUTES = {"/models", "/v1/models"}

_client: httpx.AsyncClient | None = None


def _http_client() -> httpx.AsyncClient:
    """Follow LiteLLM's SSL_VERIFY / SSL_CERT_FILE like its other outbound clients."""
    global _client
    if _client is None:
        _client = httpx.AsyncClient(timeout=3, verify=get_ssl_configuration())
    return _client


class _Api:
    """One API's model list, read at most once in MAX_AGE_SECONDS for all callers."""

    def __init__(self, base: str, key: str | None) -> None:
        self._url = f"{base.rstrip('/')}/models"
        self._headers = {"Authorization": f"Bearer {key}"} if key else {}
        self._models: dict[str, dict] = {}
        self._read_at = float("-inf")
        self._lock = asyncio.Lock()

    async def models(self) -> dict[str, dict]:
        async with self._lock:
            if time.monotonic() - self._read_at >= MAX_AGE_SECONDS:
                try:
                    response = await _http_client().get(self._url, headers=self._headers)
                    self._models = {model["id"]: model for model in response.raise_for_status().json()["data"]}
                except (httpx.HTTPError, ValueError, LookupError, TypeError) as exc:
                    verbose_proxy_logger.warning("Failed to fetch upstream model metadata from %s: %s", self._url, exc)
                self._read_at = time.monotonic()
        return self._models


_api = functools.cache(_Api)


def _upstream_model_id(litellm_model: str) -> str:
    """Strip a `<provider>/` prefix when present; keep bare model names unchanged."""
    _, sep, name = litellm_model.partition("/")
    return name if sep else litellm_model


def _has_opted_in_deployments() -> bool:
    router = proxy_server.llm_router
    if router is None:
        return False
    return any((d.get("model_info") or {}).get(MODEL_INFO_FLAG) is True for d in router.registry().all())


def _sources(public_name: str, team_id: str | None = None) -> list[tuple[_Api, str]]:
    """Name the model as each opted-in API behind it does: several when it has replicas."""
    router = proxy_server.llm_router
    if router is None:
        return []
    return [
        (_api(api_base, params.get("api_key")), _upstream_model_id(params["model"]))
        for deployment in router.registry().deployments(public_name, team_id=team_id) or ()
        if (deployment.get("model_info") or {}).get(MODEL_INFO_FLAG) is True
        and (api_base := (params := deployment["litellm_params"]).get("api_base"))
    ]


def _with_upstream_fields(
    list_models: Callable[..., Awaitable[object]],
) -> Callable[..., Awaitable[object]]:
    @functools.wraps(list_models)
    async def wrapper(**kwargs: object) -> object:
        listing = await list_models(**kwargs)
        # The route also serves Anthropic and Codex clients their own formats.
        if not isinstance(listing, dict) or listing.get("object") != "list" or not _has_opted_in_deployments():
            return listing
        team_id = kwargs.get("team_id")
        if not isinstance(team_id, str):
            auth = kwargs.get("user_api_key_dict")
            team_id = getattr(auth, "team_id", None)
        sources = {model["id"]: found for model in listing["data"] if (found := _sources(model["id"], team_id=team_id))}
        if not sources:
            return listing
        apis = {api for found in sources.values() for api, _ in found}
        upstream = dict(zip(apis, await asyncio.gather(*(api.models() for api in apis)), strict=True))

        def own_fields(public_name: str) -> dict:
            found = (upstream[api].get(name) for api, name in sources.get(public_name, ()))
            return next(filter(None, found), {})

        return {**listing, "data": [{**own_fields(model["id"]), **model} for model in listing["data"]]}

    wrapper._upstream_model_metadata = True  # type: ignore[attr-defined]
    return wrapper


def install() -> None:
    for route in proxy_server.app.routes:
        if getattr(route, "path", None) in _ROUTES and not getattr(
            route.dependant.call, "_upstream_model_metadata", False
        ):
            route.dependant.call = _with_upstream_fields(route.dependant.call)
