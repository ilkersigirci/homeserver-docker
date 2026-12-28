"""Remote knowledge always uses the signed-in caller, including for retrieval."""

import asyncio
import gzip
import json
import unittest
from contextlib import nullcontext
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import httpx
from fastapi import FastAPI, HTTPException, Request
from starlette.requests import ClientDisconnect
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

        with patch.object(vector_stores, "catalog", return_value=nullcontext(service)):
            found, missing = await vector_stores.sources(None, "one", [STORE], "find")
            self.assertEqual(missing, 0)
            self.assertEqual(found[0]["document"], ["A short passage"])
            self.assertEqual(found[0]["source"]["name"], "notice.txt")
            self.assertEqual(await vector_stores.sources(None, "two", [STORE], "find"), ([], 0))

    async def test_citations_follow_the_file_across_turns_even_with_equal_names(self):
        from open_webui.utils.middleware import get_source_context

        async def search(path, **kwargs):
            file_id = 'file-a' if 'vs_team' in path else 'file-b'
            return {'data': [{
                'file_id': file_id, 'filename': 'policy.md', 'score': 0.8,
                'content': [{'text': 'Same wording'}],
            }]}

        numbers = {}
        with patch.object(vector_stores, "catalog", return_value=nullcontext(SimpleNamespace(post=search))):
            for stores, expected in [(['vs_team', 'vs_mine'], [1, 2]), (['vs_mine', 'vs_team'], [2, 1])]:
                sources, _ = await vector_stores.sources(None, 'member', stores, 'policy')
                get_source_context(sources, numbers)
                self.assertEqual([s['citation_ids'][0] for s in sources], expected)
                self.assertEqual([s['source']['name'] for s in sources], ['policy.md', 'policy.md'])

    async def test_shared_passages_use_best_score_before_the_eight_passage_limit(self):
        def hit(number, score):
            return {
                'file_id': 'file-one', 'filename': 'notes.md', 'score': score,
                'content': [{'text': f'Passage {number}'}],
            }

        service = AsyncMock()
        service.post.side_effect = [
            {'data': [hit(i, 0.8) for i in range(5)]},
            {'data': [hit(i, 0.9) for i in range(3, 8)]},
            {'data': [hit(8, 0.1)]},
        ]

        with patch.object(vector_stores, "catalog", return_value=nullcontext(service)):
            sources, missing = await vector_stores.sources(None, 'member', ['vs_a', 'vs_b', 'vs_c'], 'find')
        self.assertEqual(missing, 0)
        self.assertEqual([s['document'][0] for s in sources], [f'Passage {i}' for i in (3, 4, 5, 6, 7, 0, 1, 2)])
        self.assertEqual(sources[0]['source']['id'], 'vs_b:file-one')
        self.assertEqual(sources[0]['distances'], [0.9])

class GatewayBody(httpx.AsyncByteStream):
    def __init__(self, *chunks):
        self.chunks = chunks
        self.reads = 0
        self.closed = False

    async def __aiter__(self):
        for chunk in self.chunks:
            self.reads += 1
            if isinstance(chunk, Exception):
                raise chunk
            yield chunk

    async def aclose(self):
        self.closed = True


