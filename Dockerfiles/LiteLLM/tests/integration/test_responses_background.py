"""A background Response keeps the ID its caller received when it is retrieved or cancelled."""

import pytest
from helpers import eventually
from upstream import PROVIDER_RESPONSE_ID, UPSTREAM_URL

RESPONSE = {"input": "hi", "background": True}


@pytest.fixture(scope="module")
def stored_gateway(proxy, admin, caller):
    """A gateway model in the database, where the Admin UI stores the LGOS models."""
    gateway = {
        "model": "litellm_proxy/gpt-4o",
        "api_base": f"{UPSTREAM_URL}/gateway",
        "api_key": "upstream-key",
    }
    added = proxy.post("/model/new", headers=admin, json={"model_name": "stored-gateway", "litellm_params": gateway})
    assert added.status_code == 200, added.text
    model_id = added.json()["model_id"]
    try:
        # The router takes a stored model up on its next reload.
        user = caller()
        body = {"model": "stored-gateway", **RESPONSE}
        loaded = eventually(lambda: proxy.post("/v1/responses", headers=user.key, json=body).status_code == 200)
        assert loaded, "the proxy did not load the stored model"
        yield
    finally:
        proxy.post("/model/delete", headers=admin, json={"id": model_id})


@pytest.mark.usefixtures("stored_gateway")
@pytest.mark.parametrize("model", ["allowed", "gateway", "stored-gateway"])
def test_background_response_keeps_its_id(proxy, caller, model):
    user = caller()
    created = proxy.post("/v1/responses", headers=user.key, json={"model": model, **RESPONSE})
    assert created.status_code == 200, created.text
    response_id = created.json()["id"]
    assert (created.json()["status"], response_id != PROVIDER_RESPONSE_ID) == ("queued", True)
    retrieved = proxy.get(f"/v1/responses/{response_id}", headers=user.key)
    cancelled = proxy.post(f"/v1/responses/{response_id}/cancel", headers=user.key)
    assert (retrieved.status_code, cancelled.status_code) == (200, 200), (retrieved.text, cancelled.text)
    assert (retrieved.json()["id"], cancelled.json()["id"]) == (response_id, response_id)
    assert cancelled.json()["status"] == "cancelled"
