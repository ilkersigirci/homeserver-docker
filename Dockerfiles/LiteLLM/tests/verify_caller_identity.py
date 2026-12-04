"""Verify a caller_identity deployment learns the user from the authenticated key alone.

A caller's OpenAI SDK calls the real Responses and Chat Completions routes, which
call a local provider through the installed router and the image's
caller_identity callback. Only auth is a fake.
"""

import asyncio
import json
import sys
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
from litellm.proxy.response_api_endpoints.endpoints import router as responses_routes
from openai import AsyncOpenAI

sys.path.insert(0, "/app/litellm-config")
from caller_identity import stamp  # noqa: E402  # the image's callback, beside its config

RESPONSE = {"id": "resp_1", "object": "response", "created_at": 1, "model": "graph", "status": "completed", "output": []}
COMPLETION = {
    "id": "chatcmpl_1",
    "object": "chat.completion",
    "created": 1,
    "model": "graph",
    "choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "hi"}}],
}
# What a caller sends to pose as someone else. None of it may reach the backend.
FORGED = {
    "user": "victim",
    "safety_identifier": "victim",
    "metadata": {"user_api_key_user_id": "victim"},
    "litellm_metadata": {"user_api_key_user_id": "victim"},
}
FORGED_HEADERS = {"x-litellm-user_api_key_user_id": "victim", "x-litellm-end-user-id": "victim"}
# Each key, and the end user the backend must be told of.
CALLERS = (
    (UserAPIKeyAuth(api_key="sk-user", user_id="real-user", team_id="team"), "real-user"),
    # A key without a user: the forged values must not fill the gap.
    (UserAPIKeyAuth(api_key="sk-service", team_id="team", metadata={"service_account_id": "service"}), None),
)


class Provider:
    """A model server that records the body of each request."""

    def __init__(self) -> None:
        self.bodies: list[tuple[str, dict[str, object]]] = []
        app = FastAPI()

        @app.post("/{model}/v1/{path:path}")
        async def serve(model: str, path: str, request: Request) -> JSONResponse:
            self.bodies.append((f"{model} {path}", json.loads(await request.body())))
            return JSONResponse(COMPLETION if path == "chat/completions" else RESPONSE)

        self.server = uvicorn.Server(uvicorn.Config(app, host="127.0.0.1", port=0, log_level="warning"))

    @contextmanager
    def running(self) -> Iterator[str]:
        thread = threading.Thread(target=self.server.run, daemon=True)
        thread.start()
        while not self.server.started:
            time.sleep(0.01)
        port = self.server.servers[0].sockets[0].getsockname()[1]
        try:
            yield f"http://127.0.0.1:{port}"
        finally:
            self.server.should_exit = True
            thread.join()


def _deployment(name: str, provider: str, **model_info: bool) -> dict[str, object]:
    return {
        "model_name": name,
        "litellm_params": {"model": "openai/graph", "api_base": f"{provider}/{name}/v1", "api_key": "backend-key"},
        "model_info": model_info,
    }


async def _check(auth: UserAPIKeyAuth, expected: str | None, provider: Provider) -> None:
    app = FastAPI()
    app.include_router(responses_routes)
    app.include_router(proxy_server.router)
    app.dependency_overrides[user_api_key_auth] = lambda: auth
    provider.bodies.clear()
    async with (
        httpx.AsyncClient(transport=httpx.ASGITransport(app)) as proxy_http,
        AsyncOpenAI(
            api_key=str(auth.api_key),
            base_url="http://proxy.check/v1",
            http_client=proxy_http,
            default_headers=FORGED_HEADERS,
            max_retries=0,
        ) as client,
    ):
        for model in ("identified", "plain"):
            await client.responses.create(model=model, input="hi", extra_body=FORGED)
            await client.chat.completions.create(
                model=model, messages=[{"role": "user", "content": "hi"}], extra_body=FORGED
            )
    assert [call for call, _ in provider.bodies] == [
        "identified responses",
        "identified chat/completions",
        "plain responses",
        "plain chat/completions",
    ], provider.bodies
    for call, body in provider.bodies:
        if call.startswith("identified"):
            # Exactly the authenticated user, or no end user at all.
            assert body.get("safety_identifier") == expected, (call, body)
            assert "user" not in body, (call, body)
            assert "victim" not in json.dumps(body), (call, body)
        else:
            # Any other deployment gets what the client sent, as upstream sends it.
            assert body.get("safety_identifier") == "victim", (call, body)


async def main() -> None:
    provider = Provider()
    litellm.callbacks = [stamp]
    with provider.running() as url:
        proxy_server.llm_router = litellm.Router(
            model_list=[_deployment("identified", url, caller_identity=True), _deployment("plain", url)],
            num_retries=0,
        )
        for auth, expected in CALLERS:
            await _check(auth, expected, provider)
    print("Caller identity checks passed")


if __name__ == "__main__":
    asyncio.run(main())
