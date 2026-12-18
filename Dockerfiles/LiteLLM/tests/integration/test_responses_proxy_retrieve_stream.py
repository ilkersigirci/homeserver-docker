"""responses-proxy-retrieve-stream.patch: a gateway deployment's stored Response can be streamed."""

import pytest
from helpers import events
from upstream import PROVIDER_RESPONSE_ID


@pytest.mark.parametrize("model", ["gateway", "allowed"])
def test_stored_response_streams_from_the_provider(proxy, caller, upstream, model):
    user = caller()
    background = {"model": model, "input": "hi", "background": True}
    created = proxy.post("/v1/responses", headers=user.key, json=background)
    assert created.status_code == 200, created.text
    resume = {"stream": "true", "starting_after": "2"}
    resumed = proxy.get(f"/v1/responses/{created.json()['id']}", headers=user.key, params=resume)
    assert resumed.status_code == 200, resumed.text
    stream_events = events(resumed.text)
    assert [event["type"] for event in stream_events] == ["response.output_text.delta", "response.completed"]
    assert stream_events[0]["delta"] == "resumed"
    request = upstream.request(f"responses/{PROVIDER_RESPONSE_ID}")
    assert (request["method"], request["query"]) == ("GET", resume)
