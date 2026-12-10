"""Adversarial boundary tests for the supported Responses contract."""

import asyncio
import json
import os
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch

import httpx
from fastapi import FastAPI
from langchain_core.messages import AIMessage
from openai.types.responses import (
    ResponseCompletedEvent,
    ResponseFunctionCallArgumentsDoneEvent,
    ResponseOutputItemAddedEvent,
)

from langflow.api.v1 import openai_responses as route
from langflow.schema import OpenAIResponsesRequest
from lfx.custom.eval import eval_custom_component_code
from lfx.schema.openai_responses_compat import chat_tools, client_messages, to_conversation
from lfx.schema.message import Message
from test_client_tools import CALL, OUTPUT, TOOL, USER, flow_data
from test_openai_responses import _parse_sse, _sdk_final_response

FLOW = SimpleNamespace(
    id="flow",
    user_id="owner",
    data=flow_data("ChatInput", "ChatOutput", "ClientToolsModel"),
)
OWNER = SimpleNamespace(id="owner")


class ResponsesContractTests(unittest.IsolatedAsyncioTestCase):
    def component(self, response, context):
        code = (Path(os.environ["LANGFLOW_COMPONENTS_PATH"]) / "responses/client_tools_model.py").read_text()
        model = Mock()
        model.bind_tools.return_value = model
        model.bind.return_value = model
        model.with_config.return_value = model
        model.ainvoke = AsyncMock(return_value=response)
        component = eval_custom_component_code(code)(
            _code=code, model=model, input_value=Message(text="Look it up", sender="User")
        )
        component.set_vertex(
            SimpleNamespace(
                graph=SimpleNamespace(
                    context={
                        "responses_input": [USER],
                        "responses_tools": [TOOL],
                        **context,
                    }
                )
            )
        )
        component._send_message_event = AsyncMock()
        return component, model

    async def test_model_cannot_violate_tool_constraints_or_emit_invalid_arguments(self):
        call = {"id": "one", "name": "lookup", "args": {}}
        for calls, context in [
            ([call], {"responses_tool_choice": "none"}),
            ([], {"responses_tool_choice": "required"}),
            ([{**call, "name": "unknown"}], {}),
            ([call, {**call, "id": "two"}], {"responses_parallel_tool_calls": False}),
            ([call, call], {}),
            ([call, {**call, "id": "two"}], {"responses_tool_choice": {"type": "function", "name": "lookup"}}),
            ([{**call, "args": {"value": float("nan")}}], {}),
        ]:
            with self.subTest(calls=calls, context=context):
                component, _ = self.component(AIMessage(content="", tool_calls=calls), context)
                with self.assertRaises(ValueError):
                    await component.respond()
                component._send_message_event.assert_not_awaited()

    async def test_generation_parameters_use_langchain_binding(self):
        options = {"temperature": 0.2, "top_p": 0.8, "max_tokens": 256}
        component, model = self.component(AIMessage(content="Answer"), {"responses_model_options": options})
        message = await component.respond()
        model.bind.assert_called_once_with(**options)
        self.assertEqual(message.text, "Answer")

    async def test_usage_survives_component_and_json_and_sse(self):
        ai_message = AIMessage(
            content="Answer",
            usage_metadata={
                "input_tokens": 20,
                "output_tokens": 10,
                "total_tokens": 30,
                "input_token_details": {"cache_read": 12, "cache_creation": 3},
                "output_token_details": {"reasoning": 7},
            },
        )
        component, _ = self.component(ai_message, {})
        message = await component.respond()
        self.assertEqual(message.properties.usage.total_tokens, 30)
        # Chat Output totals every model component's _token_usage, as with native model components.
        self.assertIs(component._token_usage, message.properties.usage)
        result = SimpleNamespace(
            outputs=[SimpleNamespace(outputs=[SimpleNamespace(results={"message": message}, messages=[])])]
        )

        async def consume(*_args):
            yield json.dumps({"event": "add_message", "data": message.model_dump(mode="json")}).encode()

        for stream in (False, True):
            with (
                patch.object(route, "simple_run_flow", AsyncMock(return_value=result)),
                patch.object(route, "run_flow_generator", AsyncMock()),
                patch.object(route, "consume_and_yield", consume),
            ):
                response = await route.run_flow_for_openai_responses(
                    FLOW, OpenAIResponsesRequest(model="flow", input="Hi"), OWNER, stream=stream
                )
                if stream:
                    body = b"".join([chunk async for chunk in response.body_iterator]).decode()
                    completed = _parse_sse(body)[-1]
                    ResponseCompletedEvent.model_validate(completed)
                    usage = completed["response"]["usage"]
                else:
                    usage = response.usage
                self.assertEqual((usage["input_tokens"], usage["output_tokens"], usage["total_tokens"]), (20, 10, 30))
                # Langflow's Usage keeps totals only; the wire schema still requires the breakdowns.
                self.assertEqual(usage["input_tokens_details"], {"cached_tokens": 0, "cache_write_tokens": 0})
                self.assertEqual(usage["output_tokens_details"], {"reasoning_tokens": 0})

    def test_sdk_tool_validation_and_strict_flag(self):
        strict = {**TOOL, "strict": True}
        self.assertIs(chat_tools([strict])[0]["function"]["strict"], True)
        self.assertNotIn("strict", TOOL)
        for tool in [
            {**TOOL, "parameters": "broken"},
            {**TOOL, "strict": "yes"},
            {**TOOL, "defer_loading": True},
            {**TOOL, "allowed_callers": ["programmatic"]},
        ]:
            with self.subTest(tool=tool), self.assertRaises(ValueError):
                chat_tools([tool])

    def test_invalid_input_shapes_and_lossy_tool_outputs_fail(self):
        for items in [
            [{**USER, "type": []}],
            [{**USER, "type": "item_reference"}],
            [{**USER, "role": []}],
            [{"role": "assistant", "content": [{"type": "input_file", "file_id": "file-1"}]}, USER],
            [USER, {**CALL, "arguments": '{"x": NaN}'}, OUTPUT],
            [USER, {**CALL, "status": "incomplete"}, OUTPUT],
            [USER, CALL, {**OUTPUT, "call_id": []}],
            [USER, CALL, {**OUTPUT, "output": [{"type": "input_file", "file_id": "file-1"}]}],
            [{**USER, "content": [{"type": []}]}],
        ]:
            with self.subTest(items=items), self.assertRaises(ValueError):
                to_conversation(OpenAIResponsesRequest(model="flow", input=items))
        failed = client_messages([USER, CALL, {**OUTPUT, "status": "failed"}])[-1]
        self.assertEqual(failed.status, "error")
        self.assertEqual(failed.tool_call_id, CALL["call_id"])

    async def test_unsupported_requests_fail_before_any_flow_execution(self):
        app = FastAPI()
        app.include_router(route.router, prefix="/api/v1")
        app.dependency_overrides[route.openai_api_key_security] = lambda: OWNER
        app.dependency_overrides[route.get_telemetry_service] = lambda: SimpleNamespace(log_package_run=Mock())
        with (
            patch.object(route, "get_flow_by_id_or_endpoint_name", AsyncMock(return_value=FLOW)),
            patch.object(route, "ensure_flow_permission", AsyncMock()),
            patch.object(route, "resolve_serving_scope", return_value=None),
            patch.object(route, "simple_run_flow", AsyncMock()) as run,
            patch.object(route, "run_flow_generator", AsyncMock()) as stream_run,
            patch.object(route.logger, "aerror", AsyncMock()),
        ):
            async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
                for stream in (False, True):
                    for extra in [
                        {"background": True},
                        {"store": True},
                        {"reasoning": {"effort": "high"}},
                        {"text": {"format": {"type": "json_object"}}},
                        {"unsupported": True},
                    ]:
                        response = await client.post(
                            "/api/v1/responses", json={"model": "flow", "input": "Hi", "stream": stream, **extra}
                        )
                        self.assertEqual(response.status_code, 400, response.text)
                        self.assertEqual(response.json()["error"]["code"], "invalid_flow_request")
            run.assert_not_awaited()
            stream_run.assert_not_awaited()

    async def test_missing_flow_and_execution_failure_use_http_errors(self):
        app = FastAPI()
        app.include_router(route.router, prefix="/api/v1")
        app.dependency_overrides[route.openai_api_key_security] = lambda: OWNER
        app.dependency_overrides[route.get_telemetry_service] = lambda: SimpleNamespace(log_package_run=Mock())
        with (
            patch.object(route, "get_flow_by_id_or_endpoint_name", AsyncMock(return_value=None)) as lookup,
            patch.object(route, "ensure_flow_permission", AsyncMock()),
            patch.object(route, "resolve_serving_scope", return_value=None),
            patch.object(route, "run_flow_for_openai_responses", AsyncMock(side_effect=RuntimeError("failed"))),
            patch.object(route.logger, "aexception", AsyncMock()),
        ):
            async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
                response = await client.post("/api/v1/responses", json={"model": "missing", "input": "Hi"})
                self.assertEqual(response.status_code, 404)
                lookup.return_value = FLOW
                response = await client.post("/api/v1/responses", json={"model": "flow", "input": "Hi"})
                self.assertEqual(response.status_code, 500)
                self.assertIn("error", response.json())

    async def test_stream_has_exactly_the_real_outputs_and_contiguous_indexes(self):
        for text, count in [("", 2), ("I will look this up.", 2), ("Answer", 0)]:
            items = [{**CALL, "id": f"fc_{i}", "call_id": f"call_{i}", "status": "completed"} for i in range(count)]
            message = Message(
                text=text, sender="Machine", sender_name="AI", session_metadata={"client_tool_calls": items}
            )

            async def consume(*_args):
                # Duplicate completion events must not duplicate calls or text.
                for _ in range(2):
                    yield json.dumps({"event": "add_message", "data": message.model_dump(mode="json")}).encode()

            with (
                patch.object(route, "run_flow_generator", AsyncMock()),
                patch.object(route, "consume_and_yield", consume),
            ):
                response = await route.run_flow_for_openai_responses(
                    FLOW, OpenAIResponsesRequest(model="flow", input="Hi", tools=[TOOL]), OWNER, stream=True
                )
                body = b"".join([chunk async for chunk in response.body_iterator]).decode()
            events = _parse_sse(body)
            ResponseCompletedEvent.model_validate(events[-1])
            added = [e for e in events if e["type"] == "response.output_item.added"]
            self.assertEqual([e["output_index"] for e in added], list(range(count + bool(text))))
            for e in added:
                ResponseOutputItemAddedEvent.model_validate(e)
            for e in events:
                if e["type"] == "response.function_call_arguments.done":
                    ResponseFunctionCallArgumentsDoneEvent.model_validate(e)
            final = _sdk_final_response(body)
            self.assertEqual(len(final.output), count + bool(text))
            self.assertEqual(final.output_text, text)
            self.assertFalse(final.store)

    async def test_closing_stream_cancels_and_awaits_flow(self):
        started, cleaned = asyncio.Event(), asyncio.Event()

        async def run(**_kwargs):
            started.set()
            try:
                await asyncio.Event().wait()
            finally:
                await asyncio.sleep(0)
                cleaned.set()

        with patch.object(route, "run_flow_generator", run):
            response = await route.run_flow_for_openai_responses(
                FLOW, OpenAIResponsesRequest(model="flow", input="Hi"), OWNER, stream=True
            )
            iterator = response.body_iterator
            await anext(iterator)
            await asyncio.wait_for(started.wait(), timeout=1)
            await iterator.aclose()
            self.assertTrue(cleaned.is_set())
