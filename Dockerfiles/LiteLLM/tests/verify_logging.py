"""Verify Responses reach success callbacks with database-ready spend-log payloads.

Calls go through LiteLLM's Responses client and streaming iterator, as proxy
traffic does; only the provider is a local HTTP server. LGOS emits fractional
timestamps, which fail LiteLLM's validation and leave a streamed event's
response as a dictionary; whole timestamps are the control.
"""

import asyncio
import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Final
from unittest.mock import patch

import litellm
from litellm.integrations.custom_logger import CustomLogger
from litellm.proxy.spend_tracking.spend_tracking_utils import get_logging_payload

USAGE: Final = {
    "input_tokens": 10,
    "output_tokens": 5,
    "total_tokens": 15,
    "input_tokens_details": {"cached_tokens": 2},
    "output_tokens_details": {"reasoning_tokens": 1},
}


def _response(status: str, created_at: float, usage: bool) -> dict[str, object]:
    done: Final = status != "in_progress"
    return {
        "id": "resp_logging_check",
        "created_at": created_at,
        "model": "gpt-4o",
        "object": "response",
        "status": status,
        "output": [
            {
                "id": "msg_logging_check",
                "type": "message",
                "role": "assistant",
                "status": "completed",
                "content": [{"type": "output_text", "text": "Hello!", "annotations": []}],
            }
        ]
        if done
        else [],
        "usage": USAGE if usage and done else None,
    }


class _Provider(BaseHTTPRequestHandler):
    """Answers POST /v1/responses as the request's metadata asks."""

    def do_POST(self) -> None:
        body: Final = json.loads(self.rfile.read(int(self.headers["content-length"])))
        case: Final = body["metadata"]
        created_at: Final = 1.5 if case["fractional"] == "yes" else 1
        usage: Final = case["usage"] == "yes"
        terminal: Final = case["terminal"]
        if body.get("stream"):
            events = [
                {
                    "type": "response.created",
                    "sequence_number": 0,
                    "response": _response("in_progress", created_at, usage),
                },
                {
                    "type": "response.output_text.delta",
                    "sequence_number": 1,
                    "item_id": "msg_logging_check",
                    "output_index": 0,
                    "content_index": 0,
                    "delta": "Hello!",
                    "logprobs": [],
                },
                {
                    "type": f"response.{terminal}",
                    "sequence_number": 2,
                    "response": _response(terminal, created_at, usage),
                },
            ]
            data = "".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events).encode()
            content_type = "text/event-stream"
        else:
            data = json.dumps(_response(terminal, created_at, usage)).encode()
            content_type = "application/json"
        self.send_response(200)
        self.send_header("content-type", content_type)
        self.send_header("content-length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *_args: object) -> None:
        pass


class _Callback(CustomLogger):
    def __init__(self) -> None:
        super().__init__()
        # A sync call runs the sync and async callbacks; each call style is checked on its own.
        self.successes: dict[bool, list[tuple[dict, object, object, object]]] = {False: [], True: []}
        self.failures: list[dict] = []

    def log_success_event(self, kwargs, response_obj, start_time, end_time):
        self.successes[False].append((kwargs, response_obj, start_time, end_time))

    async def async_log_success_event(self, kwargs, response_obj, start_time, end_time):
        self.successes[True].append((kwargs, response_obj, start_time, end_time))

    def log_failure_event(self, kwargs, response_obj, start_time, end_time):
        self.failures.append(kwargs)

    async def async_log_failure_event(self, kwargs, response_obj, start_time, end_time):
        self.failures.append(kwargs)


async def _verify(
    callback: _Callback, api_base: str, *, stream: bool, terminal: str, fractional: bool, usage: bool, is_async: bool
) -> None:
    case: Final = (stream, terminal, fractional, usage, is_async)
    for calls in callback.successes.values():
        calls.clear()
    callback.failures.clear()
    params: Final = {
        "model": "openai/gpt-4o",
        "input": "Hello",
        "api_base": api_base,
        "api_key": "provider-key",
        "stream": stream,
        "metadata": {
            "fractional": "yes" if fractional else "no",
            "usage": "yes" if usage else "no",
            "terminal": terminal,
        },
    }
    try:
        if is_async:
            response = await litellm.aresponses(**params)
            if stream:
                async for _ in response:
                    pass
        else:
            response = litellm.responses(**params)
            if stream:
                for _ in response:
                    pass
    except litellm.exceptions.MidStreamFallbackError:
        # A streamed response.failed reaches the caller as an error.
        assert stream and terminal == "failed", case
    successes: Final = callback.successes[is_async]
    for _ in range(50):
        if successes or callback.failures:
            break
        await asyncio.sleep(0.1)

    if stream and terminal == "failed":
        assert callback.failures and not successes, case
        return
    assert len(successes) == 1 and not callback.failures, (case, len(successes), callback.failures)
    kwargs, response_obj, start_time, end_time = successes[0]
    payload: Final = get_logging_payload(
        kwargs=kwargs, response_obj=response_obj, start_time=start_time, end_time=end_time
    )
    assert payload["status"] == "success", (case, payload)
    assert payload["model"] == "gpt-4o", (case, payload)
    tokens: Final = (payload["prompt_tokens"], payload["completion_tokens"], payload["total_tokens"])
    if usage:
        assert tokens == (10, 5, 15), (case, tokens)
    elif stream:
        # Without provider usage, LiteLLM counts a stream's tokens itself.
        assert tokens[2] > 0, (case, tokens)
    else:
        assert tokens == (0, 0, 0), (case, tokens)
    assert (payload["spend"] > 0) is (usage or stream), (case, payload)
    stored: Final = json.loads(payload["response"])
    assert stored["output"][0]["content"][0]["text"] == "Hello!", (case, stored)
    if usage:
        stored_usage: Final = stored["usage"]
        input_details: Final = stored_usage.get("prompt_tokens_details", stored_usage.get("input_tokens_details"))
        output_details: Final = stored_usage.get("completion_tokens_details", stored_usage.get("output_tokens_details"))
        assert input_details["cached_tokens"] == 2, (case, stored_usage)
        assert output_details["reasoning_tokens"] == 1, (case, stored_usage)


async def main() -> None:
    server: Final = ThreadingHTTPServer(("127.0.0.1", 0), _Provider)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    api_base: Final = f"http://127.0.0.1:{server.server_port}/v1"
    callback: Final = _Callback()
    try:
        with (
            patch.object(litellm, "callbacks", [callback]),
            patch.dict("os.environ", STORE_PROMPTS_IN_SPEND_LOGS="true"),
        ):
            for stream, terminal in (
                (True, "completed"),
                (True, "incomplete"),
                (True, "failed"),
                (False, "completed"),
                (False, "incomplete"),
            ):
                for fractional in (True, False):
                    for usage in (True, False):
                        for is_async in (True, False):
                            await _verify(
                                callback,
                                api_base,
                                stream=stream,
                                terminal=terminal,
                                fractional=fractional,
                                usage=usage,
                                is_async=is_async,
                            )
    finally:
        server.shutdown()
    print("Responses success logging checks passed")


if __name__ == "__main__":
    asyncio.run(main())
