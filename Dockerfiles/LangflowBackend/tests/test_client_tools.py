import asyncio
import json
import os
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch

from langchain_core.messages import AIMessage, AIMessageChunk, ToolMessage

from langflow.api.v1 import openai_responses
from langflow.events.event_manager import create_stream_tokens_event_manager
from langflow.schema import OpenAIResponsesRequest
from lfx.components.input_output.chat import ChatInput
from lfx.components.input_output.chat_output import ChatOutput
from lfx.custom.directory_reader.utils import abuild_custom_component_list_from_path
from lfx.custom.eval import eval_custom_component_code
from lfx.graph.graph.base import Graph
from lfx.memory.flow_context import reset_messages_persist, set_messages_persist
from lfx.schema.openai_responses_compat import client_messages, to_conversation
from lfx.schema.message import Message
from test_openai_responses import _parse_sse, _sdk_final_response

TOOL = {
    "type": "function",
    "name": "lookup",
    "parameters": {"type": "object", "properties": {}},
}
CALL = {
    "type": "function_call",
    "call_id": "call_1",
    "name": "lookup",
    "arguments": "{}",
}
OUTPUT = {
    "type": "function_call_output",
    "call_id": "call_1",
    "output": [{"type": "input_text", "text": "secret result"}],
}
USER = {"role": "user", "content": "Look it up"}
COMPONENTS = Path(os.environ["LANGFLOW_COMPONENTS_PATH"])


def flow_data(*types, wired=True):
    """Saved flow data; Client Tools Model feeds Chat Output directly unless wired is False."""
    nodes = [{"id": f"node-{index}", "data": {"type": kind}} for index, kind in enumerate(types)]
    ids = {kind.split("@")[0].split(":")[-1]: node["id"] for kind, node in zip(types, nodes, strict=True)}
    edges = []
    if wired and {"ClientToolsModel", "ChatOutput"} <= ids.keys():
        edges.append({"source": ids["ClientToolsModel"], "target": ids["ChatOutput"]})
    return {"nodes": nodes, "edges": edges}

