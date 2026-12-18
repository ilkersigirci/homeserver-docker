"""A Response with fractional timestamps, as LGOS sends them, is billed."""

import pytest


@pytest.mark.parametrize("stream", [True, False])
def test_response_with_fractional_timestamps_is_billed(proxy, caller, spend_logs, stream):
    body = {"model": "fractional", "input": "hi", "stream": stream}
    answer = proxy.post("/v1/responses", headers=caller().key, json=body)
    assert answer.status_code == 200, answer.text
    rows = spend_logs(answer)
    billed = [(row["status"], row["prompt_tokens"], row["completion_tokens"], row["spend"] > 0) for row in rows]
    assert billed == [("success", 10, 5, True)], rows
