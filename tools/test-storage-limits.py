"""Exercise the real boundary checks with a small Go overlay, leaving sources intact."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import re
import subprocess

root = Path(__file__).resolve().parents[1]
source = root / 'daemon/storage_dir.go'
text = source.read_text()
for name, value, limit in (('maxSegmentFiles', 49152, 8), ('maxStorageEntries', 65536, 14)):
    text, count = re.subn(rf'\b{name}\s*=\s*{value}\b', f'{name} = {limit}', text)
    if count != 1:
        raise RuntimeError(f'expected one definition of {name}')
with TemporaryDirectory() as temp:
    code = Path(temp) / 'scaled.go'
    code.write_text(text)
    overlay = Path(temp) / 'overlay.json'
    overlay.write_text(json.dumps({'Replace': {str(source): str(code)}}))
    subprocess.run(['go', 'test', '-race', '-count=1', '-v', f'-overlay={overlay}',
                    '-run', '^Test(F07Limit|BackupLimit|F17)', './daemon'], cwd=root, check=True)