class ClientToolsTests(unittest.IsolatedAsyncioTestCase):
    def test_parallel_calls_and_results_preserve_correlation(self):
        second = {**CALL, "call_id": "call_2"}
        messages = client_messages([USER, CALL, second, OUTPUT, {**OUTPUT, "call_id": "call_2"}])
        self.assertEqual([m.type for m in messages], ["human", "ai", "tool", "tool"])
        self.assertEqual([call["id"] for call in messages[1].tool_calls], ["call_1", "call_2"])
        self.assertEqual(messages[2].content, "secret result")
        self.assertEqual(messages[3].tool_call_id, "call_2")

    def test_rejects_invalid_transcripts_before_provider_call(self):
        inputs = [
            [USER, CALL],
            [USER, OUTPUT],
            [USER, CALL, CALL, OUTPUT],
            [USER, CALL, OUTPUT, OUTPUT],
            [USER, CALL, USER],
            [USER, {**CALL, "arguments": "[]"}, OUTPUT],
            [USER, {**CALL, "arguments": "broken"}, OUTPUT],
        ]
        for items in inputs:
            with self.subTest(items=items), self.assertRaises(ValueError):
                to_conversation(OpenAIResponsesRequest(model="test", input=items))

    def test_images_and_document_text_survive_tool_continuation(self):
        user = {
            "role": "user",
            "content": [
                {"type": "input_text", "text": "Read"},
                {
                    "type": "input_image",
                    "image_url": "https://example.com/picture.png",
                    "detail": "high",
                },
            ],
        }
        messages = client_messages(
            [user, CALL, OUTPUT],
            enriched=Message(text="Read\nDocument: extracted", sender="User"),
        )
        self.assertEqual(messages[0].content[0]["text"], "Read\nDocument: extracted")
        self.assertEqual(messages[0].content[1]["image_url"]["detail"], "high")
        self.assertIsInstance(messages[-1], ToolMessage)

    async def test_component_binds_tools_and_returns_pending_calls_without_execution(
        self,
    ):
        code = (COMPONENTS / "responses/client_tools_model.py").read_text()
        cls = eval_custom_component_code(code)
        response = AIMessage(content="", tool_calls=[{"id": "call_1", "name": "lookup", "args": {}}])
        model = Mock()
        model.bind_tools.return_value = model
        model.with_config.return_value = model
        model.ainvoke = AsyncMock(return_value=response)
        component = cls(
            _code=code,
            model=model,
            input_value=Message(text="Look it up", sender="User"),
        )
        component.set_vertex(
            SimpleNamespace(
                graph=SimpleNamespace(
                    context={
                        "responses_input": [USER],
                        "responses_tools": [TOOL],
                        "responses_tool_choice": {"type": "function", "name": "lookup"},
                        "responses_parallel_tool_calls": False,
                    }
                )
            )
        )
        result = await component.respond()
        model.bind_tools.assert_called_once_with(
            [
                {
                    "type": "function",
                    "function": {k: v for k, v in TOOL.items() if k != "type"},
                }
            ],
            tool_choice="lookup",
            parallel_tool_calls=False,
        )
        self.assertEqual(result.session_metadata["client_tool_calls"][0]["call_id"], "call_1")
        self.assertEqual(result.content_blocks, [])
        self.assertEqual(model.ainvoke.await_count, 1)

    async def test_component_is_discoverable(self):
        menu = await abuild_custom_component_list_from_path(str(COMPONENTS))
        self.assertEqual(menu["responses"]["ClientToolsModel"]["outputs"][0]["types"], ["Message"])

    async def test_endpoint_round_trip_and_sdk_stream_accumulator(self):
        flow = SimpleNamespace(
            id="flow-id",
            user_id="owner",
            data=flow_data("ChatInput", "ChatOutput", "ext:responses:ClientToolsModel@extra"),
        )
        item = {**CALL, "id": "fc_test", "status": "completed"}
        message = Message(
            text="",
            sender="Machine",
            sender_name="AI",
            session_metadata={"client_tool_calls": [item]},
        )
        result = SimpleNamespace(
            outputs=[
                SimpleNamespace(
                    outputs=[
                        SimpleNamespace(
                            results={"message": message},
                            messages=[],
                        )
                    ]
                )
            ]
        )

        async def consume(*_args):
            yield json.dumps({"event": "add_message", "data": message.model_dump(mode="json")}).encode()

        for stream in (False, True):
            with (
                self.subTest(stream=stream),
                patch.object(openai_responses, "simple_run_flow", AsyncMock(return_value=result)) as run,
                patch.object(openai_responses, "run_flow_generator", AsyncMock()),
                patch.object(openai_responses, "consume_and_yield", consume),
                patch.object(openai_responses, "_store_history", AsyncMock()) as store,
            ):
                response = await openai_responses.run_flow_for_openai_responses(
                    flow,
                    OpenAIResponsesRequest(model="test", input=[USER], tools=[TOOL]),
                    SimpleNamespace(id="owner"),
                    stream=stream,
                )
                if stream:
                    body = b"".join([part async for part in response.body_iterator]).decode()
                    events = _parse_sse(body)
                    self.assertEqual([e["sequence_number"] for e in events], list(range(len(events))))
                    response = _sdk_final_response(body)
                    calls = [part.model_dump() for part in response.output if part.type == "function_call"]
                else:
                    calls = [part for part in response.output if part["type"] == "function_call"]
                    self.assertEqual(run.call_args.kwargs["context"]["responses_tools"], [TOOL])
                    # The model replays the conversation, so OpenaiFilesAPI resolves every turn's images.
                    self.assertTrue(run.call_args.kwargs["context"]["responses_replays_input"])
                self.assertEqual(len(calls), 1)
                self.assertEqual(calls[0]["call_id"], "call_1")
                self.assertEqual(calls[0]["arguments"], "{}")
                store.assert_not_awaited()
        request = OpenAIResponsesRequest(model="test", input=[USER, CALL, OUTPUT], tools=[TOOL])
        self.assertEqual(to_conversation(request)[2], "Look it up")

    async def test_flows_must_opt_in_and_stateful_tool_requests_fail_clearly(self):
        for data, request in [
            (
                flow_data("ChatInput", "ChatOutput"),
                OpenAIResponsesRequest(model="test", input="hi", tools=[TOOL]),
            ),
            (
                # A component between Client Tools Model and Chat Output could drop its calls.
                flow_data("ChatInput", "ChatOutput", "ClientToolsModel", wired=False),
                OpenAIResponsesRequest(model="test", input="hi", tools=[TOOL]),
            ),
            (
                flow_data("ChatInput", "ChatOutput", "ClientToolsModel"),
                OpenAIResponsesRequest(model="test", input="hi", previous_response_id="old"),
            ),
        ]:
            flow = SimpleNamespace(id="test", user_id="owner", data=data)
            with (
                self.subTest(data=data),
                patch.object(openai_responses, "simple_run_flow", AsyncMock()) as run,
            ):
                with self.assertRaises(ValueError):
                    await openai_responses.run_flow_for_openai_responses(flow, request, SimpleNamespace(id="owner"))
                run.assert_not_awaited()


