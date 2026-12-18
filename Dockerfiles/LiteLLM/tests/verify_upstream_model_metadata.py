"""Verify GET /v1/models keeps the fields an API lists for opted-in deployments.

The startup hook the image configures is installed on the real proxy app, which
then reads a local API through the installed router. Only auth is a fake.
"""

import asyncio
import importlib
import logging
import os
import threading
import time
from collections.abc import Iterator
from contextlib import contextmanager

import httpx
import litellm
import uvicorn
from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse
from litellm._logging import verbose_proxy_logger
from litellm.proxy import proxy_server
from litellm.proxy._types import UserAPIKeyAuth
from litellm.proxy.auth.user_api_key_auth import user_api_key_auth
from openai import AsyncOpenAI

MODELS = ("assistant", "nested/report")


class Api:
    """An OpenAI-compatible API whose models have a field of their own."""

    def __init__(self) -> None:
        self.keys: list[str | None] = []
        self.down = False
        app = FastAPI()

        @app.get("/v1/models")
        async def models(request: Request) -> JSONResponse:
            self.keys.append(request.headers.get("authorization"))
            if self.down:
                return JSONResponse({}, status_code=503)
            return JSONResponse({"object": "list", "data": [_model(model) for model in MODELS]})

        self.server = uvicorn.Server(uvicorn.Config(app, host="127.0.0.1", port=0, log_level="warning"))

    @contextmanager
    def running(self) -> Iterator[str]:
        thread = threading.Thread(target=self.server.run, daemon=True)
        thread.start()
        while not self.server.started:
            time.sleep(0.01)
        port = self.server.servers[0].sockets[0].getsockname()[1]
        try:
            yield f"http://127.0.0.1:{port}/v1"
        finally:
            self.server.should_exit = True
            thread.join()


class _WarningRecorder(logging.Handler):
    def __init__(self) -> None:
        super().__init__(logging.WARNING)
        self.messages: list[str] = []

    def emit(self, record: logging.LogRecord) -> None:
        self.messages.append(record.getMessage())


def _model(model: str) -> dict[str, object]:
    return {"id": model, "object": "model", "created": 1, "owned_by": "api", "about": _about(model)}


def _about(model: str) -> dict[str, object]:
    return {"version": "1.0.0", "description": f"The {model} model"}


def _deployment(
    name: str,
    model: str,
    api_base: str | None,
    *,
    api_key: str | None = "backend-key",
    custom_llm_provider: str | None = None,
    upstream_metadata: object = False,
) -> dict[str, object]:
    litellm_params: dict[str, object] = {"model": model, "api_base": api_base}
    if api_key is not None:
        litellm_params["api_key"] = api_key
    if custom_llm_provider is not None:
        litellm_params["custom_llm_provider"] = custom_llm_provider
    model_info: dict[str, object] = {}
    if upstream_metadata is not False:
        model_info["upstream_model_metadata"] = upstream_metadata
    return {"model_name": name, "litellm_params": litellm_params, "model_info": model_info}


async def _listed(*allowed: str) -> dict[str, object]:
    """List the models a key sees, as an OpenAI client does, with their own field."""
    auth = UserAPIKeyAuth(api_key="sk-user", user_id="user", models=list(allowed))
    proxy_server.app.dependency_overrides[user_api_key_auth] = lambda: auth
    http = httpx.AsyncClient(transport=httpx.ASGITransport(proxy_server.app))
    async with AsyncOpenAI(base_url="http://proxy.check/v1", api_key="sk-user", http_client=http) as client:
        models = (await client.models.list()).data
    # LiteLLM's own values stay.
    assert all(model.owned_by != "api" for model in models), models
    return {model.id: (model.model_extra or {}).get("about") for model in models}


