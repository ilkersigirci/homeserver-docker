"""Exercise the installed routes including identity, paths, status and delegation."""

import asyncio
from unittest.mock import patch

import httpx2
from fastapi import FastAPI

from litellm.proxy import proxy_server  # noqa: F401
from litellm.proxy._types import UserAPIKeyAuth
from litellm.proxy.auth.user_api_key_auth import user_api_key_auth
from litellm.proxy.openai_files_endpoints import files_endpoints

import files_vector_stores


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

    def upstream(request: httpx2.Request) -> httpx2.Response:
        assert request.url.host == "files.test"
        assert request.headers["authorization"] == "Bearer backend-only"
        assert request.headers["content-type"] == "application/json"
        assert request.headers["x-routing"] == "internal"
        assert request.headers["x-litellm-user_api_key_user_id"] == "reader"
        assert request.headers["x-litellm-user_api_key_team_id"] == "team"
        assert "cookie" not in request.headers
        assert request.url.params["on_behalf_of"] == "member"
        seen.append((request.method, request.url.path))
        if seen[-1] == ("POST", "/v1/vector_stores"):
            raise httpx2.ReadTimeout("Response lost", request=request)
        return httpx2.Response(403, json={"error": {"message": "Denied"}}, headers={"set-cookie": "private=x"})

    client = httpx2.AsyncClient
    async with client(transport=httpx2.ASGITransport(app=app), base_url="http://gateway.test") as web:
        with patch.object(
            httpx2, "AsyncClient", side_effect=lambda **kw: client(transport=httpx2.MockTransport(upstream), **kw)
        ):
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
            lost = await web.post("/v1/vector_stores?on_behalf_of=member", json={"name": "Guide"})
            assert lost.status_code == 503
            assert lost.headers["x-should-retry"] == "false"
            assert seen.count(("POST", "/v1/vector_stores")) == 1


if __name__ == "__main__":
    asyncio.run(main())
