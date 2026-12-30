#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["pyyaml>=6,<7"]
# ///
"""Build the private homelab map from Compose and Traefik."""

import argparse
import json
import re
from datetime import date
from pathlib import Path

import yaml

here = Path(__file__).resolve().parent
root = here.parents[1]


def inventory():
    result = {}
    for host in sorted((root / "compose").glob("*.yml")):
        apps = set()
        for item in yaml.safe_load(host.read_text())["include"]:
            paths = item["path"] if isinstance(item, dict) else item
            for path in [paths] if isinstance(paths, str) else paths:
                if path.startswith("../apps/"):
                    apps.add(Path(path).stem)
        result[host.stem] = sorted(apps)
    return result


def proxy_rules(path):
    # Read names without expanding environment variables. The conditional edge
    # plugins affect request handling only and do not select browser policies.
    text = re.sub(r"{{.*?}}", "", path.read_text())
    return (yaml.safe_load(text) or {}).get("http", {})


def browser_policies(hosts):
    traefik = root / "configs/traefik3"
    rules = traefik / "rules"
    presets = proxy_rules(rules / "middlewares-secure-headers.yml")["middlewares"]
    definitions = presets | proxy_rules(rules / "middlewares-csp.yml")["middlewares"]
    for path in rules.glob("chain-*.yml"):
        definitions.update(proxy_rules(path)["middlewares"])

    def headers(names):
        for name in names:
            name = name.strip().removesuffix("@file")
            entry = definitions.get(name, {})
            if "chain" in entry:
                yield from headers(entry["chain"]["middlewares"])
            elif "headers" in entry:
                yield name, entry["headers"]
            elif name.startswith(("chain-", "headers-", "csp-")):
                raise ValueError(f"Unknown Traefik profile {name}")

    def profile(host, app, router, names):
        policies = []
        preset = devices = None
        for name, config in headers(names):
            # Only the security header file defines browser presets. A chain
            # may also contain CORS or request-header helpers.
            if "contentSecurityPolicy" in config:
                policies.append(name)
            elif name in presets:
                preset = name
            if policy := config.get("permissionsPolicy"):
                # The map can show blocked or same-origin access. An omitted
                # directive or a different allowlist must not appear as blocked.
                directives = {item.strip() for item in policy.split(",")}
                devices = []
                for key in ("camera", "microphone"):
                    if f"{key}=(self)" in directives:
                        devices.append(key)
                    elif f"{key}=()" not in directives:
                        raise ValueError(f"Unrecognized {key} policy in {name}")
        if len(policies) > 1 or (preset == "headers-standard" and not policies):
            raise ValueError(f"Expected one CSP for {host}/{router}")
        return [host, app, router, policies[0] if policies else None, preset, devices]

    for host, apps in hosts.items():
        for app in apps:
            config = yaml.safe_load((root / "apps" / f"{app}.yml").read_text())
            for service in config["services"].values():
                labels = service.get("labels") or {}
                if isinstance(labels, list):
                    labels = dict(item.split("=", 1) for item in labels if "=" in item)
                for key in labels:
                    match = re.fullmatch(r"traefik\.http\.routers\.([^.]+)\.rule", key)
                    if match:
                        prefix = key.removesuffix("rule")
                        names = labels.get(prefix + "middlewares", "").split(",")
                        yield profile(host, app, match[1], names)
        local = proxy_rules(traefik / "rules.specific" / f"{host}.yml")
        for router, config in local.get("routers", {}).items():
            yield profile(host, None, router, config.get("middlewares", []))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="New directory for the static site")
    output = parser.parse_args().output
    # Keep raw labels, router rules, and host environment values out of the page.
    hosts = inventory()
    data = json.dumps(
        {
            "hosts": hosts,
            "date": date.today().isoformat(),
            "routes": list(browser_policies(hosts)),
        }
    )
    template = (here / "homelab.html").read_text()
    output.mkdir(parents=True)
    (output / "index.html").write_text(
        template.replace("/* INVENTORY */", data.replace("<", r"\u003c"))
    )
