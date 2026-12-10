"""Live Responses tool-loop smoke test; run against Langflow or its LiteLLM model."""

import argparse
import uuid

from openai import OpenAI


def verify(client: OpenAI, model: str, *, stream: bool) -> None:
    tool = {
        "type": "function",
        "name": "lookup_verification",
        "description": "Return the current verification value.",
        "parameters": {"type": "object", "properties": {}, "additionalProperties": False},
    }
    conversation = [
        {
            "role": "user",
            "content": "Call lookup_verification. Then reply with exactly the value it returns, without any other words.",
        }
    ]

    def request(input_items: list[dict], choice: str):
        options = {"model": model, "input": input_items, "tools": [tool], "tool_choice": choice}
        if stream:
            with client.responses.stream(**options) as events:
                return events.get_final_response()
        return client.responses.create(**options)

    response = request(conversation, "required")
    calls = [item for item in response.output if item.type == "function_call"]
    assert len(calls) == 1 and calls[0].name == tool["name"], "Expected one client-owned tool call"
    value = f"verified-{uuid.uuid4().hex}"
    conversation.extend(item.model_dump(exclude_none=True) for item in response.output)
    conversation.append({"type": "function_call_output", "call_id": calls[0].call_id, "output": value})
    final = request(conversation, "none")
    assert value in final.output_text, "The final answer did not use the correlated tool result"
    assert not any(item.type == "function_call" for item in final.output), "tool_choice=none was ignored"
    print(f"PASS: {'SSE' if stream else 'JSON'} client tool round trip")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", required=True)
    parser.add_argument("--model", required=True)
    args = parser.parse_args()
    # The SDK reads OPENAI_API_KEY; credentials never belong in command-line arguments.
    with OpenAI(base_url=args.base_url, timeout=90) as client:
        for streaming in (False, True):
            verify(client, args.model, stream=streaming)
