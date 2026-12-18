"""Verify a native background Response keeps its ID on retrieve and cancel.

A caller's OpenAI SDK calls the real Responses routes, which call a local
provider through the installed router and LiteLLM's Response ID hook. Only
auth is a fake.
"""

import asyncio
import threading
import time
from collections.abc import Iterator
from contextlib import contextmanager
from unittest.mock import patch

import httpx
import litellm
import uvicorn
from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse
from litellm.proxy import proxy_server
from litellm.proxy._types import UserAPIKeyAuth
from litellm.proxy.auth.user_api_key_auth import user_api_key_auth
from litellm.proxy.response_api_endpoints.endpoints import router as responses_routes
from openai import AsyncOpenAI

PROVIDER_ID = "resp_provider"


class Provider:
    """A model server that queues a background Response and records each call."""

    def __init__(self) -> None:
        self.calls: list[tuple[str, object]] = []
        app = FastAPI()

        @app.api_route("/v1/{path:path}", methods=["GET", "POST"])
        async def serve(path: str, request: Request) -> JSONResponse:
            body = await request.json() if request.method == "POST" and path == "responses" else {}
            self.calls.append((f"{request.method} {path}", body.get("background")))
            return JSONResponse(
                {
                    "id": PROVIDER_ID,
                    "object": "response",
                    "created_at": 1,
                    "model": "graph",
                    "status": "cancelled" if path.endswith("/cancel") else "queued",
                    "output": [],
                    "background": True,
                }
            )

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


async def _check(client: AsyncOpenAI, provider: Provider, model: str) -> None:
    provider.calls.clear()
    created = await client.responses.create(model=model, input="Report", background=True)
    assert created.status == "queued", created
    # LiteLLM hands the caller an ID of its own, which retrieve and cancel must hand back.
    assert created.id != PROVIDER_ID, created.id
    retrieved = await client.responses.retrieve(created.id)
    cancelled = await client.responses.cancel(created.id)
    assert retrieved.id == created.id, (model, created.id, retrieved.id)
    assert cancelled.id == created.id, (model, created.id, cancelled.id)
    assert cancelled.status == "cancelled", cancelled
    assert provider.calls == [
        ("POST responses", True),
        (f"GET responses/{PROVIDER_ID}", None),
        (f"POST responses/{PROVIDER_ID}/cancel", None),
    ], provider.calls


async def main() -> None:
    provider = Provider()
    app = FastAPI()
    app.include_router(responses_routes)
    app.dependency_overrides[user_api_key_auth] = lambda: UserAPIKeyAuth(api_key="sk-user", user_id="user")
    with provider.running() as url, patch.object(proxy_server, "master_key", "sk-master"):
        proxy_server.llm_router = litellm.Router(
            model_list=[
                {"model_name": name, "litellm_params": {"model": f"{kind}/graph", "api_base": url, "api_key": "key"}}
                # A provider's own API, and a gateway such as LGOS.
                for name, kind in (("native", "openai"), ("gateway", "litellm_proxy"))
            ],
            num_retries=0,
        )
        # The proxy's startup hooks, among them the one that signs Response IDs with the master key.
        proxy_server.proxy_logging_obj._init_litellm_callbacks(llm_router=proxy_server.llm_router)
        async with (
            httpx.AsyncClient(transport=httpx.ASGITransport(app)) as proxy_http,
            AsyncOpenAI(
                api_key="sk-user", base_url="http://proxy.check/v1", http_client=proxy_http, max_retries=0
            ) as client,
        ):
            for model in ("native", "gateway"):
                await _check(client, provider, model)
    print("Native background Responses check passed")


if __name__ == "__main__":
    asyncio.run(main())
