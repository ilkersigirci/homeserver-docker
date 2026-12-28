"""Exercise the installed routes including identity, paths, status and delegation."""

import asyncio
import gzip
from unittest.mock import AsyncMock, patch

import httpx2
from fastapi import FastAPI
from starlette.requests import ClientDisconnect

from litellm.proxy import proxy_server
from litellm.proxy._types import UserAPIKeyAuth
from litellm.proxy.auth.user_api_key_auth import user_api_key_auth
from litellm.proxy.openai_files_endpoints import files_endpoints

import files_vector_stores


class Body(httpx2.AsyncByteStream):
    def __init__(self, *chunks: bytes):
        self.chunks = chunks
        self.started = self.closed = False

    async def __aiter__(self):
        self.started = True
        for chunk in self.chunks:
            yield chunk
        raise httpx2.ReadError("Files backend disconnected")

    async def aclose(self):
        self.closed = True


async def interrupted_download(app: FastAPI, path: str, query: str, body: Body, stop: str | None) -> None:
    # ASGITransport buffers the whole response and cannot disconnect at a specific send.
    events = []

    async def receive():
        return {"type": "http.request", "body": b""}

    async def send(message):
        events.append(message)
        assert not body.closed
        if message["type"] == "http.response.start":
            assert message["status"] == 200 and not body.started
            headers = dict(message["headers"])
            assert headers[b"cache-control"] == b"no-store" and b"set-cookie" not in headers
        else:
            assert message["more_body"]
        if message["type"] == stop:
            raise OSError("client left")

    scope = {
        "type": "http", "asgi": {"spec_version": "2.4"}, "method": "GET",
        "path": path, "query_string": query.encode(), "headers": [],
    }
    expected = ClientDisconnect if stop else httpx2.ReadError
    try:
        await app(scope, receive, send)
    except expected:
        assert body.closed
        assert events[0]["type"] == "http.response.start"
        assert tuple(message["body"] for message in events[1:]) == body.chunks
    else:
        raise AssertionError("An interrupted download returned normally")


async def main() -> None:
    files_endpoints.set_files_config(
        [
            {
                "custom_llm_provider": "openai",
                "api_base": "http://files.test/v1",
                "api_key": "backend-only",
                "extra_headers": {
                    "X-Routing": "internal",
                    "authorization": "wrong",
                    "CONTENT-TYPE": "text/plain",
                    "X-LiteLLM-User_Api_Key_User_Id": "wrong",
                },
            }
        ]
    )
    app = FastAPI()
    app.include_router(files_vector_stores.router)
    app.dependency_overrides[user_api_key_auth] = lambda: UserAPIKeyAuth(
        api_key="virtual", user_id="reader", team_id="team"
    )
    seen = []
    content_path = "/v1/vector_stores/vs_1/files/file-a/content"
    query = "on_behalf_of=member&format=original"
    headers = {"Content-Type": "application/octet-stream", "Cache-Control": "no-store", "Set-Cookie": "private=x"}

    def upstream(request: httpx2.Request) -> httpx2.Response:
        assert request.url.host == "files.test"
        assert request.headers["authorization"] == "Bearer backend-only"
        assert request.headers["x-routing"] == "internal"
        assert request.headers["x-litellm-user_api_key_user_id"] == "reader"
        assert request.headers["x-litellm-user_api_key_team_id"] == "team"
        assert "cookie" not in request.headers
        assert request.url.params["on_behalf_of"] == "member"
        seen.append((request.method, request.url.path))
        assert request.headers["content-type"] == "application/json"
        if request.url.params.get("format") == "original":
            assert request.url.path == content_path
            assert request.headers["accept-encoding"] == "identity"
            return httpx2.Response(200, stream=body, headers=headers)
        if request.url.path.endswith("/options"):
            return httpx2.Response(200, json={"group_ids": ["dept"], "share_group_ids": ["dept", "missing"]})
        if seen[-1] == ("POST", "/v1/vector_stores"):
            raise httpx2.ReadTimeout("Response lost", request=request)
        return httpx2.Response(403, json={"error": {"message": "Denied"}}, headers={"set-cookie": "private=x"})

    client = httpx2.AsyncClient
    with patch.object(
        httpx2, "AsyncClient", side_effect=lambda **kw: client(transport=httpx2.MockTransport(upstream), **kw)
    ) as factory:
        async with app.router.lifespan_context(app), client(
            transport=httpx2.ASGITransport(app=app), base_url="http://gateway.test"
        ) as web:
            for method, path in (
                ("GET", "/v1/vector_stores"),
                ("POST", "/v1/vector_stores/vs_1/search"),
                ("GET", "/v1/vector_stores/vs_1/files/file-a/content"),
                ("POST", "/v1/vector_stores/vs_1/file_batches/vsfb_1/cancel"),
                ("DELETE", "/v1/vector_stores/vs_1"),
            ):
                response = await web.request(
                    method,
                    path + "?on_behalf_of=member",
                    headers={
                        "Authorization": "Bearer virtual",
                        "x-litellm-user_api_key_user_id": "other",
                        "Cookie": "bad=x",
                    },
                )
                assert response.status_code == 403 and response.json()["error"]["message"] == "Denied"
                assert "set-cookie" not in response.headers
                assert seen[-1] == (method, path)
            assert (await web.get("/v1/vector_stores?on_behalf_of=a&on_behalf_of=b")).status_code == 400
            assert (await web.get("/v1/vector_stores/unexpected/path")).status_code == 404
            assert len(seen) == 5
            with patch.object(proxy_server, "prisma_client") as prisma:
                lookup = prisma.db.litellm_teamtable.group_by = AsyncMock(
                    return_value=[{"team_id": "keycloak-dept", "team_alias": "/org/Engineering"}]
                )
                url = "/v1/vector_stores/options?on_behalf_of=member"
                assert (await web.get(url)).json()["group_names"] == {"dept": "/org/Engineering"}
                assert lookup.await_count == 1
                assert sorted(lookup.await_args.kwargs["where"]["team_id"]["in"]) == ["keycloak-dept", "keycloak-missing"]
                lookup.side_effect = TimeoutError
                assert (await web.get(url)).json()["share_group_ids"] == ["dept", "missing"]
            lost = await web.post("/v1/vector_stores?on_behalf_of=member", json={"name": "Guide"})
            assert lost.status_code == 503
            assert lost.headers["x-should-retry"] == "false"
            assert seen.count(("POST", "/v1/vector_stores")) == 1

            for stop, chunks in (
                ("http.response.start", ()), ("http.response.body", (b"first",)), (None, ()), (None, (b"first",))
            ):
                body = Body(*chunks)
                seen.clear()
                await interrupted_download(app, content_path, query, body, stop)
                assert seen == [("GET", content_path)]

            compressed = gzip.compress(b"original")
            body = httpx2.ByteStream(compressed)
            headers.update({"Content-Encoding": "gzip", "Content-Length": str(len(compressed))})
            response = await web.get(content_path + "?" + query)
            assert response.status_code == 200 and response.content == b"original"
            assert response.headers["content-encoding"] == "gzip"
            assert int(response.headers["content-length"]) == len(compressed)


        factory.assert_called_once()
        assert app.state.files_http.is_closed


if __name__ == "__main__":
    asyncio.run(main())
