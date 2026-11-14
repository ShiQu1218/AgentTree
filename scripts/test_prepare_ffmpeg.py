import hashlib
from pathlib import Path
import runpy
import tempfile
import unittest
import zipfile

prepare = runpy.run_path(str(Path(__file__).with_name("prepare-ffmpeg.py")))["prepare"]


class BundleTest(unittest.TestCase):
    def test_verified_archive_keeps_runtime_and_notices(self):
        with tempfile.TemporaryDirectory() as directory:
            archive, output = Path(directory) / "in.zip", Path(directory) / "out.zip"
            with zipfile.ZipFile(archive, "w") as source:
                for name in ["bin/ffmpeg.exe", "LICENSE", "README.txt"]:
                    source.writestr("release/" + name, b"fixture")
            digest = hashlib.sha256(archive.read_bytes()).hexdigest()
            prepare(archive, output, expected=digest)
            with zipfile.ZipFile(output) as result:
                self.assertEqual(set(result.namelist()), {"ffmpeg.exe", "LICENSE.txt", "README.txt", "NOTICE.txt"})
            with self.assertRaises(ValueError):
                prepare(archive, output, expected="0" * 64)


if __name__ == "__main__":
    unittest.main()
