"""An OpenAI SDK caller, the installed routes and a mock Files service."""

import asyncio
import json
from typing import Any
from unittest.mock import patch

import httpx
import httpx2
from fastapi import FastAPI
from openai import AsyncOpenAI
from starlette.requests import Request

from litellm.proxy import proxy_server  # noqa: F401
from litellm.proxy._types import UserAPIKeyAuth
from litellm.proxy.auth.user_api_key_auth import user_api_key_auth
from litellm.proxy.openai_files_endpoints import files_endpoints

import files_vector_stores as gateway

BACKEND = {
    "custom_llm_provider": "openai",
    "api_base": "http://files-backend.check/v1",
    "api_key": "files-backend-key",
}
UPLOAD = b"Original upload\n"
PARSED = b'{"text": "Original upload"}'
METADATA = {"source": "archive", "tags": ["a", "b"]}
FILE = {
    "id": "file-extra-fields-check",
    "object": "file",
    "bytes": len(UPLOAD),
    "created_at": 1700000000,
    "filename": "document.txt",
    "purpose": "user_data",
    "metadata": METADATA,  # not an OpenAI file field
}

sent: list[httpx2.Request] = []
form: dict[str, list[str]] = {}


async def backend(request: httpx2.Request) -> httpx2.Response:
    sent.append(request)
    if request.method == "POST":
        body = await request.aread()

        async def receive() -> dict[str, Any]:
            return {"type": "http.request", "body": body, "more_body": False}

        headers = [(key.lower(), value) for key, value in request.headers.raw]
        async with Request({"type": "http", "headers": headers}, receive).form() as fields:
            form.clear()
            form.update({key: fields.getlist(key) for key in fields if key != "file"})
    if request.url.path.endswith("/content"):
        return httpx2.Response(200, stream=httpx2.ByteStream(UPLOAD if "raw" in request.url.params else PARSED))
    if request.method == "DELETE":
        return httpx2.Response(200, json={"id": FILE["id"], "object": "file", "deleted": True})
    if request.method == "GET" and request.url.path.endswith("/files"):
        return httpx2.Response(200, json={"object": "list", "data": [FILE], "has_more": False})
    return httpx2.Response(200, json=FILE)


async def check(client: AsyncOpenAI) -> None:
    # Upload: extra_body reaches the backend as form fields in the SDK's encoding.
    uploaded = await client.files.create(
        file=("document.txt", UPLOAD),
        purpose="user_data",
        extra_body={
            "language": "tr",
            "metadata": METADATA,
            # A field named like a LiteLLM call kwarg is still backend data.
            "organization": "org-elsewhere",
        },
        extra_query={"parse_method": "ocr"},
    )
    assert form == {
        "purpose": ["user_data"],
        "language": ["tr"],
        "metadata[source]": ["archive"],
        "metadata[tags][]": ["a", "b"],
        "organization": ["org-elsewhere"],
    }, form
    assert "openai-organization" not in sent[-1].headers, sent[-1].headers
    assert sent[-1].url.params == httpx2.QueryParams({"parse_method": "ocr"})
    assert uploaded.model_dump()["metadata"] == METADATA

    # Reads and delete: extra_query reaches the backend as query parameters.
    file_id = FILE["id"]
    query = {"language": "tr", "metadata": {"tags": ["a", "b"]}}
    forwarded = httpx2.QueryParams(
        [("language", "tr"), ("metadata[tags][]", "a"), ("metadata[tags][]", "b")]
    )

    retrieved = await client.files.retrieve(file_id, extra_query=query)
    assert retrieved.model_dump()["metadata"] == METADATA
    assert sent[-1].url.params == forwarded, sent[-1].url

    assert (await client.files.content(file_id, extra_query=query)).content == PARSED
    assert sent[-1].url.params == forwarded, sent[-1].url

    raw = await client.files.content(file_id, extra_query={"raw": "true"})
    assert raw.content == UPLOAD
    assert sent[-1].url.params == httpx2.QueryParams({"raw": "true"})

    listed = await client.files.list(
        purpose="user_data", limit=5, after="file-0", extra_query=query
    )
    assert listed.data[0].model_dump()["metadata"] == METADATA
    assert sent[-1].url.params == forwarded.merge(
        {"purpose": "user_data", "limit": "5", "after": "file-0"}
    ), sent[-1].url

    assert (await client.files.delete(file_id, extra_query=query)).deleted
    assert sent[-1].url.params == forwarded, sent[-1].url

    # Without extra fields, the backend gets the request it got before.
    await client.files.retrieve(file_id)
    assert not sent[-1].url.query, sent[-1].url


