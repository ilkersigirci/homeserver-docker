import os
import unittest
from contextlib import contextmanager
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import httpx
from openai import APIStatusError
from pydantic import SecretStr

from lfx.components.input_output.chat import ChatInput
from lfx.components.input_output.chat_output import ChatOutput
from lfx.custom.directory_reader.utils import abuild_custom_component_list_from_path
from lfx.custom.eval import eval_custom_component_code
from lfx.graph.graph.base import Graph
from lfx.schema.message import Message
from lfx.utils import ssrf_httpx
from lfx.utils.ssrf_protection import SSRFProtectionError


DATA_URL = "data:image/png;base64,aW1hZ2U="


COMPONENTS_PATH = Path(os.environ["LANGFLOW_COMPONENTS_PATH"])


class OpenaiFilesAPITests(unittest.IsolatedAsyncioTestCase):
    @classmethod
    def setUpClass(cls):
        cls.code = (COMPONENTS_PATH / "responses/openai_files_api.py").read_text()
        cls.component_class = eval_custom_component_code(cls.code)

    def component(self, file_ids, message=None, input_items=None, user="end-user", **kwargs):
        component = self.component_class(
            _code=self.code,
            message=message if message is not None else Message(text="Summarize", sender="User"),
            **kwargs,
        )
        if input_items is None:
            parts = [{"type": "input_file", "file_id": file_id} for file_id in file_ids]
            input_items = [{"role": "user", "content": parts}] if parts else []
        # The Responses endpoint puts the validated input and the gateway's end user in the run context.
        context = {"responses_input": input_items, "responses_safety_identifier": user}
        component.set_vertex(SimpleNamespace(graph=SimpleNamespace(context=context)))
        return component

    @contextmanager
    def http(self, handler):
        def route(request):
            if request.method == "GET" and not request.url.path.endswith("/content"):
                return httpx.Response(
                    200,
                    json={
                        "id": request.url.path.rsplit("/", 1)[-1],
                        "object": "file",
                        "bytes": 10,
                        "created_at": 0,
                        "filename": "document.pdf",
                        "purpose": "user_data",
                        "status": "processed",
                    },
                )
            return handler(request)

        # Stands in for Langflow's SSRF-pinned client settings; one call per Files API client.
        with patch.object(
            ssrf_httpx,
            "ssrf_protected_httpx_client_kwargs_for_url",
            side_effect=lambda _url: ({}, {"follow_redirects": False, "transport": httpx.MockTransport(route)}),
        ) as client:
            yield client

    async def test_empty_ids_preserve_original_message_without_http_or_settings(self):
        for files in ([], ["playground/document.txt"]):
            with self.subTest(files=files):
                message = Message(text="Question", files=files, sender="User", session_id="session-1")
                with self.http(lambda _request: httpx.Response(500)) as client:
                    output = await self.component([], message).build_message()
                self.assertIs(output, message)
                self.assertEqual(output.files, files)
                client.assert_not_called()

    async def test_fetches_distinct_ids_and_preserves_input(self):
        message = Message(
            content_blocks=[{"type": "text", "text": "Compare"}],
            sender="User",
            session_id="session-1",
            files=["playground/document.txt"],
            session_metadata={"example": {"value": "original"}},
        )
        before = message.model_dump()
        requests = []

        def respond(request):
            requests.append(request)
            return httpx.Response(200, text="Content café", headers={"Content-Type": "text/markdown"})

        component = self.component(
            ["file-first", "file-second", "file-first"],
            message,
            api_base="https://files.example.com/v1/",
            api_key=SecretStr("test-token"),
            timeout=7,
        )
        with self.http(respond) as client:
            output = await component.build_message()

        client.assert_called_once_with("https://files.example.com/v1")
        self.assertEqual(
            [str(request.url) for request in requests],
            [
                # files-api reads the IDs as the gateway's end user.
                "https://files.example.com/v1/files/file-first/content?on_behalf_of=end-user&format=markdown",
                "https://files.example.com/v1/files/file-second/content?on_behalf_of=end-user&format=markdown",
            ],
        )
        for request in requests:
            self.assertEqual(request.method, "GET")
            self.assertEqual(request.headers["Authorization"], "Bearer test-token")
            self.assertEqual(request.extensions["timeout"]["read"], 7)
        self.assertIsNot(output, message)
        self.assertIsInstance(output, Message)
        self.assertEqual(message.model_dump(), before)
        self.assertTrue(output.text.startswith("Compare\n\n"))
        self.assertEqual(output.files, message.files)
        self.assertIsNot(output.files, message.files)
        self.assertEqual(output.session_metadata, message.session_metadata)
        self.assertIsNot(output.session_metadata, message.session_metadata)
        self.assertEqual(output.session_id, message.session_id)
        self.assertEqual(output.sender, "User")
        self.assertNotIn("file-first", output.text)
        self.assertNotIn("file-second", output.text)
        self.assertEqual(output.text.count("Content café"), 2)

    async def test_encodes_file_id_as_one_path_segment(self):
        requests = []

        def respond(request):
            requests.append(request)
            return httpx.Response(200, text="Content", headers={"Content-Type": "text/markdown"})

        with self.http(respond):
            await self.component(["file a/b?#"], api_base="https://files.example.com/v1").build_message()
        self.assertEqual(requests[0].url.path, "/v1/files/file a/b?#/content")
        self.assertEqual(requests[0].url.raw_path.split(b"?")[0], b"/v1/files/file%20a%2Fb%3F%23/content")
        self.assertEqual(requests[0].headers["Authorization"], "Bearer unused")

    async def test_http_errors_redirects_and_non_markdown_stop_execution(self):
        responses = [
            httpx.Response(401, json={"error": "unauthorized"}),
            httpx.Response(404, json={"error": "missing file"}),
            httpx.Response(500, json={"error": "unavailable"}),
            httpx.Response(302, headers={"Location": "https://another.example.com/content"}),
            httpx.Response(200, text="not markdown"),
            httpx.Response(200, html="<html>Sign in</html>"),
            httpx.Response(
                200,
                content=b"binary",
                headers={"Content-Type": "application/octet-stream"},
            ),
        ]
        for response in responses:
            with self.subTest(status=response.status_code, body=response.content):
                with self.http(lambda _request: response) as client:
                    with self.assertRaises((ValueError, APIStatusError)):
                        await self.component(["file-1"], api_base="https://files.example.com/v1").build_message()
                self.assertEqual(client.call_count, 1)

    async def test_network_policy_denial_is_not_bypassed(self):
        with (
            patch("httpx.AsyncClient.send") as send,
            patch.object(
                ssrf_httpx,
                "validate_and_resolve_connector_url",
                side_effect=SSRFProtectionError("blocked"),
            ),
            self.assertRaises(SSRFProtectionError),
        ):
            await self.component(["file-1"], api_base="https://files.example.com/v1").build_message()
        send.assert_not_called()

    async def test_file_ids_need_the_end_user_identity(self):
        # Without the end user, an administrator key would read any file by ID.
        images = [{"role": "user", "content": [{"type": "input_image", "file_id": "file-photo"}]}]
        for component in (
            self.component(["file-1"], user=None, api_base="https://files.example.com/v1"),
            self.component([], input_items=images, user=None, api_base="https://files.example.com/v1"),
        ):
            with (
                self.http(lambda _request: httpx.Response(500)) as client,
                self.assertRaisesRegex(ValueError, "identity"),
            ):
                await component.build_message()
            client.assert_not_called()

    async def test_requires_base_url_before_http(self):
        with self.http(lambda _request: httpx.Response(500)) as client, self.assertRaisesRegex(ValueError, "Base URL"):
            await self.component(["file-1"]).build_message()
        client.assert_not_called()

    async def test_component_is_discoverable(self):
        menu = await abuild_custom_component_list_from_path(str(COMPONENTS_PATH))
        component = menu["responses"]["OpenaiFilesAPI"]
        self.assertEqual(component["display_name"], "OpenaiFilesAPI")
        self.assertEqual(component["outputs"][0]["types"], ["Message"])

    async def test_serialized_graph_receives_context_and_resets_between_requests(self):
        chat = ChatInput(should_store_message=False)
        context = self.component_class(_code=self.code, api_base="https://files.example.com/v1")
        context.set(message=chat.message_response)
        output = ChatOutput(should_store_message=False)
        output.set(input_value=context.build_message)
        payload = Graph(start=chat, end=output).dump()["data"]

        for graph_context in (
            {
                "responses_input": [
                    {
                        "role": "user",
                        "content": [{"type": "input_file", "file_id": "file-1"}],
                    }
                ],
                "responses_safety_identifier": "end-user",
            },
            {
                "responses_input": [
                    {
                        "role": "user",
                        "content": [{"type": "input_image", "image_url": DATA_URL}],
                    }
                ]
            },
            {},
        ):
            with self.subTest(context=graph_context):
                graph = Graph.from_payload(payload, context=graph_context)
                input_text = "" if graph_context else "Question"
                requests = []

                def respond(request):
                    requests.append(request)
                    return httpx.Response(200, text="File content", headers={"Content-Type": "text/markdown"})

                with self.http(respond) as client:
                    result = await graph.arun(inputs=[{"input_value": input_text}], outputs=[output.get_id()])
                message = result[0].outputs[0].results["message"]
                text = message.text
                if graph_context and graph_context["responses_input"][0]["content"][0]["type"] == "input_image":
                    self.assertEqual(message.content_blocks[0].urls, [DATA_URL])
                    client.assert_not_called()
                elif graph_context:
                    self.assertIn("File content", text)
                    self.assertEqual(client.call_count, 1)
                    # files-api scopes files to their owner; an admin key reads as the gateway's end user.
                    self.assertEqual({request.url.params.get("on_behalf_of") for request in requests}, {"end-user"})
                else:
                    self.assertEqual(text, "Question")
                    client.assert_not_called()

    async def test_latest_turn_images_reach_model_without_file_requests(self):
        message = Message(text="Read this", sender="User")
        before = message.model_dump()
        component = self.component([], message, input_items=[
            {
                "role": "user",
                "content": [{"type": "input_image", "image_url": "https://example.com/old.png"}],
            },
            {"role": "assistant", "content": "An old picture"},
            {
                "role": "user",
                "content": [
                    {"type": "input_image", "image_url": DATA_URL, "detail": "high"},
                    {"type": "input_image", "image_url": "https://example.com/new.png"},
                ],
            },
        ])
        with self.http(lambda _request: httpx.Response(500)) as client:
            output = await component.build_message()
        client.assert_not_called()
        self.assertEqual(message.model_dump(), before)
        self.assertEqual(
            output.to_lc_message().content,
            [
                {"type": "text", "text": "Read this"},
                {"type": "image_url", "image_url": {"url": DATA_URL, "detail": "high"}},
                {
                    "type": "image_url",
                    "image_url": {
                        "url": "https://example.com/new.png",
                        "detail": "auto",
                    },
                },
            ],
        )

    async def test_mixed_files_images_and_playground_attachments(self):
        import httpx

        message = Message(text="Compare", sender="User", files=["playground/document.txt"])
        component = self.component(
            [], message, api_base="https://files.example.com/v1", input_items=[
            {
                "role": "user",
                "content": [
                    {"type": "input_file", "file_id": "file-document"},
                    {"type": "input_image", "image_url": DATA_URL},
                ],
            }
        ])
        with self.http(lambda _: httpx.Response(200, text="Document contents", headers={"Content-Type": "text/markdown"})):
            output = await component.build_message()
        self.assertEqual(output.files, message.files)
        self.assertIn("Document contents", output.text)
        with patch.object(
            Message,
            "get_file_content_dicts",
            return_value=[{"type": "text", "text": "Attachment"}],
        ):
            content = output.to_lc_message().content
        self.assertEqual(content[1], {"type": "text", "text": "Attachment"})
        self.assertEqual(content[2]["image_url"]["url"], DATA_URL)

    async def test_stored_chat_input_is_updated_with_images(self):
        message = Message(text="Read this", sender="User", id="message-id")
        component = self.component([], message, input_items=[
            {
                "role": "user",
                "content": [
                    {"type": "input_image", "image_url": DATA_URL},
                ],
            }
        ])
        with patch.object(type(component), "send_message", AsyncMock(side_effect=lambda m: m)) as store:
            output = await component.build_message()
        store.assert_awaited_once()
        self.assertEqual(output.get_id(), "message-id")
        self.assertEqual(output.to_lc_message().content[1]["image_url"]["url"], DATA_URL)


if __name__ == "__main__":
    unittest.main()