class GatewayRoutes(unittest.IsolatedAsyncioTestCase):
    """Exercise the WebUI router and real OpenAI SDK with only gateway HTTP mocked."""

    stores = "/api/v1/vector_stores"
    uploads = f"{stores}/{STORE}/files"
    content = f"/v1/vector_stores/{STORE}/files/file-a/content"
    indexed = "/api" + content
    path = indexed + "?format=original"

    async def asyncSetUp(self):
        self.app = FastAPI()
        self.app.include_router(vector_stores.router, prefix=self.stores)
        self.app.dependency_overrides[vector_stores.get_verified_user] = lambda: SimpleNamespace(id="member")
        self.browser = await self.enterAsyncContext(
            httpx.AsyncClient(transport=httpx.ASGITransport(app=self.app), base_url="http://webui.test")
        )
        self.requests = []
        self.body = GatewayBody(b"\x89PNG", b"\0\xff")
        self.status = 200
        self.content_error = None
        self.headers = {"content-type": "application/octet-stream"}
        self.index = httpx.Response(200, json={"data": [{"type": "text", "text": "parsed"}]})

        def respond(request):
            if request.method == "POST":
                if request.url.path.endswith("/search"):
                    return httpx.Response(200, json={"data": []})
                return httpx.Response(200, json={"id": "file-a"})
            self.assertEqual(request.url.path, self.content)
            if not request.url.query:
                return self.index
            self.assertIn(request.url.params["format"], ("original", "preview"))
            if self.content_error:
                return httpx.Response(self.content_error, headers={"x-should-retry": "false"}, json={"error": {}})
            return httpx.Response(self.status, stream=self.body, headers=self.headers)

        self.respond = respond

        def gateway(request):
            self.requests.append(request)
            return self.respond(request)

        def http_client(**kwargs):
            self.assertIs(kwargs["verify"], openai_files.FILES_SSL)
            self.client = httpx.AsyncClient(transport=httpx.MockTransport(gateway))
            return self.client

        url = "http://gateway.test/v1"
        self.enterContext(patch.multiple(vector_stores, ENABLED=True, OPENAI_FILES_API_BASE_URL=url))
        self.enterContext(patch.multiple(
            openai_files,
            OPENAI_FILES_API_BASE_URL=url,
            OPENAI_FILES_API_KEY="static-key",
            OPENAI_FILES_API_PARAMS={},
            ENABLE_FORWARD_USER_INFO_HEADERS=False,
            DefaultAsyncHttpxClient=http_client,
        ))
        config = (True, [url], [""], {"0": {"auth_type": "system_oauth"}})
        self.enterContext(patch.object(openai, "get_openai_runtime_config", AsyncMock(return_value=config)))
        self.token = self.enterContext(
            patch("open_webui.utils.oauth.get_system_oauth_token", AsyncMock(return_value={"access_token": "member"}))
        )

    async def test_sdk_preserves_team_sharing_and_explicit_revocation(self):
        options = {"group_ids": ["department"], "share_group_ids": ["team"]}
        shared = {
            "id": STORE, "owner_kind": "user", "shared_group_id": "team", "permissions": {"write_stores": False}
        }

        def respond(request):
            if request.method == "POST":
                return httpx.Response(200, json={"id": STORE})
            if request.url.path == "/v1/vector_stores/options":
                return httpx.Response(200, json=options)
            return httpx.Response(200, json={"data": [shared], "has_more": False})

        self.respond = respond
        self.assertEqual((await self.browser.get(self.stores + "/options")).json(), options)
        self.assertEqual((await self.browser.get(self.stores)).json()["data"], [shared])
        writes = [
            (self.stores, {"shared_group_id": "team"}),
            (f"{self.stores}/{STORE}", {"name": "Guide"}),
            (f"{self.stores}/{STORE}", {"shared_group_id": None}),
        ]
        for path, body in writes:
            response = await self.browser.post(path, json=body)
            self.assertEqual(response.status_code, 200)
        self.assertEqual(
            [("/api" + r.url.path, json.loads(r.content)) for r in self.requests if r.method == "POST"], writes
        )

    async def test_attachment_failure_only_undoes_a_definitively_rejected_upload(self):
        for status in (400, 503):
            with self.subTest(status=status):
                self.requests.clear()
                self.respond = AsyncMock(side_effect=[
                    httpx.Response(200, json={"id": "file-a"}),
                    httpx.Response(status, json={"error": {}}),
                    httpx.Response(200, json={"id": "file-a", "deleted": True}),
                ])
                response = await self.browser.post(self.uploads, files={"file": ("a.txt", b"test")})
                expected = [("POST", "/v1/files"), ("POST", f"/v1/vector_stores/{STORE}/files")]
                if status == 400:
                    expected.append(("DELETE", "/v1/files/file-a"))
                    self.assertEqual(self.requests[-1].url.params["if_detached"], "true")
                self.assertEqual([(r.method, r.url.path) for r in self.requests], expected)
                self.assertEqual(response.status_code, status)

    async def test_expired_selection_does_not_remove_other_sources_or_repeat_search(self):
        async def gateway(request):
            self.assertEqual(json.loads(request.content)["query"], "a" * 8192)
            if "vs_slow" in request.url.path:
                await asyncio.sleep(5)
            if "vs_unexpected" in request.url.path:
                return httpx.Response(200, text="<html>Temporarily unavailable</html>")
            if "vs_empty" in request.url.path:
                return httpx.Response(200, headers={"Content-Type": "application/json"})
            if "vs_missing" in request.url.path:
                return httpx.Response(404, json={"error": {}})
            if "vs_unavailable" in request.url.path:
                return httpx.Response(503, json={"error": {}})
            hit = {
                "file_id": "file-a",
                "filename": "guide.md",
                "score": 0.8,
                "content": [{"text": "A useful passage"}],
            }
            return httpx.Response(200, json={"data": [hit]})

        self.respond = gateway
        with patch.object(vector_stores, "CHAT_SEARCH_SECONDS", 0.1):
            async with asyncio.timeout(2):
                sources, missing = await vector_stores.sources(
                    Request({"type": "http", "method": "POST"}), SimpleNamespace(id="member"),
                    [STORE, "vs_missing", "vs_unavailable", "vs_slow", "vs_unexpected", "vs_empty"], "a" * 9000,
                )
        self.assertEqual(missing, 5)
        self.assertEqual(len(self.requests), 6)
        self.assertEqual([s["document"] for s in sources], [["A useful passage"]])

    async def test_only_chat_retrieval_sends_the_chat_id_to_the_gateway(self):
        request = Request({"type": "http", "method": "POST"})
        await vector_stores.sources(request, SimpleNamespace(id="member"), [STORE, "vs_b"], "find", "chat-one")
        response = await self.browser.post(f"/api/v1/vector_stores/{STORE}/search", json={"query": "find"})
        self.assertEqual(response.status_code, 200)
        self.assertEqual(
            [r.headers.get("X-LiteLLM-Session-ID") for r in self.requests], ["chat-one", "chat-one", None]
        )

    async def test_upload_keeps_the_path_that_names_a_file_from_a_folder(self):
        path = f"/v1/vector_stores/{STORE}/files"
        response = await self.browser.post("/api" + path, files={"file": ("handbook/hr/leave.md", b"test")})
        self.assertEqual(response.status_code, 200)
        self.assertEqual([r.url.path for r in self.requests], ["/v1/files", path])
        self.assertIn(b'filename="handbook/hr/leave.md"', self.requests[0].content)

    async def test_upload_checks_the_session_before_it_reads_the_file(self):
        form = httpx.Request("POST", "http://webui.test", files={"file": ("big.pdf", b"x" * 4096)})
        content = form.read()
        expired = False
        arrived = []

        def session():
            if expired:
                raise HTTPException(401, "Invalid token")
            return SimpleNamespace(id="member")

        async def arriving():
            nonlocal expired
            for chunk in (content[:2048], content[2048:]):
                arrived.append(self.token.await_count)
                yield chunk
                # A large file outlasts the token its request was sent with.
                expired = True

        self.app.dependency_overrides[vector_stores.get_verified_user] = session
        headers = dict(form.headers)
        response = await self.browser.post(self.uploads, content=arriving(), headers=headers)
        self.assertEqual(response.status_code, 200)
        self.assertIn(b"x" * 4096, self.requests[0].content)
        self.assertEqual(arrived, [1, 1])
        self.assertEqual(self.token.await_count, 2)

        # A request without a session is refused before any of its file is accepted.
        del arrived[:], self.requests[:]
        response = await self.browser.post(self.uploads, content=arriving(), headers=headers)
        self.assertEqual((response.status_code, arrived, self.requests), (401, [], []))

    async def test_cancelled_upload_is_not_a_server_error(self):
        form = httpx.Request("POST", "http://webui.test", files={"file": ("big.pdf", b"x" * 4096)})
        arriving = [{"type": "http.request", "body": form.read()[:2048], "more_body": True}, {"type": "http.disconnect"}]
        scope = {
            "type": "http", "method": "POST", "asgi": {"spec_version": "2.4"}, "query_string": b"",
            "path": self.uploads,
            "headers": [(k.lower(), v) for k,v in form.headers.raw],
        }
        answer = []
        await self.app(scope, AsyncMock(side_effect=arriving), AsyncMock(side_effect=answer.append))
        self.assertEqual((answer[0]["status"], self.requests), (400, []))

    async def test_upload_requires_a_multipart_body_with_known_length(self):
        response = await self.browser.post(self.uploads, data={"file": "text"})
        self.assertEqual((response.status_code, self.requests, self.token.await_count), (415, [], 0))

        async def chunks():
            self.fail("length check must precede the body")
            yield b""

        response = await self.browser.post(self.uploads, content=chunks(), headers={"content-type": "multipart/form-data; boundary=x"})
        self.assertEqual(response.status_code, 411)

    async def test_upload_forwards_webui_limit_and_rejects_large_envelopes_early(self):
        with patch.object(vector_stores, "get_max_file_size_bytes", AsyncMock(return_value=4)):
            response = await self.browser.post(self.uploads, files={"file": ("test.txt", b"X"*1048576)})
            self.assertEqual((response.status_code, self.requests), (413, []))
            response = await self.browser.post(self.uploads, files={"file": ("test.txt", b"fits")})
            self.assertEqual(response.status_code, 200)
        self.assertEqual(self.requests[0].url.params["max_bytes"], "4")
        self.assertEqual(self.requests[0].url.params["delete_on_detach"], "true")
        self.assertNotIn("delete_on_detach", self.requests[1].url.params)
        self.assertIn(b"fits", self.requests[0].content)

    async def test_original_and_preview_ranges_preserve_offsets_and_use_the_callers_token(self):
        self.status = 206
        self.headers.update({"accept-ranges": "bytes", "content-range": "bytes 16-21/100", "content-length": "6"})
        for fmt, mime in (("original", "application/octet-stream"), ("preview", "application/pdf")):
            with self.subTest(format=fmt):
                self.headers["content-type"] = mime
                self.body = GatewayBody(b"abc", b"def")
                response = await self.browser.get(f"{self.indexed}?format={fmt}", headers={"Range": "bytes=16-21"})
                self.assertEqual(response.status_code, 206)
                self.assertEqual(response.content, b"abcdef")
                for header in ("content-range", "accept-ranges", "content-length"):
                    self.assertEqual(response.headers[header], self.headers[header])
                self.assertEqual(response.headers["content-disposition"], "attachment")
                request = self.requests[-1]
                self.assertEqual(request.url.query, f"format={fmt}".encode())
                self.assertEqual(request.headers["range"], "bytes=16-21")
                self.assertEqual(request.headers["authorization"], "Bearer member")
                self.assertTrue(self.body.closed and self.client.is_closed)

    async def test_pending_preview_polls_the_content_url_using_the_signed_in_users_gateway(self):
        self.status = 202
        self.headers = {"content-type": "application/json", "retry-after": "3"}
        for query in ("format=preview&retry=true", "format=preview"):
            self.body = GatewayBody(b'{"status":"in_progress"}')
            response = await self.browser.get(self.indexed + "?" + query, headers={"Range": "bytes=0-0"})
            self.assertEqual(response.status_code, 202)
            self.assertEqual(response.json(), {"status": "in_progress"})
            self.assertEqual(response.headers["retry-after"], "3")
            self.assertNotIn("content-disposition", response.headers)
            request = self.requests[-1]
            self.assertEqual(request.url.path, self.content)
            self.assertEqual(request.url.query, query.encode())
            self.assertEqual(request.headers["authorization"], "Bearer member")
            self.assertEqual(request.headers["range"], "bytes=0-0")

    async def test_original_streams_one_store_request_with_the_users_token(self):
        self.headers.update({"content-length": "6", "set-cookie": "private=x"})
        response = await self.browser.get(self.path + "&on_behalf_of=other")
        self.assertEqual([(r.method, r.url.path) for r in self.requests], [("GET", self.content)])
        self.assertEqual(self.requests[0].headers["authorization"], "Bearer member")
        self.assertEqual(self.requests[0].headers["accept-encoding"], "identity")
        self.assertEqual(self.requests[0].url.query, b"format=original")
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.content, b"\x89PNG\0\xff")
        self.assertEqual(response.headers["content-length"], "6")
        self.assertNotIn("set-cookie", response.headers)
        self.assertEqual(response.headers["content-type"], "application/octet-stream")
        self.assertEqual(response.headers["content-disposition"], "attachment")
        self.assertEqual(response.headers["x-content-type-options"], "nosniff")
        self.assertEqual(response.headers["cache-control"], "private, no-store")
        self.assertTrue(self.body.closed and self.client.is_closed)

    async def test_decoded_upload_never_uses_the_encoded_size(self):
        data = gzip.compress(b"original")
        self.headers.update({"content-encoding": "gzip", "content-length": str(len(data))})
        self.body = GatewayBody(data)
        response = await self.browser.get(self.path)
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.content, b"original")
        self.assertEqual(response.headers["content-type"], "application/octet-stream")
        self.assertNotIn("content-encoding", response.headers)
        self.assertNotIn("content-length", response.headers)
        self.assertTrue(self.body.closed and self.client.is_closed)

    async def test_missing_oauth_never_uses_the_shared_key(self):
        self.token.return_value = None
        self.assertEqual((await self.browser.get(self.path)).status_code, 401)
        self.assertFalse(self.requests)

    async def test_indexed_text_uses_the_same_path_without_format(self):
        response = await self.browser.get(self.indexed, headers={"Range": "bytes=16-21"})
        self.assertNotIn("range", self.requests[0].headers)
        self.assertEqual(response.headers["cache-control"], "private, no-store")
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.json(), {"data": [{"type": "text", "text": "parsed"}]})
        self.assertFalse(self.requests[0].url.query)
        self.assertEqual([r.url.path for r in self.requests], [self.content])
        self.assertEqual(self.requests[0].headers["authorization"], "Bearer member")
        self.assertTrue(self.client.is_closed)

    async def test_failed_indexing_does_not_imply_the_file_is_still_processing(self):
        self.index = httpx.Response(
            409, headers={"x-should-retry": "false"}, json={"error": {"message": "status: failed"}}
        )
        response = await self.browser.get(self.indexed)
        self.assertEqual(response.status_code, 409)
        self.assertEqual(response.json()["detail"], "Indexed text is unavailable. Check the file status in the list.")
        self.assertEqual([r.url.path for r in self.requests], [self.content])
        self.assertTrue(self.client.is_closed)

    async def test_invalid_ids_and_formats_never_reach_the_gateway(self):
        for path in (self.path.replace("file-a", "local-id"), self.path.replace(STORE, "local")):
            self.assertEqual((await self.browser.get(path)).status_code, 404)
        self.assertEqual((await self.browser.get(self.indexed + "?format=markdown")).status_code, 422)
        self.assertFalse(self.requests)

    async def test_indexed_page_is_never_downloaded_as_an_original(self):
        self.headers["content-type"] = "application/json"
        self.body = GatewayBody(self.index.content)
        response = await self.browser.get(self.path)
        self.assertEqual(response.status_code, 404)
        self.assertNotIn("parsed", response.text)
        self.assertEqual(self.body.reads, 0)
        self.assertTrue(self.body.closed and self.client.is_closed)

    async def test_content_errors_match_the_requested_format(self):
        for output, status, detail in (
            ("original", 403, "Permission denied."),
            ("original", 404, "Knowledge base or file unavailable."),
            ("original", 409, "The file or knowledge base is unavailable in its current state."),
            ("original", 422, "The knowledge service rejected this request."),
            ("preview", 422, "Unable to prepare the preview. Open Indexed text or download the original."),
            ("original", 502, "Knowledge service unavailable."),
        ):
            with self.subTest(output=output, status=status):
                self.content_error = status
                self.requests.clear()
                response = await self.browser.get(self.indexed, params={"format": output})
                self.assertEqual(response.status_code, status)
                self.assertEqual(response.json(), {"detail": detail})
                self.assertEqual([r.url.path for r in self.requests], [self.content])
                self.assertTrue(self.client.is_closed)

    async def stream(self, send, receive=None):
        scope = {
            "type": "http", "method": "GET", "asgi": {"spec_version": "2.3" if receive else "2.4"},
            "path": self.indexed, "query_string": b"format=original", "headers": [],
        }
        await self.app(scope, receive or AsyncMock(return_value={"type": "http.disconnect"}), send)

    async def test_body_read_failure_aborts_without_retry(self):
        for chunks in ([], [b"first"]):
            self.body = GatewayBody(*chunks, httpx.ReadError("upstream"))
            events = []
            self.requests.clear()
            with self.assertRaises(httpx.ReadError):
                await self.stream(AsyncMock(side_effect=events.append))
            self.assertEqual(events[0]["status"], 200)
            self.assertEqual([event["body"] for event in events[1:]], chunks)
            self.assertTrue(all(event["more_body"] for event in events[1:]))
            self.assertEqual(len(self.requests), 1)
            self.assertTrue(self.body.closed and self.client.is_closed)

    async def test_disconnect_closes_even_before_the_first_body_send(self):
        for stage in ("http.response.start", "http.response.body"):
            self.body = GatewayBody(b"first", b"second")

            async def send(message, stage=stage):
                self.assertEqual(self.body.reads, 0 if message["type"] == "http.response.start" else 1)
                if message["type"] == stage:
                    self.assertFalse(self.body.closed)
                    raise OSError("browser left")

            with self.assertRaises(ClientDisconnect):
                await self.stream(send)
            self.assertTrue(self.body.closed and self.client.is_closed)

    async def test_disconnect_while_waiting_for_the_next_chunk(self):
        waiting = asyncio.Event()

        class SlowBody(GatewayBody):
            async def __aiter__(self):
                yield b"first"
                waiting.set()
                await asyncio.Event().wait()

        async def receive():
            await waiting.wait()
            return {"type": "http.disconnect"}

        self.body = SlowBody()
        send = AsyncMock()
        await asyncio.wait_for(self.stream(send, receive), timeout=5)
        self.assertEqual(send.await_args.args[0]["body"], b"first")
        self.assertTrue(self.body.closed and self.client.is_closed)
