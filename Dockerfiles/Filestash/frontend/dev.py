#!/usr/bin/env python3
"""Run a disposable Filestash for frontend work.

    serve    Serve sample files until interrupted.
    smoke    Run the browser checks of smoke.py in a Playwright container.

--image names the Filestash to run. The default is the one Compose pins.
--tree names an upstream checkout prepared as the README describes. It
replaces the image's frontend, so an edit shows on reload.
"""

import argparse
import json
import os
import re
import secrets
import signal
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path
from urllib.request import urlopen

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
USER = f"{os.getuid()}:{os.getgid()}"
# The Playwright image and its Python package share one version.
PLAYWRIGHT = "1.66.1"
# The hash of random bytes nobody kept, so the admin console stays shut.
ADMIN = "$2b$05$5ccLyABnW1aIDKdVPGQvBuJxpwIajgxB63zbrC/0CYSjFCt1KweGi"
CONFIG = {
    "general": {"editor": "base"},
    "connections": [{"type": "local", "label": "Local"}],
    "middleware": {"identity_provider": {"params": {}}, "attribute_mapping": {"params": {}}},
    "features": {
        "video": {"enable_transcoder": False},
        "sftp": {"enable": False},
        "protection": {"enable_chromecast": False},
        "search": {"datasets": "."},
    },
}


def docker(*args, **env):
    return subprocess.check_output(["docker", *args], text=True, env={**os.environ, **env}).strip()


@contextmanager
def instance(image, tree):
    """Run Filestash with temporary storage on a Docker network of its own."""
    name = "filestash-dev-" + secrets.token_hex(6)
    password = secrets.token_hex(24)
    tmp = f"uid={os.getuid()},gid={os.getgid()},mode=0755"
    frontend = []
    if tree:
        # With DEBUG, Filestash serves ./public from disk. The tree links to src/.
        # Unlike -v, --mount refuses a folder that is not there.
        public = f"type=bind,source={tree.resolve()}/public,target=/app/public,readonly"
        frontend = ["-e", "DEBUG=true", "--mount", public, "-v", f"{HERE}/src:{HERE}/src:ro"]
    with tempfile.TemporaryDirectory() as root:
        root = Path(root)
        (root / "files").mkdir()
        (root / "config").mkdir()
        (root / "config/config.json").write_text(json.dumps(CONFIG))
        try:
            docker("network", "create", "--internal", name)
            docker(
                "run", "-d", "--name", name, "--network", name, "--read-only", "--user", USER, "--cap-drop", "ALL",
                "--tmpfs", "/tmp", "--tmpfs", f"/app/data:{tmp}", "--tmpfs", f"/app/data/state:{tmp}",
                "-v", f"{root}/config:/app/data/state/config:ro", "-v", f"{root}/files:/mnt",
                "-v", f"{REPO}/configs/filestash/themes:/app/themes:ro", "-e", "FILESTASH_THEME=Drive",
                "-e", "ADMIN_PASSWORD", "-e", "LOCAL_BACKEND_SECRET", "-e", "FILESTASH_SECRET_KEY",
                "-e", "OTEL_SDK_DISABLED=true", *frontend, image,
                ADMIN_PASSWORD=ADMIN, LOCAL_BACKEND_SECRET=password, FILESTASH_SECRET_KEY=secrets.token_hex(8),
            )
            ip = docker("inspect", name, "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}")
            url = f"http://{ip}:8334"
            for _ in range(120):
                try:
                    with urlopen(url + "/login", timeout=1):
                        break
                except OSError:
                    time.sleep(0.25)
            else:
                subprocess.run(["docker", "logs", "--tail", "50", name], check=False)
                raise SystemExit("Filestash did not start")
            yield name, url, password, root / "files"
        finally:
            for command in (["rm", "-f", name, name + "-browser"], ["network", "rm", name]):
                subprocess.run(["docker", *command], capture_output=True, check=False)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("command", choices=["serve", "smoke"])
    parser.add_argument("--image")
    parser.add_argument("--tree", type=Path)
    args = parser.parse_args()
    # A cancelled run leaves through the finally blocks too.
    for number in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, lambda *_: sys.exit(1))
    image = args.image or re.search(r"image: (\S+/homeserver-filestash\S+)", (REPO / "apps/filestash.yml").read_text())[1]
    with instance(image, args.tree) as (name, url, password, files):
        if args.command == "smoke":
            # Chromium gets the checks and the stored files, not Docker.
            sys.exit(subprocess.run([
                "docker", "run", "--rm", "--init", "--name", name + "-browser", "--network", "host", "--ipc", "host",
                "--user", USER, "-e", "HOME=/tmp", "-v", f"{HERE}/smoke.py:/smoke.py:ro", "-v", f"{files}:{files}",
                f"mcr.microsoft.com/playwright/python:v{PLAYWRIGHT}-noble",
                "sh", "-c", f'pip install -qq playwright=={PLAYWRIGHT} && exec python /smoke.py "$@"', "smoke", url, password, files,
            ], check=False).returncode)
        for sample in ["Documents/Report.pdf", "Photos/IMG_0001.JPG", "Notes.md", "Archive.zip"]:
            (files / sample).parent.mkdir(exist_ok=True)
            (files / sample).write_text(sample)
        print(url, "Local backend password:", password, flush=True)
        try:
            subprocess.run(["docker", "logs", "-f", name], check=False)
        except KeyboardInterrupt:
            pass


if __name__ == "__main__":
    main()
