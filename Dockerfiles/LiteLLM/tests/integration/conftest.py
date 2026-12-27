"""Fixtures of the integration tests: the running proxy, its callers, and what upstream.py received.

The proxy is the installed LiteLLM, started as apps/litellm.yml starts it, with a
PostgreSQL database and upstream.py in place of everything outside it.
"""

import os
import signal
import subprocess
import sys
import time
import uuid
from collections.abc import Callable, Iterator
from contextlib import contextmanager, suppress
from pathlib import Path
from typing import NamedTuple

import httpx
import pytest
from helpers import eventually
from upstream import FILE_ID, ISSUER, UPSTREAM_URL

HERE = Path(__file__).resolve().parent
PROXY_PORT = 4000
PROXY_LOG = Path("/tmp/proxy.log")
# The image's user.
USER = 65532
MASTER_KEY = "sk-master"
AUDIENCE = "https://llm.test"
# The environment of apps/litellm.yml, with every address on loopback.
ENVIRONMENT = {
    "LITELLM_MASTER_KEY": MASTER_KEY,
    "LITELLM_SALT_KEY": "sk-salt",
    # The issuer's certificate is self-signed.
    "SSL_VERIFY": "false",
    "STORE_MODEL_IN_DB": "true",
    "STORE_PROMPTS_IN_SPEND_LOGS": "true",
    "LITELLM_OFFLINE_MODE": "true",
    "DATABASE_URL": "postgresql://postgres:postgres@127.0.0.1:5432/postgres",
    "OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf",
    "OTEL_EXPORTER_OTLP_ENDPOINT": UPSTREAM_URL,
    "OTEL_TRACES_EXPORTER": "otlp",
    "OTEL_PROPAGATORS": "tracecontext",
    "OTEL_SEMCONV_STABILITY_OPT_IN": "http",
    "OTEL_TRACES_SAMPLER": "parentbased_always_on",
    "OTEL_SERVICE_NAME": "litellm",
    # Export spans at once, so the tests need not wait.
    "OTEL_BSP_SCHEDULE_DELAY": "200",
    "LITELLM_OTEL_V2": "true",
    "LITELLM_OTEL_INTEGRATION_ENABLE_METRICS": "true",
    "LITELLM_OTEL_LEGACY_COMPAT": "false",
    "OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT": "no_content",
    "JWT_PUBLIC_KEY_URL": f"{ISSUER}/.well-known/openid-configuration",
    "JWT_ISSUER": ISSUER,
    "JWT_AUDIENCE": AUDIENCE,
    # Where a call goes that takes its provider from the environment, so that none leaves loopback.
    "OPENAI_API_KEY": "environment-key",
    "OPENAI_BASE_URL": f"{UPSTREAM_URL}/environment/v1",
}


class Caller(NamedTuple):
    user_id: str
    key: dict[str, str]  # Request headers carrying the user's virtual key.
    token: dict[str, str]  # Request headers carrying the user's OIDC access token.


class Upstream:
    """What upstream.py received since the test began, or since the last reset."""

    def __init__(self, client: httpx.Client) -> None:
        self._client = client

    def reset(self) -> None:
        self._client.post("/_reset").raise_for_status()

    def token(self, claims: dict[str, object]) -> str:
        response = self._client.post("/_token", json=claims)
        response.raise_for_status()
        return response.json()["token"]

    def requests(self, path: str | None = None) -> list[dict]:
        response = self._client.get("/_requests")
        response.raise_for_status()
        requests = response.json()
        return [request for request in requests if path is None or request["path"] == path]

    def request(self, path: str) -> dict:
        """The one request received on a path."""
        requests = self.requests(path)
        assert len(requests) == 1, f"{len(requests)} requests on {path}: {requests}"
        return requests[0]

    def spans(self) -> list[dict]:
        response = self._client.get("/_spans")
        response.raise_for_status()
        return response.json()


def answers(client: httpx.Client, path: str) -> bool:
    try:
        return client.get(path, timeout=5).status_code == 200
    except httpx.HTTPError:
        return False


@contextmanager
def running(command: list[str], client: httpx.Client, path: str, **options: object) -> Iterator[None]:
    """Run a server as the image's user, from when it answers until the block ends."""
    process = subprocess.Popen(command, user=USER, group=USER, start_new_session=True, **options)
    try:
        eventually(lambda: answers(client, path) or process.poll() is not None, seconds=300)
        if not answers(client, path):
            # Its own exit status tells the audit that the tests did not run.
            pytest.exit(f"{command[0]} did not answer {path}", returncode=3)
        yield
    finally:
        # The whole process group, since the proxy starts a query engine.
        for sent in (signal.SIGTERM, signal.SIGKILL):
            with suppress(ProcessLookupError, subprocess.TimeoutExpired):
                os.killpg(process.pid, sent)
                process.wait(30)
                break


