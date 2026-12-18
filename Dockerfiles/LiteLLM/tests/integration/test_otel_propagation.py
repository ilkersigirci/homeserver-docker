"""otel-propagation.patch: the provider's span hangs under LiteLLM's model-call span."""

import pytest
from helpers import CALLER_SPAN_ID, TRACE_ID, TRACEPARENT, eventually

CHAT = {"model": "allowed", "messages": [{"role": "user", "content": "hi"}]}
RESPONSE = {"model": "allowed", "input": "hi"}


@pytest.mark.parametrize(
    ("path", "body"),
    [
        ("responses", RESPONSE),
        ("responses", {**RESPONSE, "stream": True}),
        ("chat/completions", {**CHAT, "stream": True}),
    ],
)
def test_provider_receives_the_model_call_span_as_parent(proxy, caller, upstream, path, body):
    answer = proxy.post(f"/v1/{path}", headers={**caller().key, "traceparent": TRACEPARENT}, json=body)
    assert answer.status_code == 200, answer.text
    _, trace_id, parent_id, _ = upstream.request(path)["headers"]["traceparent"].split("-")
    assert trace_id == TRACE_ID
    assert parent_id != CALLER_SPAN_ID, "the provider received the caller's span"
    # LiteLLM exports a span once it has ended.
    parent = eventually(
        lambda: [
            span["kind"]
            for span in upstream.spans()
            if span["trace_id"] == TRACE_ID and span["span_id"] == parent_id
        ]
    )
    assert parent == ["SPAN_KIND_CLIENT"], upstream.spans()
