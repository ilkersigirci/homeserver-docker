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
            ("POST", "/vs_1/files/file-test/retry"),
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


def test_chat_searches_share_a_dashboard_session_without_forwarding_it(proxy, admin, caller, upstream, spend_logs):
    user = caller()
    chat = f"chat-{user.user_id}"
    grouped = set()
    for header, store, status in (
        ("X-LiteLLM-Session-ID", "vs_quiet", 200),
        ("X-Langflow-Session-Id", "vs_quiet", 200),
        ("X-LiteLLM-Session-ID", "vs_missing", 404),
        (None, "vs_quiet", 200),
    ):
        upstream.reset()
        headers = {**user.token, header: chat} if header else user.token
        path = f"vector_stores/{store}/search"
        response = proxy.post("/v1/" + path, headers=headers, json={"query": "question"})
        assert response.status_code == status
        forwarded = upstream.request(path)["headers"]
        assert "x-litellm-session-id" not in forwarded and "x-langflow-session-id" not in forwarded
        [row] = spend_logs(response)
        if header:
            assert row["session_id"] == chat
            grouped.add(row["request_id"])
        else:
            assert row["session_id"] != chat

    session = proxy.get("/spend/logs/session/ui", headers=admin, params={"session_id": chat}).raise_for_status().json()
    assert session["total"] == len(grouped) == 3
    assert {row["request_id"] for row in session["data"]} == grouped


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
    assert "format:original" not in row["request_tags"]
    assert not row["response"] and not row["proxy_server_request"]
    assert "private" not in str(row)


def test_original_format_on_search_preserves_logging(proxy, caller, spend_logs):
    response = proxy.post(
        "/v1/vector_stores/vs_quiet/search?format=original", headers=caller().key, json={"query": "private question"}
    )
    assert response.status_code == 200
    [row] = spend_logs(response)
    assert row["model"] == "vector_stores.search" and "format:original" not in row["request_tags"]
    assert row["response"]["body"] == response.json()


def test_original_uses_store_identity_and_metadata_only_logs(proxy, caller, upstream, spend_logs):
    user = caller()
    path = "vector_stores/vs_quiet/files/file-test/content"
    for prefix, headers in (("/v1/", {**user.key, "Accept-Encoding": "identity"}), ("/", user.token)):
        upstream.reset()
        response = proxy.get(
            prefix + path, params={"format": "original"}, headers={**headers, "x-litellm-user_api_key_user_id": "other"}
        )
        assert response.status_code == 200
        assert response.content == b"private original\x00\xff" * 65536
        assert response.headers["content-type"] == "application/octet-stream"
        assert response.headers["cache-control"] == "private, no-store"
        if "Accept-Encoding" in headers:
            assert int(response.headers["content-length"]) == len(response.content)
        seen = upstream.request(path)
        assert seen["query"] == {"format": "original"}
        assert seen["headers"]["accept-encoding"] == "identity"
        assert seen["headers"]["authorization"] == "Bearer files-backend-key"
        assert seen["headers"]["x-litellm-user_api_key_user_id"] == user.user_id
        [row] = spend_logs(response)
        assert row["model"] == "vector_stores.files.content"
        assert row["user"] == user.user_id and row["status"] == "success"
        assert {"vs_quiet", "http:200", "format:original"} <= set(row["request_tags"])
        assert not row["response"] and not row["proxy_server_request"]
        assert "private" not in str(row)


@pytest.mark.parametrize(("output", "chunk"), [("original", b"original"), ("preview", b"pdf data")])
def test_forward_byte_ranges_for_originals_and_pdf_previews(proxy, caller, upstream, output, chunk):
    path = "vector_stores/vs_quiet/files/file-test/content"
    headers = {**caller().token, "Range": "bytes=8-15", "Accept-Encoding": "identity"}
    response = proxy.get("/v1/" + path + "?format=" + output, headers=headers)
    assert response.status_code == 206
    assert response.content == chunk
    assert response.headers["content-length"] == "8"
    assert response.headers["accept-ranges"] == "bytes"
    assert response.headers["content-range"] == "bytes 8-15/1179648"
    upstream.reset()
    response = proxy.get("/v1/" + path, headers=headers)
    assert response.status_code == 200
    assert "range" not in upstream.request(path)["headers"]


@pytest.mark.parametrize("store, status", [("vs_legacy", 200), ("vs_missing", 404), ("vs_pending", 409)])
def test_original_preserves_json_from_older_backends_and_errors(proxy, caller, store, status):
    response = proxy.get(f"/v1/vector_stores/{store}/files/file-test/content?format=original", headers=caller().key)
    assert response.status_code == status
    assert response.headers["content-type"] == "application/json"
    if status == 200:
        assert response.json()["data"] == [{"type": "text", "text": "private indexed text"}]
    else:
        assert response.json()["error"]["message"] == "private backend message"
    if status == 409:
        assert response.headers["x-should-retry"] == "false"


@pytest.mark.parametrize("proxy", [{"STORE_PROMPTS_IN_SPEND_LOGS": "false"}], indirect=True, scope="session")
def test_prompt_storage_off_keeps_only_operation_metadata(proxy, caller, spend_logs):
    assert_search_is_private(proxy, spend_logs, caller().token)
