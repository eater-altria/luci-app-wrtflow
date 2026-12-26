"""Check both firmware targets and paired APKs before any router guest boots."""
import argparse
import hashlib
from pathlib import Path
import runpy
import zlib

ROOT = Path(__file__).resolve().parents[1]
CURRENT = (ROOT / 'package/VERSION').read_text().strip()
RELEASE = {
    'aarch64_generic': 'b6740df781bc3b0ea34cc460b9439dfa3eb869fcda11e69346789986593bc280',
    'x86_64': 'c72999170304361f5787911a88f68d34c57f21370871e920e7a5b6b2c3c3f1eb',
}


def read_input(path):
    if not path.is_file() or path.is_symlink() or not 0 < path.stat().st_size <= 32 << 20:
        raise SystemExit(f'Missing or invalid test input: {path}')
    return path.read_bytes()


def digest(path):
    return hashlib.sha256(read_input(path)).hexdigest()


def package_identity(data, arch, version):
    # Only our ADBd packages: raw deflate, a small first ADB block, and
    # short package-info strings. Guest apk still validates the full archive.
    if not data.startswith(b'ADBd'):
        return False
    try:
        prefix = zlib.decompressobj(-15).decompress(memoryview(data)[4:], 64 << 10)
    except zlib.error:
        return False
    if not prefix.startswith(b'ADB.pckg'):
        return False
    size = int.from_bytes(prefix[8:12], 'little')
    if not 12 <= size <= len(prefix) - 8:
        return False
    adb = prefix[12:8 + size]

    def word(pos):
        return int.from_bytes(adb[pos:pos + 4], 'little')

    def object_at(pos, last):
        ref = word(pos)
        offset = ref & 0x0fffffff
        if ref >> 28 != 0xe or offset < 8 or offset % 4 or offset + 4 > len(adb):
            return None
        count = word(offset)
        return offset if count > last and offset + 4 * count <= len(adb) else None

    root = object_at(4, 1)
    info = object_at(root + 4, 5) if root else None
    if not info:
        return False
    for field, expected in [(1, b'luci-app-wrtflow'), (2, version.encode()), (5, arch.encode())]:
        ref = word(info + 4 * field)
        offset = ref & 0x0fffffff
        if ref >> 28 != 8 or adb[offset:offset + 1 + len(expected)] != bytes([len(expected)]) + expected:
            return False
    return True


def check(previous):
    manifest = ROOT / '.work/checks/current.sha256'
    if not manifest.is_file():
        raise SystemExit('Run sh tools/verify.sh package first')
    names = [f'dist/luci-app-wrtflow-{CURRENT}.{arch}.apk' for arch in RELEASE] + ['build/wrtflow']
    actual = [f'{digest(ROOT / name)}  {name}' for name in names]
    if actual != manifest.read_text().splitlines():
        raise SystemExit('Current APKs or ARM64 daemon differ from the verified package build')
    for arch, known in RELEASE.items():
        current = ROOT / f'dist/luci-app-wrtflow-{CURRENT}.{arch}.apk'
        if not package_identity(read_input(current), arch, CURRENT):
            raise SystemExit(f'Expected ADBd luci-app-wrtflow {CURRENT} for {arch}: {current}')
        path = previous / f'luci-app-wrtflow-1.1.0-r3.{arch}.apk'
        built = path.with_suffix('.apk.sha256')
        data = read_input(path)
        result = hashlib.sha256(data).hexdigest()
        if result != known and not (built.is_file() and built.read_text().splitlines() ==
                                    [f'{result}  {path.name}']):
            raise SystemExit(f'Unexpected old package for {arch}, run sh tools/verify.sh legacy')
        if not package_identity(data, arch, '1.1.0-r3'):
            raise SystemExit(f'Expected ADBd luci-app-wrtflow 1.1.0-r3 for {arch}: {path}')
    print('Both legacy and current APK pairs and ARM64 daemon verified')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--fetch-images', action='store_true')
    mode.add_argument('--previous-dir', type=Path)
    args = parser.parse_args()
    firmware = runpy.run_path(str(ROOT / 'tests/router-lifecycle.py'))['firmware']
    for arch in RELEASE:
        firmware(args.fetch_images, arch)
    if not args.fetch_images:
        check(args.previous_dir)
