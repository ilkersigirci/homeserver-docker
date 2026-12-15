"""Check the installed Decision Model guardrail with only the provider call stubbed."""

import asyncio
import json
from unittest.mock import AsyncMock

from fastapi import HTTPException
from litellm.proxy.guardrails.guardrail_hooks.decision_model import initialize_guardrail
from litellm.types.decisions import OpenAIDecisionResponse
from litellm.types.guardrails import LitellmParams


def guard(**options):
    params = LitellmParams(
        guardrail="decision_model",
        mode="pre_call",
        decision_model="test",
        checks=[{"name": "flag", "instructions": "Should the target be blocked?"}],
        **options,
    )
    rule = initialize_guardrail(params, {"guardrail_name": "test", "litellm_params": params})
    rule._call_decisions = AsyncMock(
        return_value=OpenAIDecisionResponse(
            model="test",
            answers=[{"type": "predicate", "name": "flag", "probability": 0}],
            usage={"input_tokens": 1, "output_tokens": 0, "total_tokens": 1},
        )
    )
    return rule


async def main():
    messages = [
        {"role": "system", "content": "private"},
        {"role": "user", "content": "old"},
        {"role": "assistant", "content": "old reply"},
        {"role": "user", "content": "question"},
        {"role": "assistant", "content": "x" * 2000},
        {"role": "user", "content": "follow"},
        {"role": "user", "content": [{"type": "text", "text": "up"}]},
        {"role": "assistant", "content": None},
        {"role": "tool", "content": "private"},
    ]
    inputs = {"texts": ["first", "second"], "structured_messages": messages}
    rule = guard(decision_input="latest_turn")
    assert await rule.apply_guardrail(inputs=inputs, request_data={}, input_type="request") is inputs
    rule._call_decisions.assert_awaited_once()
    assert json.loads(rule._call_decisions.await_args.args[0]) == {
        "context": [{"role": "user", "text": "question"}, {"role": "assistant", "text": "x" * 1024}],
        "target": "follow\nup",
    }

    batch = {"texts": ["first", "second"]}
    rule._call_decisions.reset_mock()
    await rule.apply_guardrail(inputs=batch, request_data={}, input_type="request")
    rule._call_decisions.assert_awaited_once()
    assert json.loads(rule._call_decisions.await_args.args[0]) == {"target": batch["texts"]}

    rule._call_decisions.reset_mock()
    try:
        await rule.apply_guardrail(inputs={"texts": ["x" * 25000]}, request_data={}, input_type="request")
    except HTTPException as exc:
        assert exc.status_code == 413
    else:
        raise AssertionError("oversized target must not be split or truncated")
    rule._call_decisions.assert_not_awaited()

    for instance, direction in [(guard(), "request"), (rule, "response")]:
        await instance.apply_guardrail(inputs=inputs, request_data={}, input_type=direction)
        assert [call.args[0] for call in instance._call_decisions.await_args_list] == inputs["texts"]


asyncio.run(main())
print("Decision model turn checks passed")
