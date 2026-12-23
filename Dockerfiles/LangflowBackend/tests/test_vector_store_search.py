import json
import os
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from openai import NotFoundError
from pydantic import SecretStr

from lfx.custom.directory_reader.utils import abuild_custom_component_list_from_path
from lfx.custom.eval import eval_custom_component_code
from lfx.schema.message import Message
from lfx.utils import ssrf_httpx


class VectorStoreSearchTests(unittest.IsolatedAsyncioTestCase):
    def component(self, user="member", store="vs_eng"):
        code = (Path(os.environ["LANGFLOW_COMPONENTS_PATH"]) / "responses/vector_store_search.py").read_text()
        component = eval_custom_component_code(code)(
            _code=code,
            api_base="https://gateway.example.com/v1",
            api_key=SecretStr("synthetic-service-key"),
            message=Message(text="Opening hours?", sender="User"),
            store_id=store,
            limit=3,
        )
        context = {"responses_safety_identifier": user}
        component.set_vertex(SimpleNamespace(graph=SimpleNamespace(context=context)))
        return component

    async def test_discovered_by_langflow(self):
        menu = await abuild_custom_component_list_from_path(os.environ["LANGFLOW_COMPONENTS_PATH"])
        self.assertEqual(menu["responses"]["VectorStoreSearch"]["display_name"], "Vector Store Search")

    async def test_missing_subject_or_bad_store_sends_nothing(self):
        for component in [self.component(None), self.component(store="vs_x/files"), self.component(" ")]:
            with patch.object(ssrf_httpx, "ssrf_protected_httpx_client_kwargs_for_url") as factory:
                with self.assertRaises(ValueError):
                    await component.retrieve()
                factory.assert_not_called()

    async def test_gateway_decides_and_the_original_message_stays_unmodified(self):
        # Langflow's pinned SDK transport supplies its own request and response types.
        transport = ssrf_httpx.httpx
        question = "Opening hours?" * 700

        def handle(request):
            self.assertEqual(request.url.path, "/v1/vector_stores/vs_eng/search")
            self.assertEqual(request.headers["authorization"], "Bearer synthetic-service-key")
            self.assertEqual(json.loads(request.content), {"query": question[:8192], "max_num_results": 3})
            if request.url.params["on_behalf_of"] != "member":
                return transport.Response(404)
            return transport.Response(
                200,
                json={
                    "object": "vector_store.search_results.page",
                    "has_more": False,
                    "next_page": None,
                    "data": [
                        {
                            "file_id": "file-1",
                            "filename": "guide.md",
                            "score": 0.9,
                            "content": [{"type": "text", "text": "Open Tuesdays."}],
                        }
                    ],
                },
            )

        with patch.object(
            ssrf_httpx,
            "ssrf_protected_httpx_client_kwargs_for_url",
            return_value=({}, {"transport": transport.MockTransport(handle)}),
        ):
            component = self.component()
            component.message.text = question
            message = await component.retrieve()
            self.assertEqual(component.message.text, question)
            self.assertIn(question, message.text)
            self.assertIn("guide.md", message.text)
            self.assertIn("Open Tuesdays.", message.text)
            outsider = self.component("outsider")
            outsider.message.text = question
            with self.assertRaises(NotFoundError):
                await outsider.retrieve()
