"""An upload reaches the files backend without being read into the proxy's memory."""

import re
import tempfile
import threading
from contextlib import suppress
from pathlib import Path

SIZE = 256 * 1024 * 1024


def proxy_memory() -> int:
    """Bytes of anonymous memory the proxy holds."""
    held = 0
    for process in Path("/proc").glob("[0-9]*"):
        # A process may end while it is read.
        with suppress(OSError):
            if b"/litellm\0--port\0" in (process / "cmdline").read_bytes():
                held += int(re.search(r"RssAnon:\s+(\d+) kB", (process / "status").read_text())[1]) * 1024
    return held


def test_upload_is_not_read_into_the_proxys_memory(proxy, caller, upstream):
    user = caller()
    before = proxy_memory()
    during: list[int] = []
    answered = threading.Event()

    def watch() -> None:
        while not answered.wait(0.01):
            during.append(proxy_memory())

    watcher = threading.Thread(target=watch)
    with tempfile.TemporaryFile() as upload:
        upload.truncate(SIZE)
        watcher.start()
        try:
            answer = proxy.post(
                "/v1/files", headers=user.key, files={"file": ("scan.pdf", upload)}, data={"purpose": "assistants"}
            )
        finally:
            answered.set()
            watcher.join()
    assert answer.status_code == 200, answer.text
    assert int(upstream.request("files")["headers"]["content-length"]) > SIZE
    assert before and all(during), "the proxy's memory could not be read"
    assert max(during) - before < SIZE // 2
