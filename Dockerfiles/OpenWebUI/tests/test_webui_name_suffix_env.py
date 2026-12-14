"""ENABLE_WEBUI_NAME_SUFFIX=false keeps WEBUI_NAME without upstream's " (Open WebUI)" suffix."""

import importlib.util
import os
import unittest
from unittest.mock import patch

from open_webui import env


def webui_name(**environ: str) -> str:
    """Load a fresh copy of open_webui.env, which reads WEBUI_NAME on import, with these variables set."""
    spec = importlib.util.spec_from_file_location("env_check", env.__file__)
    module = importlib.util.module_from_spec(spec)
    with patch.dict(os.environ, environ):
        if "ENABLE_WEBUI_NAME_SUFFIX" not in environ:
            os.environ.pop("ENABLE_WEBUI_NAME_SUFFIX", None)
        spec.loader.exec_module(module)
    return module.WEBUI_NAME


class WebuiNameSuffixEnvTest(unittest.TestCase):
    def test_suffix_stays_by_default(self) -> None:
        self.assertEqual(webui_name(WEBUI_NAME="Kurum Asistanı"), "Kurum Asistanı (Open WebUI)")

    def test_disabled_suffix_keeps_the_name(self) -> None:
        self.assertEqual(webui_name(WEBUI_NAME="Kurum Asistanı", ENABLE_WEBUI_NAME_SUFFIX="false"), "Kurum Asistanı")

    def test_default_name_is_unchanged(self) -> None:
        self.assertEqual(webui_name(WEBUI_NAME="Open WebUI", ENABLE_WEBUI_NAME_SUFFIX="false"), "Open WebUI")


if __name__ == "__main__":
    unittest.main()
