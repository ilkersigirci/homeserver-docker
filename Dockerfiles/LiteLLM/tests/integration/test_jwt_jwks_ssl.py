"""jwt-jwks-ssl.patch: JWT auth reads the issuer's keys over TLS as SSL_VERIFY says."""


def test_token_of_a_self_signed_issuer_is_accepted(proxy, caller):
    models = proxy.get("/v1/models", headers=caller("allowed").token)
    assert models.status_code == 200, models.text
    assert [model["id"] for model in models.json()["data"]] == ["allowed"]
