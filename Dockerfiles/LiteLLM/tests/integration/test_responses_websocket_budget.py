"""responses-websocket-budget.patch: the Responses WebSocket enforces the user's per-model budget."""

import json

from websockets.exceptions import ConnectionClosed
from websockets.sync.client import connect

RESPONSE = {"model": "allowed", "input": "hi"}
SPENT = {"allowed": {"max_budget": 0, "budget_duration": "1d"}}


def send_first_frame(proxy, headers) -> str:
    """Open the Responses WebSocket, name the model in the first frame, and return the proxy's reply or close reason."""
    url = str(proxy.base_url.copy_with(scheme="ws", path="/v1/responses"))
    with connect(url, additional_headers=headers, open_timeout=10) as socket:
        socket.send(json.dumps({"type": "response.create", **RESPONSE}))
        try:
            return str(socket.recv(timeout=15))
        except ConnectionClosed as closed:
            return str(closed)


def test_first_frame_within_budget_reaches_the_provider(proxy, caller, upstream):
    send_first_frame(proxy, caller("allowed").token)
    assert [request["deployment"] for request in upstream.requests("responses")] == ["allowed"]


def test_first_frame_over_the_model_budget_is_refused(proxy, caller, upstream):
    user = caller("allowed", model_max_budget=SPENT)
    over_http = proxy.post("/v1/responses", headers=user.token, json=RESPONSE)
    assert over_http.status_code != 200, over_http.text
    assert "budget" in over_http.text.lower(), over_http.text
    reply = send_first_frame(proxy, user.token)
    assert "budget" in reply.lower(), reply
    assert upstream.requests("responses") == []
