"""Exercise the explicit fetch path without network access."""
import hashlib
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import patch


fetch = runpy.run_path(str(Path(__file__).resolve().parents[1] / 'tools/package-fetch.py'))['fetch']


class FetchTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.cache = Path(directory.name)
        self.target = self.cache / 'image'
        self.args = self.cache, 'https://example.invalid/image', hashlib.sha256(b'good').hexdigest()

    @patch('subprocess.run')
    def test_download_and_reuse(self, run):
        def download(args, check):
            self.assertTrue(check)
            self.assertEqual(args[-1], self.args[1])
            Path(args[args.index('-o') + 1]).write_bytes(b'good')
        run.side_effect = download
        fetch(*self.args)
        fetch(*self.args)
        run.assert_called_once()
        self.assertEqual(self.target.read_bytes(), b'good')

    @patch('subprocess.run')
    def test_bad_download_leaves_cache_intact(self, run):
        self.target.write_bytes(b'old')
        run.side_effect = lambda args, check: Path(args[-2]).write_bytes(b'bad')
        with self.assertRaisesRegex(SystemExit, 'SHA-256 mismatch'):
            fetch(*self.args)
        run.side_effect = subprocess.CalledProcessError(1, 'curl')
        with self.assertRaises(subprocess.CalledProcessError):
            fetch(*self.args)
        self.assertEqual(list(self.cache.iterdir()), [self.target])
        self.assertEqual(self.target.read_bytes(), b'old')


if __name__ == '__main__':
    unittest.main()