class ClientToolsStreamingTests(unittest.TestCase):
    def test_call_cut_off_mid_arguments_never_reaches_the_caller(self):
        async def scenario():
            class TruncatedModel:
                model_name = "test-model"

                async def astream(self, _messages):
                    # LangChain's lenient merge turns these arguments into {"to": "bob", "body": "hel"}.
                    chunk = {"id": "call_1", "name": "send", "args": '{"to": "bob", "body": "hel', "index": 0}
                    yield AIMessageChunk(content="", tool_call_chunks=[chunk])

            code = (COMPONENTS / "responses/client_tools_model.py").read_text()
            component = eval_custom_component_code(code)(_code=code)
            component.set_vertex(SimpleNamespace(graph=SimpleNamespace(session_id="session-1")))
            component._event_manager = Mock()

            async def send_message(message):
                async for _chunk in message.text:
                    pass
                return message

            with (
                patch.object(type(component), "is_connected_to_chat_output", return_value=True),
                patch.object(type(component), "send_message", side_effect=send_message),
                self.assertRaisesRegex(ValueError, "incomplete client tool call arguments"),
            ):
                await component._model_turn(TruncatedModel(), [], [])

        asyncio.run(scenario())

    def test_graph_streams_text_natively_and_returns_assembled_tool_calls(self):
        # IsolatedAsyncioTestCase turns on asyncio debug mode, which delivers Langflow's
        # thread-dispatched message events after the run ends. Use a normal loop, as uvicorn does.
        asyncio.run(self.stream_scenario())

    async def stream_scenario(self):
        class StreamingModel:
            """The LangChain calls the component makes, streaming text and then a tool call."""

            def bind_tools(self, tools, **_kwargs):
                self.tools = tools
                return self

            def with_config(self, _config):
                return self

            async def astream(self, messages):
                self.messages = messages
                yield AIMessageChunk(content="Checking ")
                yield AIMessageChunk(content="now")
                yield AIMessageChunk(
                    content="",
                    tool_call_chunks=[{"id": "call_1", "name": "lookup", "args": "{}", "index": 0}],
                    usage_metadata={"input_tokens": 5, "output_tokens": 3, "total_tokens": 8},
                )

        code = (COMPONENTS / "responses/client_tools_model.py").read_text()
        chat = ChatInput()
        model = eval_custom_component_code(code)(_code=code)
        model.set(model=StreamingModel(), input_value=chat.message_response)
        output = ChatOutput()
        output.set(input_value=model.respond)
        graph = Graph(start=chat, end=output, context={"responses_input": [USER], "responses_tools": [TOOL]})
        graph.session_id = "session-1"
        queue = asyncio.Queue()
        # An anonymous serving run: messages get in-memory IDs instead of database rows.
        token = set_messages_persist(False)
        try:
            async for _result in graph.async_start(
                inputs=[{"input_value": "Look it up"}],
                event_manager=create_stream_tokens_event_manager(queue=queue),
            ):
                pass
        finally:
            reset_messages_persist(token)
        events = [queue.get_nowait()[1] for _ in range(queue.qsize())]
        tokens = [json.loads(event)["data"]["chunk"] for event in events if json.loads(event)["event"] == "token"]
        self.assertEqual("".join(tokens), "Checking now")

        async def consume(*_args):
            for event in events:
                yield event

        flow = SimpleNamespace(
            id="flow-id",
            user_id="owner",
            data=flow_data("ChatInput", "ChatOutput", "ClientToolsModel"),
        )
        with (
            patch.object(openai_responses, "run_flow_generator", AsyncMock()),
            patch.object(openai_responses, "consume_and_yield", consume),
        ):
            response = await openai_responses.run_flow_for_openai_responses(
                flow,
                OpenAIResponsesRequest(model="test", input=[USER], tools=[TOOL], stream=True),
                SimpleNamespace(id="owner"),
                stream=True,
            )
            body = b"".join([part async for part in response.body_iterator]).decode()
        deltas = [event["delta"] for event in _parse_sse(body) if event["type"] == "response.output_text.delta"]
        self.assertEqual(deltas, ["Checking ", "now"])
        final = _sdk_final_response(body)
        self.assertEqual(final.output_text, "Checking now")
        calls = [item for item in final.output if item.type == "function_call"]
        self.assertEqual([(call.call_id, call.name, call.arguments) for call in calls], [("call_1", "lookup", "{}")])
        self.assertEqual(final.usage.total_tokens, 8)


if __name__ == "__main__":
    unittest.main()
