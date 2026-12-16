"""Verify GET /v1/models keeps the fields an API lists for its own models.

The startup hook the image configures is installed on the real proxy app, which
then reads a local API through the installed router. Only auth is a fake.
"""

import asyncio
import importlib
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


def _model(model: str) -> dict[str, object]:
    return {"id": model, "object": "model", "created": 1, "owned_by": "api", "about": _about(model)}


def _about(model: str) -> dict[str, object]:
    return {"version": "1.0.0", "description": f"The {model} model"}


def _deployment(name: str, model: str, api_base: str | None) -> dict[str, object]:
    return {"model_name": name, "litellm_params": {"model": model, "api_base": api_base, "api_key": "backend-key"}}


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
    api = Api()
    with api.running() as url:
        proxy_server.llm_router = litellm.Router(
            model_list=[
                # A replica that is down, before one that answers.
                _deployment("team/*", "litellm_proxy/*", "http://127.0.0.1:9/v1"),
                _deployment("team/*", "litellm_proxy/*", url),
                _deployment("other/staging/single", "openai/assistant", url),
                # No API of its own, or a model that its API does not list.
                _deployment("other/staging/hosted", "openai/gpt-4o", None),
                _deployment("other/staging/unlisted", "openai/unlisted", url),
                # Outside the prefixes.
                _deployment("teammate/assistant", "openai/assistant", url),
                _deployment("other/assistant", "openai/assistant", url),
            ]
        )
        proxy_server.llm_model_list = proxy_server.llm_router.registry().deployments()
        names = [model["model_name"] for model in proxy_server.llm_model_list if "*" not in model["model_name"]]
        plain = dict.fromkeys(("team/assistant", "team/nested/report", *names))

        # Without the variable, the plugin changes nothing.
        os.environ.pop(plugin.PREFIXES_VARIABLE, None)
        getattr(plugin, install)()
        assert await _listed() == plain, await _listed()

        os.environ[plugin.PREFIXES_VARIABLE] = "team, other/staging/"
        getattr(plugin, install)()
        expected = {
            **plain,
            "team/assistant": _about("assistant"),
            "team/nested/report": _about("nested/report"),
            "other/staging/single": _about("assistant"),
        }
        api.keys.clear()
        # One read of the API serves every model and caller.
        assert await asyncio.gather(*(_listed() for _ in range(20))) == [expected] * 20, await _listed()
        assert api.keys == ["Bearer backend-key"], api.keys

        # A key still sees only its own models.
        assert await _listed("team/nested/report") == {"team/nested/report": _about("nested/report")}

        # The last list stands while the API is down; without one, LiteLLM's does.
        api.down, plugin.MAX_AGE_SECONDS = True, 0
        assert await _listed() == expected
        plugin._api.cache_clear()
        assert await _listed() == plain
    print("Upstream model metadata checks passed")


if __name__ == "__main__":
    asyncio.run(main())