async def check_delegation(proxy: httpx.AsyncClient) -> None:
    """Every file route must preserve a single delegation or reject it before reaching the backend."""
    item = f"/files/{FILE['id']}"
    for method, path in (
        ("POST", "/files"),
        ("GET", "/files"),
        ("GET", item),
        ("GET", f"{item}/content"),
        ("DELETE", item),
    ):
        url = f"http://proxy.check/v1{path}"
        upload = (
            {"files": {"file": ("document.txt", UPLOAD)}, "data": {"purpose": "user_data"}}
            if method == "POST"
            else {}
        )
        before = len(sent)
        response = await proxy.request(method, f"{url}?on_behalf_of=alice", **upload)
        assert response.status_code == 200, (method, path, response.text)
        assert len(sent) == before + 1, (method, path)
        assert sent[-1].url.params.get_list("on_behalf_of") == ["alice"], sent[-1].url

        before = len(sent)
        for invalid in (
            "on_behalf_of=",
            "on_behalf_of=%20",
            "on_behalf_of=alice&on_behalf_of=bob",
            "on_behalf_of[]=alice",
        ):
            response = await proxy.request(method, f"{url}?{invalid}", **upload)
            assert response.status_code == 400, (method, path, invalid, response.text)
            assert len(sent) == before, (method, path, invalid)

PREFIX = "x-litellm-user_api_key_"
# What a caller sends to pose as someone else. None of it may reach the backend.
SPOOF = {
    "x-litellm-user_api_key_user_id": "victim",
    "X-LiteLLM-User_Api_Key_Team_Id": "victim-team",
    "x-litellm-user_api_key_auth_metadata": '{"service_account_id": "victim"}',
    "x-litellm-user_api_key_user_email": "victim@example.test",
    "X-Files-Access-Mode": "admin",
    "X-Client-Trace": "client-trace",
}
# Each key, and exactly the user information the backend must receive for it: its
# user_id, team_id and metadata, nothing else. The keys also carry details that are not
# sent: an email, and non-ASCII aliases httpx refuses in a header.
CALLERS: tuple[tuple[UserAPIKeyAuth, dict[str, Any]], ...] = (
    (
        UserAPIKeyAuth(
            api_key="sk-user",
            user_id="real-user",
            user_email="user@example.test",
            key_alias="İlker dizüstü",
            team_id="user-team",
            team_alias="Ar-Ge Şube",
        ),
        {"user_id": "real-user", "team_id": "user-team", "auth_metadata": {}},
    ),
    (
        UserAPIKeyAuth(
            api_key="sk-service",
            key_alias="Arşiv servisi",
            team_id="real-team",
            metadata={"service_account_id": "real-service"},
        ),
        {"team_id": "real-team", "auth_metadata": {"service_account_id": "real-service"}},
    ),
    # A key with no user or team: the spoofed values must not fill the gaps.
    (UserAPIKeyAuth(api_key="sk-bare"), {"auth_metadata": {}}),
)
# Headers an administrator configures for the backend. The ordinary one is sent;
# the user-information one is not, since only the authenticated key may supply it.
CONFIGURED = {"x-config-trace": "configured", f"{PREFIX}team_id": "victim-team"}


def user_information(request: httpx2.Request) -> dict[str, Any]:
    found: dict[str, Any] = {
        name.removeprefix(PREFIX): value for name, value in request.headers.items() if name.startswith(PREFIX)
    }
    if "auth_metadata" in found:
        found["auth_metadata"] = json.loads(found["auth_metadata"])
    return found


async def main() -> None:
    entry = {**BACKEND, "extra_headers": dict(CONFIGURED)}
    files_endpoints.set_files_config([entry])
    app = FastAPI()
    gateway.register("files", gateway._FILES, ("/v1",))
    app.include_router(gateway.router)
    transport = httpx2.MockTransport(backend)
    client = httpx2.AsyncClient
    with patch.object(httpx2, "AsyncClient", side_effect=lambda **kw: client(transport=transport, **kw)):
        async with app.router.lifespan_context(app), httpx.AsyncClient(
            transport=httpx.ASGITransport(app), headers=SPOOF
        ) as web:
            for auth, expected in CALLERS:
                app.dependency_overrides[user_api_key_auth] = lambda: auth
                sent.clear()
                await check(AsyncOpenAI(api_key="test", base_url="http://proxy.check/v1", http_client=web))
                await check_delegation(web)
                for request in sent:
                    assert request.url.host == "files-backend.check"
                    assert request.headers.get_list("authorization") == ["Bearer files-backend-key"]
                    assert user_information(request) == expected
                    assert request.headers["x-config-trace"] == "configured"
                    assert not any(k.startswith("x-files-") or k == "x-client-trace" for k in request.headers)
            assert entry["extra_headers"] == CONFIGURED
            sent.clear()
            url = "http://proxy.check/v1/files"
            assert (await web.post(url, json={})).status_code == 415
            app.dependency_overrides[user_api_key_auth] = lambda: UserAPIKeyAuth(
                team_metadata={"enforced_file_expires_after": {"anchor": "created_at", "seconds": 7200}}
            )
            assert (await web.post(url, files={"file": ("a", b"hello")})).status_code == 400
            assert not sent


if __name__ == "__main__":
    asyncio.run(main())
