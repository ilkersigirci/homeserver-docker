"""Keep an upstream API's own model fields in ``GET /v1/models``.

LiteLLM builds the list itself and drops every field OpenAI does not define.
``UPSTREAM_MODEL_METADATA_PREFIXES=team-a,team-b`` names the public prefixes whose
models keep them: ``team-a/some-model`` also gets the fields that the API behind it
lists for that model. LiteLLM has left out the models the caller may not see by
then, and its own values win.

``LITELLM_WORKER_STARTUP_HOOKS`` runs ``install`` in each proxy process.
"""

import asyncio
import functools
import os
import time
from collections.abc import Awaitable, Callable

import httpx
from litellm.proxy import proxy_server

PREFIXES_VARIABLE = "UPSTREAM_MODEL_METADATA_PREFIXES"
MAX_AGE_SECONDS = 30
_ROUTES = {"/models", "/v1/models"}

_client = httpx.AsyncClient(timeout=3)


class _Api:
    """One API's model list, read at most once in MAX_AGE_SECONDS for all callers."""

    def __init__(self, base: str, key: str | None) -> None:
        self._url = f"{base.rstrip('/')}/models"
        self._headers = {"Authorization": f"Bearer {key}"}
        self._models: dict[str, dict] = {}
        self._read_at = float("-inf")
        self._lock = asyncio.Lock()

    async def models(self) -> dict[str, dict]:
        async with self._lock:
            if time.monotonic() - self._read_at >= MAX_AGE_SECONDS:
                try:
                    response = await _client.get(self._url, headers=self._headers)
                    self._models = {model["id"]: model for model in response.raise_for_status().json()["data"]}
                except (httpx.HTTPError, ValueError, LookupError, TypeError):
                    pass  # The last list stands while the API does not answer.
                self._read_at = time.monotonic()
        return self._models


_api = functools.cache(_Api)


def _sources(public_name: str) -> list[tuple[_Api, str]]:
    """Name the model as each API behind it does: several when it has replicas."""
    return [
        # LiteLLM's model is `<provider>/<the API's model ID>`.
        (_api(params["api_base"], params.get("api_key")), params["model"].partition("/")[2])
        for deployment in proxy_server.llm_router.registry().deployments(public_name) or ()
        if (params := deployment["litellm_params"]).get("api_base")
    ]


def _with_upstream_fields(
    list_models: Callable[..., Awaitable[object]], prefixes: tuple[str, ...]
) -> Callable[..., Awaitable[object]]:
    @functools.wraps(list_models)
    async def wrapper(**kwargs: object) -> object:
        listing = await list_models(**kwargs)
        # The route also serves Anthropic and Codex clients their own formats.
        if not isinstance(listing, dict) or listing.get("object") != "list":
            return listing
        sources = {model["id"]: _sources(model["id"]) for model in listing["data"] if model["id"].startswith(prefixes)}
        apis = {api for found in sources.values() for api, _ in found}
        upstream = dict(zip(apis, await asyncio.gather(*(api.models() for api in apis)), strict=True))

        def own_fields(public_name: str) -> dict:
            found = (upstream[api].get(name) for api, name in sources.get(public_name, ()))
            return next(filter(None, found), {})

        return {**listing, "data": [{**own_fields(model["id"]), **model} for model in listing["data"]]}

    return wrapper


def install() -> None:
    names = (name.strip().strip("/") for name in os.getenv(PREFIXES_VARIABLE, "").split(","))
    prefixes = tuple(f"{name}/" for name in names if name)
    if not prefixes:
        return
    for route in proxy_server.app.routes:
        if getattr(route, "path", None) in _ROUTES:
            route.dependant.call = _with_upstream_fields(route.dependant.call, prefixes)
