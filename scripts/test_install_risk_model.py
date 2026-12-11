"""Installer contract tests. No network access or model downloads."""
import hashlib
import importlib.util
import io
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("installer", Path(__file__).with_name("install-risk-model.py"))
installer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(installer)

PAYLOAD = b"verified test asset"
SHA = hashlib.sha256(PAYLOAD).hexdigest()


class InstallerTests(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)
        self.target = self.root / "model.onnx"

    def install(self):
        installer.install(self.root, "dummy", "model.onnx", len(PAYLOAD), SHA)

    def test_valid_cache_does_not_contact_network(self):
        self.target.write_bytes(PAYLOAD)
        with patch.object(installer.urllib.request, "urlopen", side_effect=AssertionError("must not contact network")):
            self.install()
        self.assertEqual(self.target.read_bytes(), PAYLOAD)

    def test_success_installs_atomically_without_leftovers(self):
        with patch.object(installer.urllib.request, "urlopen", return_value=io.BytesIO(PAYLOAD)):
            self.install()
        self.assertEqual(self.target.read_bytes(), PAYLOAD)
        self.assertEqual(list(self.root.iterdir()), [self.target])

    def test_failed_download_does_not_replace_prior_asset(self):
        old = b"existing file"
        self.target.write_bytes(old)
        for wrong in (b"short", b"x" * len(PAYLOAD), PAYLOAD + b"x"):
            with self.subTest(size=len(wrong)), patch.object(installer.urllib.request, "urlopen", return_value=io.BytesIO(wrong)):
                with self.assertRaises(ValueError):
                    self.install()
            self.assertEqual(self.target.read_bytes(), old)
            self.assertEqual(list(self.root.iterdir()), [self.target])


if __name__ == "__main__":
    unittest.main()
