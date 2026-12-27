"""An S3 download replaces a file's local copy only once it is complete."""

import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from botocore.exceptions import ClientError
from open_webui.storage import provider

CONTENT = b"report " * 4096
# 254 bytes: a download named after the file, with anything added, would not fit NAME_MAX.
STORED = "s3://bucket/" + "ş" * 125 + ".pdf"


class Bucket:
    """S3 with one object. `halfway` runs when half of a download is written."""

    halfway = staticmethod(lambda: None)

    def download_fileobj(self, bucket: str, key: str, target) -> None:
        half = len(CONTENT) // 2
        target.write(CONTENT[:half])
        target.flush()
        self.halfway()
        target.write(CONTENT[half:])


class S3AtomicDownloadTest(unittest.TestCase):
    def setUp(self) -> None:
        self.uploads = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.enterContext(patch.object(provider, "UPLOAD_DIR", str(self.uploads)))
        self.bucket = Bucket()
        self.enterContext(patch.object(provider.boto3, "client", return_value=self.bucket))
        self.storage = provider.S3StorageProvider()
        self.local = Path(self.storage.get_file(STORED))
        # A request still reading the copy the first download left, such as an upload to the Files API.
        self.reader = self.enterContext(self.local.open("rb"))

    def assert_only_the_whole_copy_is_left(self) -> None:
        self.assertEqual(self.local.read_bytes(), CONTENT)
        self.assertEqual(list(self.uploads.iterdir()), [self.local])

    def test_a_reader_keeps_a_whole_file_while_it_is_downloaded_again(self) -> None:
        read = []
        self.bucket.halfway = lambda: read.append(self.reader.read())
        self.assertEqual(self.storage.get_file(STORED), str(self.local))

        self.assertEqual(read, [CONTENT])
        self.assert_only_the_whole_copy_is_left()

    def test_a_failed_download_leaves_the_local_copy_as_it_was(self) -> None:
        def fail() -> None:
            raise ClientError({"Error": {"Code": "SlowDown", "Message": "Busy"}}, "GetObject")

        self.bucket.halfway = fail
        with self.assertRaisesRegex(RuntimeError, "Error downloading file from S3"):
            self.storage.get_file(STORED)

        self.assertEqual(self.reader.read(), CONTENT)
        self.assert_only_the_whole_copy_is_left()


if __name__ == "__main__":
    unittest.main()
