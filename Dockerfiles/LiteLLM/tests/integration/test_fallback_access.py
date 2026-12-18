"""A fallback the client names serves a caller only if the caller may call that model."""

import pytest

# Without retries, a failing model falls back at once.
CHAT = {"messages": [{"role": "user", "content": "hi"}], "num_retries": 0}
RESPONSE = {"input": "hi", "num_retries": 0}


def named(model):
    return {"fallbacks": [model]}


def mapped(model):
    return {"fallbacks": [{"failing": [model]}]}


def for_context_window(model):
    return {"context_window_fallbacks": [{"overflowing": [model]}]}


# Endpoint, a request whose model fails, and the field that names a fallback for it.
CASES = {
    "chat": ("chat/completions", {"model": "failing", **CHAT}, named),
    "chat stream": ("chat/completions", {"model": "failing", "stream": True, **CHAT}, named),
    "chat mapping": ("chat/completions", {"model": "failing", **CHAT}, mapped),
    "context window": ("chat/completions", {"model": "overflowing", **CHAT}, for_context_window),
    "responses": ("responses", {"model": "failing", **RESPONSE}, named),
    "responses stream": ("responses", {"model": "failing", "stream": True, **RESPONSE}, named),
    "embeddings": ("embeddings", {"model": "failing", **RESPONSE}, named),
    "completions": ("completions", {"model": "failing", "prompt": "hi", "num_retries": 0}, named),
}


def called(upstream):
    """The deployments that received a model call."""
    return {request["deployment"] for request in upstream.requests() if request["method"] == "POST"}


@pytest.mark.parametrize("credential", ["key", "token"])
@pytest.mark.parametrize("case", CASES)
def test_fallback_outside_the_callers_models_is_never_called(proxy, caller, upstream, case, credential):
    path, body, fallback = CASES[case]
    headers = getattr(caller("failing", "overflowing", "allowed"), credential)

    served = proxy.post(f"/v1/{path}", headers=headers, json={**body, **fallback("allowed")})
    assert served.status_code == 200, served.text
    assert called(upstream) == {body["model"], "allowed"}

    upstream.reset()
    refused = proxy.post(f"/v1/{path}", headers=headers, json={**body, **fallback("denied")})
    assert refused.status_code != 200, refused.text
    assert "denied" not in called(upstream)
