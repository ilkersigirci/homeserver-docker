import os
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import httpx
from pydantic import SecretStr

from lfx.base.data import storage_utils
from lfx.custom.eval import eval_custom_component_code
from lfx.schema.message import Message
from lfx.utils import ssrf_httpx


class DocumentInputTests(unittest.IsolatedAsyncioTestCase):
    @classmethod
    def setUpClass(cls):
        cls.code = (Path(os.environ["LANGFLOW_COMPONENTS_PATH"]) / "responses/openai_files_api.py").read_text()
        cls.component_class = eval_custom_component_code(cls.code)

    def component(self, files=None, ids=None, **kwargs):
        component = self.component_class(
            _code=self.code,
            message=Message(text="Question", sender="User", files=files or []),
            api_base="https://files.example.com/v1",
            api_key=SecretStr("test-token"),
            **kwargs,
        )
        parts = [{"type": "input_file", "file_id": file_id} for file_id in ids or []]
        # Playground uploads need no end user; file IDs are read as the gateway's end user.
        context = {"responses_input": [{"role": "user", "content": parts}] if parts else []}
        if parts:
            context["responses_safety_identifier"] = "end-user"
        component.set_vertex(SimpleNamespace(graph=SimpleNamespace(context=context)))
        return component

    def client(self, handler):
        return patch.object(
            ssrf_httpx,
            "ssrf_protected_httpx_client_kwargs_for_url",
            side_effect=lambda _url: ({}, {"transport": httpx.MockTransport(handler)}),
        )

    def metadata(self, status="processed"):
        return {
            "id": "file-uploaded",
            "object": "file",
            "filename": "document.pdf",
            "bytes": 10,
            "created_at": 0,
            "purpose": "user_data",
            "status": status,
        }

    async def test_playground_documents_upload_and_use_extracted_markdown_without_native_reparse(self):
        requests = []
        cache_data = {}
        cache = SimpleNamespace(get=cache_data.get, set=lambda key, value: cache_data.update({key: value}))

        def respond(request):
            requests.append(request)
            if request.url.path.endswith("/content"):
                return httpx.Response(200, text="# Shared extraction\nThe answer is 742.", headers={"Content-Type": "text/markdown"})
            return httpx.Response(200, json=self.metadata())

        component = self.component(["user/document.pdf", "user/photo.png", "user/note.txt"])
        before = component.message.model_dump()
        with (
            self.client(respond),
            patch.object(storage_utils, "to_storage_path", side_effect=lambda p: p),
            patch.object(storage_utils, "read_file_bytes", AsyncMock(return_value=b"%PDF sample")) as read,
            patch("langflow.services.deps.get_cache_service", return_value=cache),
        ):
            result = await component.build_message()
            repeated = await component.build_message()
        self.assertEqual(read.await_count, 2)
        self.assertEqual(sum(r.method == "POST" for r in requests), 1)
        upload = next(r for r in requests if r.method == "POST")
        self.assertIn(b'filename="document.pdf"', upload.content)
        self.assertIn(b"user_data", upload.content)
        self.assertIn(b"%PDF sample", upload.content)
        self.assertEqual(upload.headers["Authorization"], "Bearer test-token")
        self.assertEqual(component.message.model_dump(), before)
        self.assertEqual(result.files, ["user/photo.png", "user/note.txt"])
        self.assertEqual(result.text, repeated.text)
        self.assertIn("# Shared extraction", result.text)

    async def test_waits_for_extraction_and_uses_same_normalization_for_file_ids(self):
        statuses = iter(["uploaded", "processed"])
        requests = []

        def respond(request):
            requests.append(request.url.path)
            if request.url.path.endswith("/content"):
                return httpx.Response(200, text="Sheet: Budget\nRow 1 | Total: 42", headers={"Content-Type": "text/markdown"})
            return httpx.Response(200, json=self.metadata(next(statuses)))

        with self.client(respond):
            result = await self.component(ids=["file-1", "file-1"]).build_message()
        self.assertEqual(requests, ["/v1/files/file-1", "/v1/files/file-1", "/v1/files/file-1/content"])
        self.assertIn("Total: 42", result.text)
        self.assertNotIn("file-1", result.text)
        self.assertIn("document.pdf", result.text)

    async def test_failed_processing_stops_before_content_or_model(self):
        requests = []

        def respond(request):
            requests.append(request)
            return httpx.Response(200, json=self.metadata("error"))

        with self.client(respond), self.assertRaisesRegex(ValueError, "extraction failed"):
            await self.component(ids=["file-1"]).build_message()
        self.assertEqual(len(requests), 1)

    async def test_storage_scope_denial_prevents_upload(self):
        with (
            self.client(lambda _: self.fail("HTTP must not run")),
            patch.object(storage_utils, "to_storage_path", side_effect=lambda p: p),
            patch.object(
                storage_utils, "read_file_bytes", AsyncMock(side_effect=PermissionError("outside user scope"))
            ),
            self.assertRaises(PermissionError),
        ):
            await self.component(["another-user/document.pdf"]).build_message()

    async def test_document_limit_and_empty_content_fail_clearly(self):
        for content, error in [
            (httpx.Response(200, text="123456", headers={"Content-Type": "text/markdown"}), "retrieval flow"),
            (httpx.Response(200, text="  \n", headers={"Content-Type": "text/markdown"}), "no readable"),
            (httpx.Response(200, json={"results": []}), "application/json instead of markdown"),
        ]:
            with self.subTest(content=content.text):

                def respond(request):
                    return content if request.url.path.endswith("/content") else httpx.Response(200, json=self.metadata())

                with self.client(respond), self.assertRaisesRegex(ValueError, error):
                    await self.component(ids=["file-1"], max_characters=5).build_message()

    async def test_cache_is_scoped_to_credential_owner_and_content_and_handles_deleted_files(self):
        cache_data = {}
        cache = SimpleNamespace(
            get=AsyncMock(side_effect=cache_data.get), set=AsyncMock(side_effect=lambda k, v: cache_data.update({k: v}))
        )
        posts = []
        deleted = False

        def respond(request):
            if request.method == "POST":
                posts.append(request)
            if deleted and request.method == "GET" and request.url.path == "/v1/files/file-uploaded":
                return httpx.Response(404, json={"error": {"message": "deleted"}})
            return httpx.Response(200, json=self.metadata())

        component = self.component()
        # Exercise just upload resolution; the full build tests cover polling and normalization.
        from openai import AsyncOpenAI

        async with AsyncOpenAI(
            api_key="test",
            base_url="https://files.example.com/v1",
            http_client=httpx.AsyncClient(transport=httpx.MockTransport(respond)),
        ) as client:
            with (
                patch.object(storage_utils, "to_storage_path", side_effect=lambda p: p),
                patch.object(storage_utils, "read_file_bytes", AsyncMock(return_value=b"first")) as read,
                patch("langflow.services.deps.get_cache_service", return_value=cache),
            ):
                # Each credential and end user owns its uploads, so neither reuses another's file ID.
                for token, user in [("key-1", None), ("key-1", None), ("key-2", None), ("key-2", "end-user")]:
                    await component._cached_upload(client, "user/document.pdf", str(client.base_url), token, user)
                self.assertEqual(len(posts), 3)
                read.return_value = b"changed"
                await component._cached_upload(client, "user/document.pdf", str(client.base_url), "key-2", None)
                self.assertEqual(len(posts), 4)
                deleted = True
                await component._cached_upload(client, "user/document.pdf", str(client.base_url), "key-2", None)
                self.assertEqual(len(posts), 5)


if __name__ == "__main__":
    unittest.main()
