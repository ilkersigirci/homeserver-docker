"""Values, parsing and waiting the integration tests share."""

import json
import time
from collections.abc import Callable

# A caller's W3C trace context, as a traced client sends it.
TRACE_ID = "0af7651916cd43dd8448eb211c80319c"
CALLER_SPAN_ID = "b7ad6b7169203331"
TRACEPARENT = f"00-{TRACE_ID}-{CALLER_SPAN_ID}-01"


def events(body: str) -> list[dict]:
    """The events of a server-sent event stream."""
    lines = (line.removeprefix("data: ") for line in body.splitlines() if line.startswith("data: "))
    return [json.loads(line) for line in lines if line != "[DONE]"]


def eventually[T](read: Callable[[], T], seconds: float = 30) -> T:
    """Poll for what the proxy does after it answers: the first truthy result, or the last one when time runs out."""
    deadline = time.monotonic() + seconds
    while not (observed := read()) and time.monotonic() < deadline:
        time.sleep(0.2)
    return observed
