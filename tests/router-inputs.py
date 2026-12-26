"""Offline legacy APK preflight regressions. Requires verify.sh package and legacy caches."""
import hashlib
import os
from pathlib import Path
import runpy
import tempfile
import unittest
import zlib

ROOT = Path(__file__).resolve().parents[1]
inputs = runpy.run_path(str(ROOT / 'tools/router-inputs.py'))
CURRENT = (ROOT / 'package/VERSION').read_text().strip()
LEGACY = Path(os.environ.get('PREVIOUS_DIR') or ROOT / '.work/legacy')


def old(arch):
    return f'luci-app-wrtflow-1.1.0-r3.{arch}.apk'


def stage(previous, target, data):
    path = previous / old(target)
    path.write_bytes(data)
    path.with_suffix('.apk.sha256').write_text(
        f'{hashlib.sha256(data).hexdigest()}  {path.name}\n')


def repack(raw):
    compressor = zlib.compressobj(wbits=-15)
    return b'ADBd' + compressor.compress(raw) + compressor.flush()


class RouterInputs(unittest.TestCase):
    def test_paired_digests(self):
        inputs['check'](LEGACY)
        with tempfile.TemporaryDirectory() as directory:
            previous = Path(directory)
            for arch, other in [('aarch64_generic', 'x86_64'), ('x86_64', 'aarch64_generic')]:
                opposite = (LEGACY / old(other)).read_bytes()
                stage(previous, other, opposite)
                current = (ROOT / f'dist/luci-app-wrtflow-{CURRENT}.{arch}.apk').read_bytes()
                valid = (LEGACY / old(arch)).read_bytes()
                self.assertTrue(inputs['package_identity'](current, arch, CURRENT))
                self.assertFalse(inputs['package_identity'](current, other, CURRENT))
                self.assertFalse(inputs['package_identity'](valid, arch, CURRENT))
                raw = zlib.decompress(valid[4:], -15)
                self.assertTrue(inputs['package_identity'](repack(raw), arch, '1.1.0-r3'))
                # Keep all identity strings intact but break the root reference.
                bad_root = raw[:16] + b'\xff' * 4 + raw[20:]
                metadata_end = 8 + ((int.from_bytes(raw[8:12], 'little') + 7) & ~7)
                blocks = []
                pos = metadata_end
                while pos < len(raw):
                    header = int.from_bytes(raw[pos:pos+4], 'little')
                    size = header & 0x3fffffff
                    self.assertGreater(size, 12)
                    end = pos + ((size + 7) & ~7)
                    if header >> 30 == 2:
                        blocks.append((pos, end))
                    pos = end
                self.assertEqual(pos, len(raw))
                self.assertGreater(len(blocks), 2)
                middle, after = blocks[len(blocks)//2]
                for case, data in [
                    ('only first payload', repack(raw[:blocks[0][1]])),
                    ('missing last payload', repack(raw[:blocks[-1][0]])),
                    ('missing middle payload', repack(raw[:middle] + raw[after:])),
                    ('duplicate payload', repack(raw[:middle] + raw[middle:after] + raw[middle:])),
                    ('wrong architecture', opposite),
                    ('wrong version', current),
                    ('wrong name', repack(raw.replace(b'luci-app-wrtflow', b'luci-app-unknown', 1))),
                    ('wrong revision', repack(raw.replace(b'1.1.0-r3', b'1.1.0-r2', 1))),
                    ('invalid root', repack(bad_root)),
                    ('oversize block', repack(raw[:8] + (65536).to_bytes(4, 'little') + raw[12:])),
                    ('invalid format', b'junk' + valid[4:]),
                    ('broken deflate', b'ADBd\xff'),
                    ('truncated header', valid[:12]),
                    ('metadata intact', valid[:65536]),
                    ('missing final byte', valid[:-1]),
                    ('trailing bytes', valid + b'!'),
                    ('concatenated streams', valid + valid[4:]),
                    ('recompressed partial block', repack(raw[:65536])),
                    ('missing payload', repack(raw[:metadata_end])),
                ]:
                    with self.subTest(arch=arch, case=case):
                        stage(previous, arch, data)
                        with self.assertRaisesRegex(SystemExit, f'Expected ADBd .* for {arch}'):
                            inputs['check'](previous)


if __name__ == '__main__':
    unittest.main()
