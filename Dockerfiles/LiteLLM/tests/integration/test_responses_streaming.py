"""responses-streaming.patch: a wildcard deployment's declared capability decides native streaming."""

import pytest
from helpers import events

# model_info.supports_native_streaming of the wildcard deployments in config.yaml.
DECLARED = {"native": True, "faked": False, "undeclared": None}


@pytest.mark.parametrize("deployment", DECLARED)
# A model LiteLLM's catalog lacks, and one it has: undeclared, upstream streams only the second natively.
@pytest.mark.parametrize("model", ["new-graph", "gpt-4o"])
@pytest.mark.parametrize("stream", [True, False])
def test_declared_capability_decides_native_streaming(proxy, caller, upstream, deployment, model, stream):
    body = {"model": f"{deployment}/{model}", "input": "hi", "stream": stream}
    answer = proxy.post("/v1/responses", headers=caller().key, json=body)
    assert answer.status_code == 200, answer.text
    # The client gets its stream either way: LiteLLM makes one of a whole Response it did not stream.
    assert not stream or events(answer.text)[-1]["type"] == "response.completed", answer.text
    native = model == "gpt-4o" if DECLARED[deployment] is None else DECLARED[deployment]
    sent = upstream.request("responses")["json"]
    # The rest of the body shows that no setting of the deployment leaks to the provider.
    assert (sent.pop("stream", False), sent) == (stream and native, {"model": model, "input": "hi"})
