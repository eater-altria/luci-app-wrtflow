"""Exercise the real boundary checks with a small Go overlay, leaving sources intact."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import os
import re
import subprocess
from go_results import BOUNDARY, DAMAGE, verify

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
    run = subprocess.run(['go', 'test', '-race', '-count=1', '-json', f'-overlay={overlay}',
                          '-run', '^Test(F07Limit|BackupLimit|F17|F18)', './daemon'],
                         cwd=root, env=dict(os.environ, GOENV='off', GOFLAGS='', GOWORK='off',
                                            GOTOOLCHAIN='local', GOPROXY='off'),
                         stdout=subprocess.PIPE, text=True, timeout=180)
    rows = run.stdout.splitlines()
    for row in map(json.loads, rows):
        if row.get('Output'):
            print(row['Output'], end='')
    run.check_returncode()
    verify(rows, BOUNDARY | DAMAGE)
