#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["pyyaml>=6,<7"]
# ///
"""Build the private homelab map from the host include lists."""

import argparse
import json
from datetime import date
from pathlib import Path

import yaml

here = Path(__file__).resolve().parent


def inventory():
    result = {}
    for host in sorted((here.parents[1] / "compose").glob("*.yml")):
        apps = set()
        for item in yaml.safe_load(host.read_text())["include"]:
            paths = item["path"] if isinstance(item, dict) else item
            for path in [paths] if isinstance(paths, str) else paths:
                if path.startswith("../apps/"):
                    apps.add(Path(path).stem)
        result[host.stem] = sorted(apps)
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="New directory for the static site")
    output = parser.parse_args().output
    # Only names and the snapshot date enter the page. Compose expansion
    # would also resolve secrets into the build process.
    data = json.dumps({"hosts": inventory(), "date": date.today().isoformat()})
    template = (here / "homelab.html").read_text()
    output.mkdir(parents=True)
    (output / "index.html").write_text(
        template.replace("/* INVENTORY */", data.replace("<", r"\u003c"))
    )
