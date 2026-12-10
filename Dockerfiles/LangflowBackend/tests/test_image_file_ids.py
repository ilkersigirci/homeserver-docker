import copy
import os
import unittest
from base64 import b64encode
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch

import httpx
from langchain_core.messages import AIMessage
from openai import APIStatusError

from langflow.schema import OpenAIResponsesRequest
from lfx.custom.eval import eval_custom_component_code
from lfx.schema.openai_responses_compat import client_messages, to_conversation
from lfx.schema.message import Message
from lfx.utils import ssrf_httpx
from test_client_tools import CALL, OUTPUT


COMPONENTS = Path(os.environ["LANGFLOW_COMPONENTS_PATH"])
IMAGE = {"type": "input_image", "file_id": "file-photo", "detail": "high"}
PNG = b"\x89PNG\r\n\x1a\nimage-fixture"
URL = "data:image/png;base64," + b64encode(PNG).decode("ascii")


class ImageFileIDTests(unittest.IsolatedAsyncioTestCase):
    @classmethod
    def setUpClass(cls):
        cls.code = (COMPONENTS / "responses/openai_files_api.py").read_text()
        cls.component_class = eval_custom_component_code(cls.code)

    def component(self, items, replays=True, **kwargs):
        component = self.component_class(
            _code=self.code,
            message=Message(text="Question", sender="User"),
            api_base="https://files.example.com/v1",
            api_key="test-token",
            **kwargs,
        )
        context = {
            "responses_input": items,
            "responses_safety_identifier": "end-user",
            "responses_replays_input": replays,
        }
        component.set_vertex(SimpleNamespace(graph=SimpleNamespace(context=context)))
        return component

    def metadata(self, **kwargs):
        return {
            "id": "file-photo", "object": "file", "filename": "photo.png", "bytes": len(PNG),
            "created_at": 0, "purpose": "user_data", "status": "processed", **kwargs,
        }

    async def run_component(self, component, handler):
        with patch.object(
            ssrf_httpx,
            "ssrf_protected_httpx_client_kwargs_for_url",
            side_effect=lambda _url: ({}, {"transport": httpx.MockTransport(handler)}),
        ):
            return await component.build_message()

    async def test_resolves_once_and_preserves_detail_history_and_tool_results(self):
        items = [
            {"role": "user", "content": [IMAGE]},
            {"role": "assistant", "content": "An image"},
            {"role": "user", "content": [{"type": "input_text", "text": "Compare"}, {**IMAGE, "detail": "low"}]},
            CALL,
            {**OUTPUT, "output": [{"type": "input_text", "text": "Result"}, IMAGE]},
        ]
        original = copy.deepcopy(items)
        # The route validates the full transcript before the component can fetch bytes.
        self.assertEqual(to_conversation(OpenAIResponsesRequest(model="test", input=items))[2], "Compare")
        requests = []

        def respond(request):
            requests.append(request)
            if request.url.path.endswith("/content"):
                # The original upload, read as the gateway's end user: no format, no parser.
                self.assertEqual(dict(request.url.params), {"on_behalf_of": "end-user"})
                return httpx.Response(200, content=PNG, headers={"Content-Type": "image/png"})
            return httpx.Response(200, json=self.metadata())

        component = self.component(items)
        output = await self.run_component(component, respond)
        self.assertEqual(len(requests), 2)
        self.assertTrue(all(r.headers["Authorization"] == "Bearer test-token" for r in requests))
        self.assertEqual(items, original)
        self.assertEqual(component.ctx["responses_input"], original)
        self.assertEqual(output.to_lc_message().content[1]["image_url"], {"url": URL, "detail": "low"})
        # Exercise the real model component's use of the run-local resolver map.
        code = (COMPONENTS / "responses/client_tools_model.py").read_text()
        model = Mock()
        model.with_config.return_value = model
        model.ainvoke = AsyncMock(return_value=AIMessage(content="Done"))
        caller = eval_custom_component_code(code)(_code=code, model=model, input_value=output)
        caller.set_vertex(SimpleNamespace(graph=SimpleNamespace(context=component.ctx)))
        await caller.respond()
        messages = model.ainvoke.call_args.args[0]
        human = [m for m in messages if m.type == "human"]
        self.assertEqual(human[0].content, [{"type": "image_url", "image_url": {"url": URL, "detail": "high"}}])
        self.assertEqual(human[1].content[1]["image_url"], {"url": URL, "detail": "low"})
        self.assertEqual(messages[-1].content[1]["image_url"], {"url": URL, "detail": "high"})

    async def test_flows_answering_the_latest_turn_download_only_its_images(self):
        # Earlier turns come from stored history, which keeps no image file IDs.
        items = [
            {"role": "user", "content": [{**IMAGE, "file_id": "file-old"}]},
            {"role": "assistant", "content": "An image"},
            {"role": "user", "content": [{"type": "input_text", "text": "And this?"}, IMAGE]},
        ]
        requests = []

        def respond(request):
            requests.append(request)
            if request.url.path.endswith("/content"):
                return httpx.Response(200, content=PNG, headers={"Content-Type": "image/png"})
            return httpx.Response(200, json=self.metadata())

        output = await self.run_component(self.component(items, replays=False), respond)
        self.assertEqual({request.url.path.split("/")[3] for request in requests}, {"file-photo"})
        self.assertEqual(output.to_lc_message().content[1]["image_url"]["url"], URL)

    async def test_history_image_does_not_move_to_current_user_turn(self):
        items = [
            {"role": "user", "content": [IMAGE]},
            {"role": "assistant", "content": "An image"},
            {"role": "user", "content": "What color?"},
        ]
        component = self.component(items)
        output = await self.run_component(
            component,
            lambda r: httpx.Response(200, content=PNG, headers={"Content-Type": "application/octet-stream"})
            if r.url.path.endswith("/content") else httpx.Response(200, json=self.metadata()),
        )
        self.assertEqual(output.to_lc_message().content, "Question")
        messages = client_messages(items, enriched=output, image_urls=component.ctx["responses_image_urls"])
        self.assertEqual(messages[0].content[0]["image_url"]["url"], URL)
        self.assertEqual(messages[-1].content, "Question")

    async def test_download_errors_and_wrong_media_fail_before_model(self):
        responses = [
            httpx.Response(403, json={"error": "forbidden"}),
            httpx.Response(404, json={"error": "missing"}),
            httpx.Response(302, headers={"Location": "https://another.example.com/image"}),
            httpx.Response(200, text="OCR is not an image", headers={"Content-Type": "text/markdown"}),
            httpx.Response(200, content=b"<svg/>", headers={"Content-Type": "image/svg+xml"}),
            httpx.Response(200, content=b"", headers={"Content-Type": "image/png"}),
        ]
        for response in responses:
            with self.subTest(status=response.status_code, mime=response.headers.get("content-type")):
                component = self.component([{"role": "user", "content": [IMAGE]}])
                with self.assertRaises((ValueError, APIStatusError)):
                    await self.run_component(
                        component,
                        lambda r: response if r.url.path.endswith("/content")
                        else httpx.Response(200, json=self.metadata()),
                    )
                self.assertNotIn("responses_image_urls", component.ctx)

    async def test_byte_limit_checks_metadata_and_stream_and_combined_images(self):
        cases = [
            (len(PNG), [IMAGE], 0),
            (len(PNG), [IMAGE], 1),
            (0, [IMAGE], 1),
            (0, [IMAGE, {**IMAGE, "file_id": "file-other"}], len(PNG)),
        ]
        for size, images, limit in cases:
            with self.subTest(size=size, limit=limit, images=len(images)):
                component = self.component([{"role": "user", "content": images}], max_image_bytes=limit)
                with self.assertRaisesRegex(ValueError, "Maximum Image Bytes"):
                    await self.run_component(
                        component,
                        lambda r: httpx.Response(200, content=PNG, headers={"Content-Type": "image/png"})
                        if r.url.path.endswith("/content") else httpx.Response(200, json=self.metadata(bytes=size)),
                    )
                self.assertNotIn("responses_image_urls", component.ctx)


if __name__ == "__main__":
    unittest.main()
