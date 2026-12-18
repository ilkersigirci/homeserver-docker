"""Verify the image ships upstream's extras, component modules, native module, bytecode, and CLIs."""

import importlib
import importlib.util
import subprocess
import sysconfig
from pathlib import Path

for module in (
    "onelogin.saml2.auth",
    "aws_sdk_bedrock_runtime",
    "litellm.rust_bridge._rust",
    "gateway.launch",
    "litellm.runtime.backend.main",
    "litellm.runtime.migrations.run",
):
    importlib.import_module(module)

proxy_server = Path(sysconfig.get_path("purelib"), "litellm", "proxy", "proxy_server.py")
assert Path(importlib.util.cache_from_source(str(proxy_server))).exists(), proxy_server

for command in (["litellm", "--help"], ["pgbouncer", "--version"]):
    subprocess.run(command, check=True, capture_output=True)

print("Image packaging checks passed")
