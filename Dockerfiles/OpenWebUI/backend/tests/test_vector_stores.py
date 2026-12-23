"""Remote knowledge always uses the signed-in caller, including for retrieval."""

import json
import unittest
from contextlib import asynccontextmanager
from io import BytesIO
from unittest.mock import AsyncMock, patch

from fastapi import HTTPException, Request, UploadFile
from open_webui.routers import openai, vector_stores
from open_webui.utils import openai_files

STORE = "vs_a123"


class VectorStores(unittest.IsolatedAsyncioTestCase):
    def test_selection_is_distinct_and_local_inputs_are_preserved(self):
        local = [{"type": "collection", "id": "local"}, {"type": "file", "id": "attachment"}]
        remote = {"type": "collection", "id": STORE, "name": "Browser-provided title"}
        self.assertEqual(vector_stores.selections([*local, remote, remote]), ([STORE], local))
        with self.assertRaises(HTTPException):
            vector_stores.path("../files")
        with self.assertRaises(HTTPException):
            vector_stores.path(STORE, "../other")

    async def test_sdk_preserves_team_sharing_and_explicit_revocation(self):
        options = {"group_ids": ["department"], "share_group_ids": ["team"]}
        shared = {
            "id": STORE, "owner_kind": "user", "shared_group_id": "team", "permissions": {"write_stores": False}
        }
        writes = []

        def gateway(request):
            if request.method == "POST":
                writes.append((request.url.path, json.loads(request.content)))
                return openai_files.httpx.Response(200, json={"id": STORE})
            if request.url.path == "/v1/vector_stores/options":
                return openai_files.httpx.Response(200, json=options)
            return openai_files.httpx.Response(200, json={"data": [shared], "has_more": False})

        http = openai_files.DefaultAsyncHttpxClient(transport=openai_files.httpx.MockTransport(gateway))
        async with openai_files.AsyncOpenAI(api_key="test", base_url="http://gateway.test/v1", http_client=http) as client:
            @asynccontextmanager
            async def catalog(request, user):
                yield client

            with patch.object(vector_stores, "catalog", catalog):
                self.assertEqual(await vector_stores.options(None, "owner"), options)
                await vector_stores.create(None, "owner", {"shared_group_id": "team"})
                page = await vector_stores.stores(None, "reader")
                self.assertEqual(page["data"], [shared])
                await vector_stores.update(None, "owner", STORE, {"name": "Guide"})
                await vector_stores.update(None, "owner", STORE, {"shared_group_id": None})
        self.assertEqual(writes, [
            ("/v1/vector_stores", {"shared_group_id": "team"}),
            (f"/v1/vector_stores/{STORE}", {"name": "Guide"}),
            (f"/v1/vector_stores/{STORE}", {"shared_group_id": None}),
        ])

    async def test_attachment_failure_only_undoes_a_definitively_rejected_upload(self):
        for status in (400, 503):
            calls = []

            def gateway(request):
                calls.append((request.method, request.url.path))
                if request.url.path == "/v1/files":
                    return openai_files.httpx.Response(200, json={"id": "file-a"})
                if request.method == "DELETE":
                    return openai_files.httpx.Response(200, json={"id": "file-a", "deleted": True})
                # A repeat after a lost response would be a duplicate.
                return openai_files.httpx.Response(status if len(calls) == 2 else 400, json={"error": {}})

            http = openai_files.DefaultAsyncHttpxClient(transport=openai_files.httpx.MockTransport(gateway))
            client = openai_files.AsyncOpenAI(api_key="test", base_url="http://gateway.test/v1", http_client=http)
            with (
                self.subTest(status=status),
                patch.object(vector_stores, "ENABLED", True),
                patch.object(vector_stores, "OPENAI_FILES_API_BASE_URL", "http://gateway.test/v1"),
                patch.object(vector_stores, "get_client", AsyncMock(return_value=client)),
                self.assertRaises(HTTPException) as error,
            ):
                request = Request({"type": "http", "method": "POST"})
                await vector_stores.upload(request, object(), STORE, UploadFile(BytesIO(b"test"), filename="a.txt"))
            expected = [("POST", "/v1/files"), ("POST", f"/v1/vector_stores/{STORE}/files")]
            if status == 400:
                expected.append(("DELETE", "/v1/files/file-a"))
            self.assertEqual(calls, expected)
            self.assertEqual(error.exception.status_code, status)

    async def test_no_shared_key_when_user_token_missing(self):
        with (
            patch.object(vector_stores, "ENABLED", True),
            patch.object(vector_stores, "OPENAI_FILES_API_BASE_URL", "http://gateway.test/v1"),
            patch.object(openai_files, "OPENAI_FILES_API_KEY", "static-credential"),
            patch.object(openai, "get_openai_runtime_config", AsyncMock(return_value=(None, [], [], {}))),
            self.assertRaises(HTTPException) as denied,
        ):
            await vector_stores.options(None, object())
        self.assertEqual(denied.exception.status_code, 401)

    async def test_every_chat_retrieves_fresh_results_and_uses_backend_citations(self):
        result = {
            "file_id": "file-a",
            "filename": "notice.txt",
            "score": 0.8,
            "content": [{"text": "A short passage"}],
        }
        service = AsyncMock()
        service.post.side_effect = [{"data": [result]}, {"data": []}]

        @asynccontextmanager
        async def catalog(request, user):
            yield service

        with patch.object(vector_stores, "catalog", catalog):
            found, missing = await vector_stores.sources(None, "one", [STORE], "find")
            self.assertEqual(missing, 0)
            self.assertEqual(found[0]["document"], ["A short passage"])
            self.assertEqual(found[0]["source"]["name"], "notice.txt")
            self.assertEqual(await vector_stores.sources(None, "two", [STORE], "find"), ([], 0))

    async def test_expired_selection_does_not_remove_other_sources_or_repeat_search(self):
        calls = []

        def gateway(request):
            calls.append(request.url.path)
            self.assertEqual(json.loads(request.content)["query"], "a" * 8192)
            if "vs_missing" in request.url.path:
                return openai_files.httpx.Response(404, json={"error": {}})
            if "vs_unavailable" in request.url.path:
                return openai_files.httpx.Response(503, json={"error": {}})
            hit = {
                "file_id": "file-a",
                "filename": "guide.md",
                "score": 0.8,
                "content": [{"text": "A useful passage"}],
            }
            return openai_files.httpx.Response(200, json={"data": [hit]})

        http = openai_files.DefaultAsyncHttpxClient(transport=openai_files.httpx.MockTransport(gateway))
        client = openai_files.AsyncOpenAI(api_key="test", base_url="http://gateway.test/v1", http_client=http)
        with (
            patch.object(vector_stores, "ENABLED", True),
            patch.object(vector_stores, "OPENAI_FILES_API_BASE_URL", "http://gateway.test/v1"),
            patch.object(vector_stores, "get_client", AsyncMock(return_value=client)),
        ):
            sources, missing = await vector_stores.sources(
                Request({"type": "http", "method": "POST"}), "member",
                [STORE, "vs_missing", "vs_unavailable"], "a" * 9000,
            )
        self.assertEqual(missing, 2)
        self.assertEqual(len(calls), 3)
        self.assertEqual([s["document"] for s in sources], [["A useful passage"]])
