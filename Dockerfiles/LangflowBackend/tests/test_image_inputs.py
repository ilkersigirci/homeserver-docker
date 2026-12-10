import unittest
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

from langflow.api.v1 import openai_responses
from langflow.schema import OpenAIResponsesRequest
from lfx.schema.message import Message
from lfx.schema.openai_responses_compat import input_image_blocks, to_conversation


DATA_URL = "data:image/png;base64,aW1hZ2U="


class ImageInputTests(unittest.IsolatedAsyncioTestCase):
    def test_images_preserve_urls_and_detail_without_becoming_text(self):
        for url in ("https://example.com/photo.png", DATA_URL):
            for detail in ("auto", "low", "high"):
                with self.subTest(url=url, detail=detail):
                    content = [{"type": "input_image", "image_url": url, "detail": detail}]
                    request = OpenAIResponsesRequest(model="simpleflow", input=[{"role": "user", "content": content}])
                    self.assertEqual(to_conversation(request)[2], "")
                    message = Message(
                        text="Read this",
                        sender="User",
                        content_blocks=input_image_blocks(content),
                    )
                    # Stored native history must survive serialization and retain the image.
                    restored = Message.model_validate(message.model_dump())
                    self.assertEqual(
                        restored.to_lc_message().content,
                        [
                            {"type": "text", "text": "Read this"},
                            {
                                "type": "image_url",
                                "image_url": {"url": url, "detail": detail},
                            },
                        ],
                    )

    def test_rejects_malformed_images(self):
        parts = [
            {},
            {"image_url": None},
            {"image_url": ""},
            {"image_url": " "},
            {"image_url": 42},
            {"image_url": {"url": DATA_URL}},
            {"file_id": ""},
            {"file_id": " "},
            {"file_id": 42},
            {"file_id": "."},
            {"file_id": ".."},
            {"file_id": "file-image", "detail": "invalid"},
            {"image_url": DATA_URL, "file_id": "file-image"},
            {"image_url": "file:///etc/passwd"},
            {"image_url": "/etc/passwd"},
            {"image_url": "https://"},
            {"image_url": "data:text/plain;base64,aGk="},
            {"image_url": "data:image/png;base64,"},
            {"image_url": DATA_URL, "detail": "wrong"},
            {"image_url": DATA_URL, "detail": []},
        ]
        for part in parts:
            with self.subTest(part=part), self.assertRaises(ValueError):
                to_conversation(OpenAIResponsesRequest(
                    model="simpleflow",
                    input=[
                        {
                            "role": "user",
                            "content": [{"type": "input_image", **part}],
                        }
                    ],
                ))

    def test_rejects_images_in_non_user_roles(self):
        for role in ("system", "developer", "assistant"):
            with (
                self.subTest(role=role),
                self.assertRaisesRegex(ValueError, "only supported in user"),
            ):
                to_conversation(OpenAIResponsesRequest(
                    model="simpleflow",
                    input=[
                        {
                            "role": role,
                            "content": [{"type": "input_image", "image_url": DATA_URL}],
                        },
                        {"role": "user", "content": "Read this"},
                    ],
                ))

    def test_file_id_images_validate_before_io_but_require_resolution_for_models(self):
        from lfx.schema.openai_responses_compat import client_messages

        content = [{"type": "input_image", "file_id": "file-picture", "detail": "high"}]
        items = [{"role": "user", "content": content}]
        self.assertEqual(to_conversation(OpenAIResponsesRequest(model="test", input=items))[2], "")
        with self.assertRaisesRegex(ValueError, "Resolve image file IDs"):
            client_messages(items)
        message = client_messages(items, image_urls={"file-picture": DATA_URL})[0]
        # Some providers reject an empty text part, so an image-only turn has none.
        self.assertEqual(message.content, [{"type": "image_url", "image_url": {"url": DATA_URL, "detail": "high"}}])
        for role in ("assistant", "system", "developer"):
            with self.subTest(role=role), self.assertRaisesRegex(ValueError, "only supported in user"):
                to_conversation(OpenAIResponsesRequest(
                    model="test", input=[{"role": role, "content": content}, {"role": "user", "content": "Read"}]
                ))

    async def test_image_only_history_is_stored_on_its_own_turn(self):
        items = [
            {"role": "system", "content": "Be helpful"},
            {
                "role": "user",
                "content": [{"type": "input_image", "image_url": DATA_URL}],
            },
            {"role": "assistant", "content": "A picture"},
            {"role": "user", "content": "What color?"},
        ]
        request = OpenAIResponsesRequest(model="simpleflow", input=items)
        with patch.object(openai_responses, "aadd_messages", AsyncMock()) as store:
            await openai_responses._store_history(
                to_conversation(request)[1],
                flow=SimpleNamespace(id="flow"),
                api_key_user=SimpleNamespace(id="user"),
                session_id="session",
                http_request=None,
                replace=False,
                input_items=items,
            )
        messages = store.call_args.args[0]
        self.assertEqual(len(messages), 2)
        self.assertEqual(messages[0].to_lc_message().content[0]["image_url"]["url"], DATA_URL)
        self.assertEqual(messages[1].to_lc_message().content, "A picture")

    async def test_earlier_image_file_ids_are_left_out_of_stored_history(self):
        items = [
            {
                "role": "user",
                "content": [{"type": "input_text", "text": "See this"}, {"type": "input_image", "file_id": "file-old"}],
            },
            {"role": "assistant", "content": "A cat"},
            {"role": "user", "content": "What color?"},
        ]
        request = OpenAIResponsesRequest(model="simpleflow", input=items)
        with patch.object(openai_responses, "aadd_messages", AsyncMock()) as store:
            await openai_responses._store_history(
                to_conversation(request)[1],
                flow=SimpleNamespace(id="flow"),
                api_key_user=SimpleNamespace(id="user"),
                session_id="session",
                http_request=None,
                replace=False,
                input_items=items,
            )
        # A file ID is resolved only for its own run, so history keeps the turn's text.
        stored = [message.to_lc_message().content for message in store.call_args.args[0]]
        self.assertEqual(stored, ["See this", "A cat"])


if __name__ == "__main__":
    unittest.main()
