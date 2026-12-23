"""TOTP enrollment names the issuer after WEBUI_NAME."""

import unittest
from unittest.mock import patch
from urllib.parse import parse_qs, urlparse

from open_webui.utils import mfa


class MfaIssuerWebuiNameTest(unittest.TestCase):
    def test_issuer_is_webui_name(self) -> None:
        with patch.object(mfa, "WEBUI_NAME", "Kurum Asistanı"), patch.object(mfa.qrcode, "make") as make:
            mfa.setup_details(mfa.pyotp.random_base32(), "user@example.com")

        uri = urlparse(make.call_args.args[0])
        self.assertEqual(parse_qs(uri.query)["issuer"], ["Kurum Asistanı"])
        self.assertTrue(uri.path.startswith("/Kurum%20Asistan%C4%B1:"))


if __name__ == "__main__":
    unittest.main()