async def main() -> None:
    # Resolved as LiteLLM does, from the image's own environment.
    module, _, install = os.environ["LITELLM_WORKER_STARTUP_HOOKS"].partition(":")
    plugin = importlib.import_module(module)
    # Installing twice stays idempotent.
    getattr(plugin, install)()
    getattr(plugin, install)()

    # An uninitialized router does not break listing.
    proxy_server.llm_router = None
    proxy_server.llm_model_list = []
    assert await _listed() == {}

    # Client construction follows LiteLLM's SSL_VERIFY setting.
    prev_ssl_verify = litellm.ssl_verify
    try:
        litellm.ssl_verify = False
        plugin._client = None
        assert plugin._http_client()._transport._pool._ssl_context.verify_mode == 0
    finally:
        litellm.ssl_verify = prev_ssl_verify
        if plugin._client is not None:
            await plugin._client.aclose()
            plugin._client = None

    api = Api()
    no_key_api = Api()
    with api.running() as url, no_key_api.running() as no_key_url:
        proxy_server.llm_router = litellm.Router(
            model_list=[
                # A replica that is down, before one that answers.
                _deployment("team/*", "litellm_proxy/*", "http://127.0.0.1:9/v1", upstream_metadata=True),
                _deployment("team/*", "litellm_proxy/*", url, upstream_metadata=True),
                # Exact deployment without an api_key omits Authorization.
                _deployment("other/no-key", "openai/assistant", no_key_url, api_key=None, upstream_metadata=True),
                # Bare model name without a `<provider>/` prefix.
                _deployment(
                    "other/bare",
                    "assistant",
                    url,
                    custom_llm_provider="openai",
                    upstream_metadata=True,
                ),
                # No API of its own, or a model that its API does not list.
                _deployment("other/hosted", "openai/gpt-4o", None, upstream_metadata=True),
                _deployment("other/unlisted", "openai/unlisted", url, upstream_metadata=True),
                # Not opted in (or non-boolean): never enriched or queried.
                _deployment("team/plain", "openai/assistant", url),
                _deployment("other/plain", "openai/assistant", url),
                _deployment("other/string-flag", "openai/assistant", url, upstream_metadata="true"),
            ]
        )
        proxy_server.llm_model_list = proxy_server.llm_router.registry().deployments()
        names = [model["model_name"] for model in proxy_server.llm_model_list if "*" not in model["model_name"]]
        plain = dict.fromkeys(("team/assistant", "team/nested/report", *names))
        expected = {
            **plain,
            "team/assistant": _about("assistant"),
            "team/nested/report": _about("nested/report"),
            "other/no-key": _about("assistant"),
            "other/bare": _about("assistant"),
        }

        warnings = _WarningRecorder()
        verbose_proxy_logger.addHandler(warnings)
        try:
            # Warm LiteLLM's own litellm_proxy/* wildcard cache once, then test plugin caching cleanly.
            assert await _listed() == expected, await _listed()
            plugin._api.cache_clear()
            api.keys.clear()
            no_key_api.keys.clear()
            warnings.messages.clear()

            # One read of each API serves every model and caller.
            assert await asyncio.gather(*(_listed() for _ in range(20))) == [expected] * 20, await _listed()
            assert api.keys == ["Bearer backend-key"], api.keys
            assert no_key_api.keys == [None], no_key_api.keys
            # The unreachable first replica logged a warning instead of failing silently.
            assert any("127.0.0.1:9" in msg for msg in warnings.messages), warnings.messages

            # A key still sees only its own models.
            assert await _listed("team/nested/report") == {"team/nested/report": _about("nested/report")}
            assert await _listed("other/plain") == {"other/plain": None}

            # The last list stands while the API is down; without one, LiteLLM's does.
            warnings.messages.clear()
            api.down, no_key_api.down, plugin.MAX_AGE_SECONDS = True, True, 0
            assert await _listed() == expected
            assert any(url in msg for msg in warnings.messages), warnings.messages
            plugin._api.cache_clear()
            assert await _listed() == plain
        finally:
            verbose_proxy_logger.removeHandler(warnings)
            if plugin._client is not None:
                await plugin._client.aclose()
                plugin._client = None
    print("Upstream model metadata checks passed")


if __name__ == "__main__":
    asyncio.run(main())
