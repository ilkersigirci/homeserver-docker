"""Everything outside the proxy, on loopback: model provider, files backend, OIDC issuer, OTLP receiver.

A deployment's api_base is http://127.0.0.1:9000/<name>/v1, and <name> picks
how it answers:

    failing      every model call answers 500
    overflowing  every model call answers a context-window error
    fractional   Responses carry fractional timestamps, as LGOS sends them
    slow         a Responses stream idles for a few seconds before its output
    cut          as slow, but the connection drops before any output or terminal event

Any other name answers plainly. Every request is recorded for the tests:
GET /_requests returns them, POST /_reset clears them, GET /_spans returns the
received spans, and POST /_token signs an access token. The issuer's discovery
document and keys are served over self-signed HTTPS on 9443.
"""

import datetime
import json
import ssl
import sys
import tempfile
import threading
import time
from collections.abc import Iterable, Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

import jwt
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import NameOID
from opentelemetry.proto.collector.trace.v1.trace_service_pb2 import (
    ExportTraceServiceRequest,
)
from opentelemetry.proto.trace.v1.trace_pb2 import Span

HTTP_PORT = 9000
HTTPS_PORT = 9443
UPSTREAM_URL = f"http://127.0.0.1:{HTTP_PORT}"
ISSUER = f"https://127.0.0.1:{HTTPS_PORT}"
KEY_ID = "upstream"
PROVIDER_RESPONSE_ID = "resp_provider"
USAGE = {
    "input_tokens": 10,
    "output_tokens": 5,
    "total_tokens": 15,
    "input_tokens_details": {"cached_tokens": 2},
    "output_tokens_details": {"reasoning_tokens": 1},
}
CHAT_USAGE = {"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5}
FILE_ID = "file-upstream"
FILE = {
    "id": FILE_ID,
    "object": "file",
    "bytes": 5,
    "created_at": 1700000000,
    "filename": "note.txt",
    "purpose": "user_data",
    "status": "processed",
}
PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

REQUESTS: list[dict] = []
SPANS: list[dict] = []
LOCK = threading.Lock()


def response(model: str, status: str, created_at: float, text: str = "Hello!") -> dict:
    done = status in ("completed", "incomplete")
    message = {
        "id": "msg_1",
        "type": "message",
        "role": "assistant",
        "status": "completed",
        "content": [{"type": "output_text", "text": text, "annotations": []}],
    }
    return {
        "id": PROVIDER_RESPONSE_ID,
        "object": "response",
        "created_at": created_at,
        "model": model,
        "status": status,
        "output": [message] if done else [],
        "usage": USAGE if done else None,
    }


def text_delta(sequence_number: int, text: str) -> dict:
    return {
        "type": "response.output_text.delta",
        "sequence_number": sequence_number,
        "item_id": "msg_1",
        "output_index": 0,
        "content_index": 0,
        "delta": text,
        "logprobs": [],
    }


def responses_stream(name: str, model: str, created_at: float) -> Iterator[dict]:
    in_progress = response(model, "in_progress", created_at)
    yield {"type": "response.created", "sequence_number": 0, "response": in_progress}
    # Four seconds of events without output, as a model sends while it reasons.
    for sent in range(16 if name in ("slow", "cut") else 0):
        if name == "cut" and sent == 8:
            # The handler then drops the connection.
            raise ConnectionAbortedError
        yield {"type": "response.in_progress", "sequence_number": 0, "response": in_progress}
        time.sleep(0.25)
    yield text_delta(1, "Hello!")
    yield {"type": "response.completed", "sequence_number": 2, "response": response(model, "completed", created_at)}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    # The issuer's signing key, set when the servers start.
    key: rsa.RSAPrivateKey

    def log_message(self, *_args: object) -> None:
        pass

    def do_GET(self) -> None:
        self._serve()

    def do_POST(self) -> None:
        self._serve()

    def do_DELETE(self) -> None:
        self._serve()

    def _send(
        self, status: int, payload: object = None, *, raw: bytes | None = None, kind: str = "application/json",
        headers: dict[str, str] | None = None,
    ) -> None:
        data = raw if raw is not None else json.dumps(payload).encode()
        self.send_response(status)
        self.send_header("content-type", kind)
        self.send_header("content-length", str(len(data)))
        for name, value in (headers or {}).items():
            self.send_header(name, value)
        self.end_headers()
        self.wfile.write(data)

    def _error(self, status: int, message: str, code: str | None = None) -> None:
        kind = "server_error" if status >= 500 else "invalid_request_error"
        self._send(status, {"error": {"message": message, "type": kind, "code": code}})

    def _stream(self, events: Iterable[dict], *, done: bool = False) -> None:
        """Send Responses events, or Chat Completions chunks, which carry no type and end with [DONE]."""
        self.send_response(200)
        self.send_header("content-type", "text/event-stream")
        self.send_header("transfer-encoding", "chunked")
        self.end_headers()
        try:
            for event in events:
                name = f"event: {event['type']}\n" if "type" in event else ""
                self._chunk(f"{name}data: {json.dumps(event)}\n\n")
            if done:
                self._chunk("data: [DONE]\n\n")
            self.wfile.write(b"0\r\n\r\n")
        except ConnectionError:
            # The client left, or the deployment cut its stream: the body ends unfinished.
            self.close_connection = True

    def _chunk(self, frame: str) -> None:
        self.wfile.write(b"%x\r\n%s\r\n" % (len(frame.encode()), frame.encode()))
        self.wfile.flush()

    def _serve(self) -> None:
        url = urlparse(self.path)
        query = parse_qs(url.query)
        body = self.rfile.read(int(self.headers.get("content-length") or 0))
        if self._control(url.path, body):
            return
        name, _, rest = url.path.strip("/").partition("/")
        rest = rest.removeprefix("v1/").removeprefix("v1")
        payload = json.loads(body) if body and "json" in self.headers.get("content-type", "") else {}
        with LOCK:
            REQUESTS.append(
                {
                    "method": self.command,
                    "deployment": name,
                    "path": rest,
                    "query": {key: values[-1] for key, values in query.items()},
                    "headers": {key.lower(): value for key, value in self.headers.items()},
                    "json": payload,
                }
            )
        model = payload.get("model", "")
        if rest in ("chat/completions", "embeddings", "responses") and self.command == "POST":
            if name == "failing":
                return self._error(500, "provider failure")
            if name == "overflowing":
                return self._error(400, "This model's maximum context length is 10 tokens.", "context_length_exceeded")
        if rest == "chat/completions":
            # The answer names the deployment that gave it.
            message = {"role": "assistant", "content": name}
            completion = {"id": "chatcmpl_1", "created": 1, "model": model}
            if payload.get("stream"):
                chunk = {**completion, "object": "chat.completion.chunk"}
                chunks = [
                    {**chunk, "choices": [{"index": 0, "delta": message, "finish_reason": None}]},
                    {**chunk, "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
                ]
                return self._stream(chunks, done=True)
            choices = [{"index": 0, "message": message, "finish_reason": "stop"}]
            return self._send(200, {**completion, "object": "chat.completion", "choices": choices, "usage": CHAT_USAGE})
        if rest == "embeddings":
            data = [{"object": "embedding", "index": 0, "embedding": [0.1, 0.2]}]
            return self._send(200, {"object": "list", "model": model, "data": data, "usage": CHAT_USAGE})
        if rest == "decisions":
            answers = [{"type": "predicate", "name": q.get("name"), "probability": 0} for q in payload["questions"]]
            usage = {"input_tokens": 1, "output_tokens": 0, "total_tokens": 1}
            return self._send(200, {"model": model, "answers": answers, "usage": usage})
        if rest == "images/generations":
            # OpenAI rejects a body field it does not know.
            unknown = sorted({"extra_headers", "headers"} & set(payload))
            if unknown:
                return self._error(400, f"Unknown parameter: '{unknown[0]}'.")
            return self._send(200, {"created": 1700000000, "data": [{"b64_json": PNG}]})
        if rest == "vector_stores" and self.command == "POST":
            return self._send(200, {"id": "vs_created", "object": "vector_store", "name": payload.get("name")})
        if rest == "vector_stores/vs_created":
            return self._send(200, {"id": "vs_created", "object": "vector_store", "name": "private title"})
        if rest == "vector_stores/vs_quiet/files/file-test/content":
            if query.get("format") in (["original"], ["preview"]):
                if self.headers.get("Range") == "bytes=8-15":
                    return self._send(
                        206, raw=b"pdf data" if query["format"] == ["preview"] else b"original", kind="application/octet-stream",
                        headers={"Accept-Ranges": "bytes", "Content-Range": "bytes 8-15/1179648"},
                    )
                return self._send(
                    200, raw=b"private original\x00\xff" * 65536, kind="application/octet-stream",
                    headers={"Cache-Control": "private, no-store"},
                )
            return self._send(200, {"data": [{"type": "text", "text": "private document"}]})
        if rest == "vector_stores/vs_legacy/files/file-test/content":
            return self._send(200, {"data": [{"type": "text", "text": "private indexed text"}]})
        if rest == "vector_stores/vs_pending/files/file-test/content":
            return self._send(409, {"error": {"message": "private backend message"}}, headers={"x-should-retry": "false"})
        if rest in {"vector_stores/vs_missing/search", "vector_stores/vs_missing/files/file-test/content"}:
            return self._error(404, "private backend message")
        if rest in {"vector_stores/vs_created/search", "vector_stores/vs_quiet/search"}:
            hit = {"score": 0.95, "content": [{"type": "text", "text": "private passage"}]}
            query = payload["query"]
            return self._send(200, {"search_query": [query] if isinstance(query, str) else query, "data": [hit]})
        if rest == "vector_stores" or rest.startswith("vector_stores/"):
            return self._send(200, {"object": "list", "data": [], "has_more": False})
        if rest == "files" or rest.startswith("files/"):
            return self._files(rest.removeprefix("files").strip("/"))
        if rest == "responses" or rest.startswith("responses/"):
            return self._responses(name, rest.removeprefix("responses").strip("/"), payload, query)
        return self._error(404, f"upstream has no route {self.command} {url.path}")

    def _control(self, path: str, body: bytes) -> bool:
        if path == "/_requests":
            with LOCK:
                self._send(200, REQUESTS)
        elif path == "/_spans":
            with LOCK:
                self._send(200, SPANS)
        elif path == "/_reset":
            with LOCK:
                REQUESTS.clear()
                SPANS.clear()
            self._send(200, {})
        elif path == "/_token":
            token = jwt.encode(json.loads(body), self.key, algorithm="RS256", headers={"kid": KEY_ID, "typ": "at+jwt"})
            self._send(200, {"token": token})
        elif path == "/.well-known/openid-configuration":
            self._send(200, {"issuer": ISSUER, "jwks_uri": f"{ISSUER}/.well-known/jwks.json"})
        elif path == "/.well-known/jwks.json":
            jwk = json.loads(jwt.algorithms.RSAAlgorithm.to_jwk(self.key.public_key()))
            self._send(200, {"keys": [{**jwk, "kid": KEY_ID}]})
        elif path == "/v1/traces":
            export = ExportTraceServiceRequest()
            export.ParseFromString(body)
            with LOCK:
                SPANS.extend(
                    {
                        "name": span.name,
                        "kind": Span.SpanKind.Name(span.kind),
                        "trace_id": span.trace_id.hex(),
                        "span_id": span.span_id.hex(),
                    }
                    for resource in export.resource_spans
                    for scope in resource.scope_spans
                    for span in scope.spans
                )
            self._send(200, raw=b"", kind="application/x-protobuf")
        elif path in ("/v1/metrics", "/v1/logs"):
            self._send(200, raw=b"", kind="application/x-protobuf")
        else:
            return False
        return True

    def _files(self, rest: str) -> None:
        if not rest:
            listing = {"object": "list", "data": [FILE], "has_more": False}
            return self._send(200, FILE if self.command == "POST" else listing)
        if rest.endswith("/content"):
            return self._send(200, raw=b"hello", kind="application/octet-stream")
        if self.command == "DELETE":
            return self._send(200, {"id": rest, "object": "file", "deleted": True})
        return self._send(200, {**FILE, "id": rest})

    def _responses(self, name: str, rest: str, payload: dict, query: dict) -> None:
        model = payload.get("model", "stored")
        created_at = 1.5 if name == "fractional" else 1700000000
        if rest.endswith("/cancel"):
            return self._send(200, response(model, "cancelled", created_at))
        if self.command == "GET" and query.get("stream") == ["true"]:
            # The rest of a stored Response's events, as a resumed stream.
            completed = response(model, "completed", created_at, text="resumed")
            return self._stream(
                [text_delta(3, "resumed"), {"type": "response.completed", "sequence_number": 4, "response": completed}]
            )
        if self.command == "GET":
            return self._send(200, response(model, "completed", created_at))
        if payload.get("stream"):
            return self._stream(responses_stream(name, model, created_at))
        return self._send(200, response(model, "queued" if payload.get("background") else "completed", created_at))


class Server(ThreadingHTTPServer):
    daemon_threads = True

    def handle_error(self, request: object, client_address: object) -> None:
        # The tests drop connections on purpose.
        if not isinstance(sys.exception(), ConnectionError):
            super().handle_error(request, client_address)


def self_signed(key: rsa.RSAPrivateKey) -> ssl.SSLContext:
    subject = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "127.0.0.1")])
    now = datetime.datetime.now(datetime.UTC)
    certificate = (
        x509.CertificateBuilder()
        .subject_name(subject)
        .issuer_name(subject)
        .public_key(key.public_key())
        .serial_number(1)
        .not_valid_before(now - datetime.timedelta(days=1))
        .not_valid_after(now + datetime.timedelta(days=1))
        .sign(key, hashes.SHA256())
    )
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    with tempfile.NamedTemporaryFile(suffix=".pem") as pem:
        pem.write(certificate.public_bytes(serialization.Encoding.PEM))
        pem.write(
            key.private_bytes(
                serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()
            )
        )
        pem.flush()
        context.load_cert_chain(pem.name)
    return context


if __name__ == "__main__":
    Handler.key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    issuer = Server(("127.0.0.1", HTTPS_PORT), Handler)
    issuer.socket = self_signed(Handler.key).wrap_socket(issuer.socket, server_side=True)
    threading.Thread(target=issuer.serve_forever, daemon=True).start()
    Server(("127.0.0.1", HTTP_PORT), Handler).serve_forever()
