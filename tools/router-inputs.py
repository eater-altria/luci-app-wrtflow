"""Check both firmware targets and paired APKs before any router guest boots."""
import argparse
import hashlib
from pathlib import Path
import runpy

ROOT = Path(__file__).resolve().parents[1]
RELEASE = {
    'aarch64_generic': 'b6740df781bc3b0ea34cc460b9439dfa3eb869fcda11e69346789986593bc280',
    'x86_64': 'c72999170304361f5787911a88f68d34c57f21370871e920e7a5b6b2c3c3f1eb',
}


def digest(path):
    if not path.is_file() or path.is_symlink() or not 0 < path.stat().st_size <= 32 << 20:
        raise SystemExit(f'Missing or invalid test input: {path}')
    return hashlib.sha256(path.read_bytes()).hexdigest()


def check(previous):
    manifest = ROOT / '.work/checks/current.sha256'
    if not manifest.is_file():
        raise SystemExit('Run sh tools/verify.sh package first')
    names = [f'dist/luci-app-wrtflow-2.0.0-r1.{arch}.apk' for arch in RELEASE] + ['build/wrtflow']
    actual = [f'{digest(ROOT / name)}  {name}' for name in names]
    if actual != manifest.read_text().splitlines():
        raise SystemExit('Current APKs or ARM64 daemon differ from the verified package build')
    for arch, known in RELEASE.items():
        path = previous / f'luci-app-wrtflow-1.1.0-r3.{arch}.apk'
        built = path.with_suffix('.apk.sha256')
        result = digest(path)
        if result != known and not (built.is_file() and built.read_text().splitlines() ==
                                    [f'{result}  {path.name}']):
            raise SystemExit(f'Unexpected old package for {arch}, run sh tools/verify.sh legacy')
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
