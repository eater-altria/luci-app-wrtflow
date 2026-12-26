"""Build in a fresh, networkless Alpine initramfs with a single scratch disk."""
import hashlib
import json
import secrets
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

cache = Path('.work').resolve()
images = json.loads(Path(__file__).with_name('package-images.json').read_text())


def checked_image(role):
    entry = images[role]
    path = cache / Path(entry['url']).name
    if not path.is_file() or hashlib.sha256(path.read_bytes()).hexdigest() != entry['sha256']:
        sys.exit(f'Missing or invalid {path}, run python3 tools/package-fetch.py')
    return path


def run(*args, **kwargs):
    subprocess.run(args, check=True, **kwargs)


def build(work, output, name, version, arch, deps):
    mini, iso = checked_image('mini'), checked_image('iso')
    token = secrets.token_hex(16)
    tar = shutil.which('bsdtar') or 'tar'
    root = work / 'fs'
    root.mkdir()
    run(tar, 'xf', iso, 'boot/vmlinuz-virt', 'boot/initramfs-virt', cwd=work)
    run(tar, 'xf', mini, cwd=root)
    run(tar, 'xf', work / 'boot/initramfs-virt', '*virtio_blk.ko', cwd=root)
    (root / '.wrtflow-guest').write_text('apk-' + token)
    shutil.copytree('build/root', root / 'stage')
    shutil.copytree('package/scripts', root / 'package/scripts')
    shutil.copyfile('tools/package-apk.sh', root / 'make.sh')
    for key, value in dict(name=name, version=version, arch=arch, deps=deps,
                           epoch=os.environ['SOURCE_DATE_EPOCH']).items():
        (root / key).write_text(value)
    shutil.copyfile('tools/package-vm-init.sh', root / 'init')
    (root / 'init').chmod(0o755)
    if os.environ.get('PACKAGE_TEST') == '1':
        shutil.copyfile('tests/package-apk.sh', root / 'test.sh')
        shutil.copyfile('tests/package-ipk.sh', root / 'opkg-test.sh')
        shutil.copyfile(checked_image('openwrt'), root / 'openwrt.tgz')
        shutil.copyfile(os.environ['IPK_PATH'], root / 'current.ipk')
        run(sys.executable, 'tools/package-ipk.py', root / 'old.ipk',
            name, '1.1.0-r3', arch, deps)
    with (work / 'initrd').open('wb') as stream:
        files = subprocess.check_output(['find', '.', '-print0'], cwd=root)
        run('cpio', '-0', '-o', '-H', 'newc', cwd=root, input=files, stdout=stream)
    disk = work / 'disk'
    with disk.open('wb') as file:
        file.truncate(64 << 20)
    run('qemu-system-x86_64', '-accel', 'tcg', '-cpu', 'max', '-m', '512',
        '-nic', 'none', '-display', 'none', '-serial', 'stdio', '-monitor', 'none',
        '-no-reboot', '-kernel', 'boot/vmlinuz-virt', '-initrd', 'initrd',
        '-drive', 'file=disk,format=raw,if=virtio', '-append', f'quiet console=ttyS0 panic=1 WRTFLOW_VM={token}',
        cwd=work, timeout=120)
    with disk.open('rb') as file:
        header = file.read(512).split(b'\n')[0].split()
        if len(header) != 2:
            sys.exit('Guest did not complete packaging')
        data = file.read(int(header[0]))
        if not data.startswith(b'ADB') or hashlib.sha256(data).hexdigest().encode() != header[1]:
            sys.exit('Invalid guest output')
        Path(output).write_bytes(data)


if __name__ == '__main__':
    cache.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=cache) as directory:
        build(Path(directory), *sys.argv[1:])
