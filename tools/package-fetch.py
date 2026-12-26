"""Explicitly populate the offline package cache using the pinned manifest."""
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile


def fetch(cache, url, sha256):
    target = cache / Path(url).name
    if target.is_file() and hashlib.sha256(target.read_bytes()).hexdigest() == sha256:
        print('Verified cached', target)
        return
    with tempfile.TemporaryDirectory(dir=cache) as directory:
        partial = Path(directory) / target.name
        subprocess.run(['curl', '--proto', '=https', '--proto-redir', '=https',
                        '-fsSL', '--retry', '2', '--max-time', '300',
                        '-o', partial, url], check=True)
        if hashlib.sha256(partial.read_bytes()).hexdigest() != sha256:
            raise SystemExit(f'SHA-256 mismatch for {url}')
        partial.replace(target)
        print('Downloaded and verified', target)


if __name__ == '__main__':
    manifest = Path(__file__).resolve().with_name('package-images.json')
    cache = manifest.parent.parent / '.work'
    cache.mkdir(exist_ok=True)
    for entry in json.loads(manifest.read_text()).values():
        fetch(cache, **entry)
