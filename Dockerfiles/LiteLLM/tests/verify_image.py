"""Verify the image ships upstream's extras, component modules, native module, and CLIs."""

import importlib
import subprocess

for module in (
    "onelogin.saml2.auth",
    "aws_sdk_bedrock_runtime",
    "litellm.rust_bridge._native",
    "gateway.launch",
    "litellm.runtime.backend.main",
    "litellm.runtime.migrations.run",
):
    importlib.import_module(module)

for command in (["litellm", "--help"], ["pgbouncer", "--version"]):
    subprocess.run(command, check=True, capture_output=True)

print("Image packaging checks passed")
