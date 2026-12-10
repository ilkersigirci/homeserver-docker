import json
import uuid

from langchain_core.messages import AIMessage, SystemMessage

from lfx.custom.custom_component.component import Component
from lfx.io import HandleInput, MessageInput, MultilineInput, Output
from lfx.schema.message import Message
from lfx.schema.openai_responses_compat import chat_tools, client_messages, validate_tool_calls
from lfx.schema.properties import Usage
from lfx.services.tracing.base import ScopedAsyncIterator, callback_invocation_scope
from lfx.utils.constants import MESSAGE_SENDER_AI


class ClientToolsModel(Component):
    display_name = "Client Tools Model"
    description = "Ask the caller to execute its tools, then continue from the returned conversation."
    icon = "Bot"
    name = "ClientToolsModel"

    inputs = [
        HandleInput(
            name="model",
            display_name="Language Model",
            input_types=["LanguageModel"],
            required=True,
        ),
        MessageInput(name="input_value", display_name="Input", required=True),
        MultilineInput(
            name="system_message",
            display_name="System Message",
            value="You are a helpful assistant.",
        ),
    ]
    outputs = [Output(display_name="Message", name="message", method="respond")]

    async def respond(self) -> Message:
        instructions = "\n\n".join(filter(None, [self.ctx.get("responses_instructions", ""), self.system_message]))
        if "responses_input" in self.ctx:
            messages = client_messages(
                self.ctx["responses_input"],
                instructions=instructions,
                enriched=self.input_value,
                image_urls=self.ctx.get("responses_image_urls"),
            )
        else:
            messages = [
                SystemMessage(content=instructions),
                self.input_value.to_lc_message(),
            ]
        model = self.model
        tools = self.ctx.get("responses_tools") or []
        if tools:
            options = {}
            choice = self.ctx.get("responses_tool_choice")
            if choice is not None:
                options["tool_choice"] = choice.get("name") if isinstance(choice, dict) else choice
            parallel = self.ctx.get("responses_parallel_tool_calls")
            if parallel is not None:
                options["parallel_tool_calls"] = parallel
            model = model.bind_tools(chat_tools(tools), **options)
        options = self.ctx.get("responses_model_options") or {}
        if options:
            model = model.bind(**options)
        # Langflow's tracing, configured as LCModelComponent configures it.
        callbacks = self.get_langchain_callbacks()
        model = model.with_config(
            {"run_name": self.display_name, "project_name": self.get_project_name(), "callbacks": callbacks}
        )
        # One model turn only: the caller owns tool execution and the continuation loop.
        with callback_invocation_scope(callbacks):
            message, response = await self._model_turn(model, messages, callbacks)
        if not isinstance(response, AIMessage) or response.invalid_tool_calls:
            raise ValueError("The model returned invalid client tool calls")
        validate_tool_calls(
            response.tool_calls,
            tools,
            self.ctx.get("responses_tool_choice"),
            self.ctx.get("responses_parallel_tool_calls"),
        )
        message.session_metadata = {
            "client_tool_calls": [
                {
                    "type": "function_call",
                    "id": f"fc_{uuid.uuid4().hex}",
                    "call_id": call["id"] or f"call_{uuid.uuid4().hex}",
                    "name": call["name"],
                    "arguments": json.dumps(call["args"], allow_nan=False),
                    "status": "completed",
                }
                for call in response.tool_calls
            ]
        }
        if response.usage_metadata:
            # As Langflow's model components do: Chat Output totals every component's _token_usage.
            self._token_usage = message.properties.usage = Usage(**response.usage_metadata)
        if "responses_input" in self.ctx:
            await self._send_message_event(message)
        self.status = message
        return message

    async def _model_turn(self, model, messages, callbacks) -> tuple[Message, AIMessage]:
        session_id = getattr(self.graph, "session_id", None)
        if self._event_manager and session_id and self.is_connected_to_chat_output():
            # Langflow's native streaming (LCModelComponent._handle_stream): send_message emits
            # each chunk's text as a token. Adding the chunks assembles the tool calls.
            chunks = []

            async def stream():
                async for chunk in model.astream(messages):
                    chunks.append(chunk)
                    yield chunk

            message = Message(
                text=ScopedAsyncIterator(stream(), callbacks),
                sender=MESSAGE_SENDER_AI,
                sender_name="AI",
                properties={"icon": self.icon, "state": "partial"},
                session_id=session_id,
            )
            # The chat model's name, as LCModelComponent's source carries its model_name.
            message.properties.source = self._build_source(self._id, self.display_name, self.model)
            message = await self.send_message(message)
            response = sum(chunks[1:], chunks[0]) if chunks else AIMessage(content="")
            # Merging parses partial JSON leniently. A call cut off mid-arguments, as at an output
            # token limit, must fail as ainvoke's strict parse makes it fail, never run truncated.
            for call in getattr(response, "tool_call_chunks", []):
                try:
                    json.loads(call.get("args") or "{}")
                except ValueError as exc:
                    raise ValueError("The model returned incomplete client tool call arguments") from exc
            return message, response
        response = await model.ainvoke(messages)
        message = Message.from_lc_message(response)
        # Keep pending calls separate from native agent traces, whose tools already ran.
        message.content_blocks = [block for block in message.content_blocks if block.type != "tool_use"]
        return message, response
