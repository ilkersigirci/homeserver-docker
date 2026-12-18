"""responses-disconnect-logging.patch: a cancelled stream the provider never finishes is still logged."""

import pytest


def leave_after_created(proxy, caller, model, **fields):
    """Start a Responses stream and leave once the provider has created the Response, before any output."""
    body = {"model": model, "input": "hi", "stream": True, **fields}
    with proxy.stream("POST", "/v1/responses", headers=caller().key, json=body) as stream:
        assert stream.status_code == 200
        for line in stream.iter_lines():
            if "response.created" in line:
                return stream
    pytest.fail(f"{model} stream ended before response.created")


@pytest.mark.parametrize("model", ["cut", "gateway-cut"])
def test_stream_the_provider_ends_without_a_terminal_event_is_logged(proxy, caller, spend_logs, model):
    rows = spend_logs(leave_after_created(proxy, caller, model))
    # Without the patch there is no row. Which error the row names is the patch's choice, so it is not asserted.
    assert [(row["status"], row["spend"]) for row in rows] == [("failure", 0)], rows


@pytest.mark.parametrize("fields", [{}, {"background": True}])
def test_stream_the_provider_finishes_is_billed_by_upstream(proxy, caller, spend_logs, fields):
    rows = spend_logs(leave_after_created(proxy, caller, "slow", **fields))
    assert [row["status"] for row in rows] == ["success"], rows
    assert rows[0]["spend"] > 0, rows


def test_stream_read_to_its_end_is_logged_once(proxy, caller, spend_logs):
    answer = proxy.post("/v1/responses", headers=caller().key, json={"model": "allowed", "input": "hi", "stream": True})
    rows = spend_logs(answer)
    assert [row["status"] for row in rows] == ["success"], rows
