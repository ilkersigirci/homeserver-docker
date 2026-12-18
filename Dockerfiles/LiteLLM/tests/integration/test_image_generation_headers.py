"""image-generation-headers.patch: a forwarded trace context reaches the image provider as a header only."""

from helpers import TRACE_ID, TRACEPARENT


def test_forwarded_trace_context_stays_out_of_the_image_request_body(proxy, caller, upstream):
    image = {"model": "image", "prompt": "A small red circle", "size": "1024x1024"}
    answer = proxy.post("/v1/images/generations", headers={**caller().key, "traceparent": TRACEPARENT}, json=image)
    # upstream.py refuses a body that carries headers, as OpenAI does.
    assert answer.status_code == 200, answer.text
    request = upstream.request("images/generations")
    assert request["json"] == {**image, "model": "gpt-image-1"}
    assert TRACE_ID in request["headers"]["traceparent"]
