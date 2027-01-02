"""Regression: app-only macOS archives must carry exact outer runtime notices."""
import hashlib
import importlib.util
from pathlib import Path
import tempfile
import unittest

spec=importlib.util.spec_from_file_location("packager",Path(__file__).with_name("package-desktop.py"))
packager=importlib.util.module_from_spec(spec)
spec.loader.exec_module(packager)

class Notices(unittest.TestCase):
    def test_bundle_only(self):
        with tempfile.TemporaryDirectory() as folder:
            distro=Path(folder)
            notices=distro/"Archway AI.app/Contents/Resources/archway-notices"
            notices.mkdir(parents=True)
            for name in ("LICENSE","LICENSES.chromium.html"):
                (distro/name).write_bytes(name.encode())
            hashes=packager.copy_runtime_notices(distro,notices)
            for name,expected in hashes.items():
                self.assertEqual((notices/name).read_bytes(),name.encode())
                self.assertEqual(expected,hashlib.sha256(name.encode()).hexdigest())
            (distro/"LICENSE").unlink()
            with self.assertRaises(RuntimeError):
                packager.copy_runtime_notices(distro,notices)

if __name__=="__main__":
    unittest.main()
