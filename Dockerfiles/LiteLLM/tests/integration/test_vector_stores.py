"""The running proxy accepts keys and scoped JWTs on every catalog path."""

from datetime import UTC, datetime, timedelta

import pytest


def test_vector_store_catalog_is_the_files_backend(proxy, caller, upstream):
    user = caller()
    for headers in (user.key, user.token):
        for method, suffix in (
            ("GET", ""),
            ("GET", "/options"),
            ("POST", "/vs_1/search"),
            ("POST", "/vs_1/files"),
            ("GET", "/vs_1/files/file-test/content"),
            ("POST", "/vs_1/file_batches"),
            ("GET", "/vs_1/file_batches/vsfb_a"),
            ("GET", "/vs_1/file_batches/vsfb_a/files"),
            ("POST", "/vs_1/file_batches/vsfb_a/cancel"),
        ):
            upstream.reset()
            path = "vector_stores" + suffix
            response = proxy.request(method, "/v1/" + path, headers=headers, params={"on_behalf_of": "test"})
            assert response.status_code == 200, (method, suffix, response.text)
            seen = upstream.request(path)
            assert seen["deployment"] == "files-backend"
            assert seen["headers"]["authorization"] == "Bearer files-backend-key"
            assert seen["headers"]["x-litellm-user_api_key_user_id"] == user.user_id
            assert seen["query"] == {"on_behalf_of": "test"}


def test_store_requests_in_dashboard_logs(proxy, admin, caller, spend_logs):
    user = caller()
    created = set()
    for headers, path, data, status, operation, store in (
        (user.key, "", {"name": "private title"}, 200, "create", "vs_created"),
        (user.token, "/vs_created/search", {"query": "private question"}, 200, "search", "vs_created"),
        (user.key, "/vs_missing/search", {"query": "private question"}, 404, "search", "vs_missing"),
    ):
        response = proxy.post("/v1/vector_stores" + path, headers=headers, json=data)
        assert response.status_code == status
        [row] = spend_logs(response)
        assert row["request_id"] == response.headers["x-litellm-call-id"]
        assert row["user"] == user.user_id
        assert row["model"] == f"vector_stores.{operation}"
        assert row["call_type"] == "pass_through_endpoint"
        assert row["status"] == ("success" if status == 200 else "failure")
        assert {store, "vector_stores", f"http:{status}"} <= set(row["request_tags"])
        assert row["spend"] == row["total_tokens"] == 0
        if status == 404:
            assert "private" not in str(row)
            continue
        created.add(row["request_id"])
        assert row["proxy_server_request"]["body"] == data
        assert row["response"]["body"] == response.json()
        if operation == "search":
            [search] = row["metadata"]["vector_store_request_metadata"]
            assert search["query"] == data["query"]
            assert search["vector_store_id"] == store
            assert search["custom_llm_provider"] == "openai"
            assert 0 < search["start_time"] <= search["end_time"]
            assert search["vector_store_search_response"] == response.json()

    # Retrieve the same object twice. Both log details must be independently addressable.
    for _ in range(2):
        response = proxy.get(
            "/v1/vector_stores/vs_created?include_permissions=true&ignored=hidden",
            headers={**user.token, "X-Extra": "hidden"},
        )
        [row] = spend_logs(response)
        assert row["request_id"] == response.headers["x-litellm-call-id"]
        created.add(row["request_id"])
        detail = proxy.get(f"/spend/logs/ui/{row['request_id']}", headers=admin).json()
        assert detail["response"]["body"] == response.json()
        assert detail["proxy_server_request"]["path"] == "/v1/vector_stores/vs_created"
        assert detail["proxy_server_request"]["query"] == {"include_permissions": "true"}
        assert "hidden" not in str(detail)

    now = datetime.now(UTC)
    logs = proxy.get(
        "/spend/logs/ui",
        headers=admin,
        params={
            "start_date": (now - timedelta(minutes=5)).strftime("%Y-%m-%d %H:%M:%S"),
            "end_date": (now + timedelta(minutes=1)).strftime("%Y-%m-%d %H:%M:%S"),
            "search": "vs_created",
        },
    )
    assert logs.status_code == 200, logs.text
    assert logs.json()["total"] == len(created) == 4
    assert {row["request_id"] for row in logs.json()["data"]} == created
    [search_log] = [row for row in logs.json()["data"] if row["model"] == "vector_stores.search"]
    [search] = search_log["metadata"]["vector_store_request_metadata"]
    assert search["vector_store_search_response"]["data"][0]["score"] == 0.95


def assert_search_is_private(proxy, spend_logs, headers):
    response = proxy.post(
        "/v1/vector_stores/vs_quiet/search", headers=headers, json={"query": ["private question", "more"]}
    )
    assert response.status_code == 200 and "private passage" in response.text
    [row] = spend_logs(response)
    assert row["model"] == "vector_stores.search"
    assert "vs_quiet" in row["request_tags"]
    assert not row["response"] and not row["proxy_server_request"]
    assert not row["metadata"].get("vector_store_request_metadata")
    assert "private" not in str(row)


def test_key_team_and_request_can_each_disable_capture(proxy, admin, caller, spend_logs):
    user = caller()
    disabled = {"store_prompts_in_spend_logs": False}
    team = proxy.post("/team/new", headers=admin, json={"team_alias": user.user_id, "metadata": disabled})
    team_id = team.raise_for_status().json()["team_id"]
    for settings in (
        {"user_id": user.user_id, "metadata": disabled},
        {"team_id": team_id, "metadata": {"store_prompts_in_spend_logs": True}},
    ):
        key = proxy.post("/key/generate", headers=admin, json=settings).raise_for_status().json()["key"]
        assert_search_is_private(proxy, spend_logs, {"Authorization": f"Bearer {key}"})
    assert_search_is_private(proxy, spend_logs, {**user.token, "x-litellm-enable-message-redaction": "true"})


def test_file_content_is_always_private(proxy, caller, spend_logs):
    response = proxy.get("/v1/vector_stores/vs_quiet/files/file-test/content", headers=caller().key)
    assert response.status_code == 200 and "private document" in response.text
    [row] = spend_logs(response)
    assert "private" not in str(row)


@pytest.mark.parametrize("proxy", [{"STORE_PROMPTS_IN_SPEND_LOGS": "false"}], indirect=True, scope="session")
def test_prompt_storage_off_keeps_only_operation_metadata(proxy, caller, spend_logs):
    assert_search_is_private(proxy, spend_logs, caller().token)