@pytest.fixture(scope="session")
def upstream_server() -> Iterator[Upstream]:
    """The loopback upstream standing in for providers, files backend, OIDC issuer, and OTLP."""
    with (
        httpx.Client(base_url=UPSTREAM_URL, timeout=10) as client,
        running([sys.executable, str(HERE / "upstream.py")], client, "/_requests"),
    ):
        yield Upstream(client)


@pytest.fixture(scope="session")
def proxy(upstream_server: Upstream, request: pytest.FixtureRequest) -> Iterator[httpx.Client]:
    """The running proxy, as its clients reach it."""
    subprocess.run(["service", "postgresql", "start"], check=True, stdout=subprocess.DEVNULL)
    # The database outlives the session, so the audit's sessions migrate it once.
    password = "alter role postgres password 'postgres'"
    subprocess.run(["psql", "--quiet", "--command", password], check=True, user="postgres")
    # The image's entrypoint with the command of apps/litellm.yml.
    command = ["/app/docker-entrypoint.sh", "--port", str(PROXY_PORT), "--telemetry", "False"]
    command += ["--config", str(HERE / "config.yaml")]
    # BuildKit injects OTEL_* (notably OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=unix:///dev/otel-grpc.sock),
    # which overrides OTEL_EXPORTER_OTLP_ENDPOINT in the OpenTelemetry SDK.
    environment = {
        **{k: v for k, v in os.environ.items() if not k.startswith("OTEL_")},
        **ENVIRONMENT,
        "FILES_API_BASE_URL": "http://127.0.0.1:9000/files-backend/v1",
        **getattr(request, "param", {}),
    }
    with (
        httpx.Client(base_url=f"http://127.0.0.1:{PROXY_PORT}", timeout=60) as client,
        PROXY_LOG.open("w") as log,
        running(command, client, "/health/readiness", env=environment, stdout=log, stderr=subprocess.STDOUT),
    ):
        yield client


@pytest.fixture(scope="session")
def admin() -> dict[str, str]:
    """Request headers carrying the master key."""
    return {"Authorization": f"Bearer {MASTER_KEY}"}


@pytest.fixture(scope="session")
def caller(proxy: httpx.Client, admin: dict[str, str], upstream_server: Upstream) -> Callable[..., Caller]:
    """Makes an Internal User who may call the named models, or every model when none is named."""

    def create(*models: str, **fields: object) -> Caller:
        user_id = f"user-{uuid.uuid4().hex[:8]}"
        user = {"user_id": user_id, "user_role": "internal_user", "models": list(models), "max_budget": 100}
        created = proxy.post("/user/new", headers=admin, json={**user, **fields})
        assert created.status_code == 200, created.text
        now = int(time.time())
        claims = {"iss": ISSUER, "aud": AUDIENCE, "sub": user_id, "iat": now, "exp": now + 3600}
        token = upstream_server.token({**claims, "scope": "openid llm:invoke"})
        return Caller(
            user_id,
            {"Authorization": f"Bearer {created.json()['key']}"},
            {"Authorization": f"Bearer {token}"},
        )

    return create


@pytest.fixture
def upstream(proxy: httpx.Client, upstream_server: Upstream) -> Upstream:
    upstream_server.reset()
    return upstream_server


@pytest.fixture
def file_requests(proxy: httpx.Client, upstream: Upstream) -> Callable[[Caller], dict[str, dict]]:
    """Runs every file operation as a caller and returns the request upstream.py received for each."""

    def run(user: Caller) -> dict[str, dict]:
        upload = {"files": {"file": ("note.txt", b"hello")}, "data": {"purpose": "user_data"}}
        operations = {
            "upload": ("POST", "files", upload),
            "retrieve": ("GET", f"files/{FILE_ID}", {}),
            "content": ("GET", f"files/{FILE_ID}/content", {}),
            "list": ("GET", "files", {}),
            "delete": ("DELETE", f"files/{FILE_ID}", {}),
        }
        received = {}
        for name, (method, path, body) in operations.items():
            upstream.reset()
            answer = proxy.request(method, f"/v1/{path}", headers=user.key, **body)
            assert answer.status_code == 200, (name, answer.text)
            received[name] = upstream.request(path)
        return received

    return run


@pytest.fixture(scope="session")
def spend_logs(proxy: httpx.Client, admin: dict[str, str]) -> Callable[[httpx.Response], list[dict]]:
    """Reads the spend rows of a request, which the proxy writes after it answers."""

    def read(response: httpx.Response) -> list[dict]:
        request = {"request_id": response.headers["x-litellm-call-id"]}

        def rows() -> list[dict]:
            found = proxy.get("/spend/logs", headers=admin, params=request)
            return found.json() if found.status_code == 200 else []

        return eventually(rows)

    return read


def pytest_terminal_summary(terminalreporter: pytest.TerminalReporter, exitstatus: int) -> None:
    if exitstatus and PROXY_LOG.exists():
        terminalreporter.section("proxy log")
        terminalreporter.write_line(PROXY_LOG.read_text()[-20000:])
