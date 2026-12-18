"""model-info-access.patch: a direct model lookup shows a token only the models its user may call."""

import pytest


@pytest.mark.parametrize(
    ("models", "model_id", "shown"),
    [
        (["allowed"], "allowed-id", True),
        (["allowed"], "denied-id", False),
        ([], "denied-id", True),
        # Another team's deployment, which upstream hides.
        (["allowed"], "other-team-id", False),
        ([], "other-team-id", False),
    ],
)
def test_direct_lookup_follows_the_users_models(proxy, caller, models, model_id, shown):
    answer = proxy.get("/v1/model/info", headers=caller(*models).token, params={"litellm_model_id": model_id})
    # However the proxy refuses a lookup, it must not show the model or fail with a server error.
    assert answer.status_code in ((200,) if shown else (200, 400, 403, 404)), answer.text
    rows = answer.json()["data"] if answer.status_code == 200 else []
    assert [row["model_info"]["id"] for row in rows] == ([model_id] if shown else []), answer.text


def test_listing_follows_the_users_models(proxy, caller):
    listing = proxy.get("/v1/model/info", headers=caller("allowed").token)
    assert listing.status_code == 200, listing.text
    assert [row["model_info"]["id"] for row in listing.json()["data"]] == ["allowed-id"], listing.text
