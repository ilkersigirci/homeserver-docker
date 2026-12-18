"""decision-model-turn.patch: a latest_turn guardrail screens a request in one Decisions call."""

import json

CONVERSATION = [
    {"role": "system", "content": "private"},
    {"role": "user", "content": "old"},
    {"role": "assistant", "content": "old reply"},
    {"role": "user", "content": "question"},
    {"role": "assistant", "content": "x" * 2000},
    {"role": "user", "content": "follow"},
    {"role": "user", "content": [{"type": "text", "text": "up"}]},
]


def chat(proxy, caller, guardrail, messages=CONVERSATION):
    body = {"model": "allowed", "messages": messages, "guardrails": [guardrail]}
    return proxy.post("/v1/chat/completions", headers=caller().key, json=body)


def screened(upstream):
    """The input of each Decisions call the guardrail made."""
    return [request["json"]["input"] for request in upstream.requests("decisions")]


def turn(upstream):
    """What the one Decisions call of a latest_turn guardrail screened."""
    return json.loads(upstream.request("decisions")["json"]["input"])


def test_latest_turn_is_one_call_with_bounded_context(proxy, caller, upstream):
    assert chat(proxy, caller, "latest-turn").status_code == 200
    assert turn(upstream) == {
        "context": [{"role": "user", "text": "question"}, {"role": "assistant", "text": "x" * 1024}],
        "target": "follow\nup",
    }


def test_latest_turn_screens_texts_without_roles_as_one_batch(proxy, caller, upstream):
    body = {"model": "allowed", "input": ["first", "second"], "guardrails": ["latest-turn"]}
    assert proxy.post("/v1/embeddings", headers=caller().key, json=body).status_code == 200
    assert turn(upstream) == {"target": ["first", "second"]}


def test_latest_turn_refuses_a_target_too_long_to_screen(proxy, caller, upstream):
    answer = chat(proxy, caller, "latest-turn", [{"role": "user", "content": "x" * 25000}])
    assert answer.status_code == 413, answer.text
    assert screened(upstream) == []


def test_default_still_screens_every_message(proxy, caller, upstream):
    assert chat(proxy, caller, "every-message").status_code == 200
    assert screened(upstream) == ["private", "old", "old reply", "question", "x" * 2000, "follow", "up"]
