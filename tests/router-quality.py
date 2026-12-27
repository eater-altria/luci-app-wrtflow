#!/usr/bin/env python3
"""Offline regression against a disposable, NIC-less ImmortalWrt guest."""
import argparse
import gzip
import hashlib
import os
from pathlib import Path
import platform
import runpy
import shutil
import subprocess
import tarfile
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
GUEST_FILES = (
    'usr/share/ucode/luci/controller/admin/wrtflow.uc',
    'usr/share/luci/menu.d/luci-app-wrtflow.json',
    'usr/share/rpcd/acl.d/luci-app-wrtflow.json',
    'usr/libexec/rpcd/wrtflow',
)


def build(tmp):
    # Freeze local build inputs together, including in source-only distributions.
    src = tmp / 'src'
    inputs = [Path('go.mod'), Path('package/VERSION'), Path('tests/router-quality.go'),
              Path('tests/router-quality.py'), Path('tests/router-lifecycle.py')]
    inputs.extend(sorted(p.relative_to(ROOT) for p in (ROOT / 'daemon').glob('*.go')))
    inputs.extend(Path('package/root') / name for name in GUEST_FILES)
    digest = hashlib.sha256()
    for rel in inputs:
        data = (ROOT / rel).read_bytes()
        target = src / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
        digest.update(rel.as_posix().encode() + b'\0' + hashlib.sha256(data).digest())
    print('Offline source snapshot SHA256', digest.hexdigest(), flush=True)
    env = dict(os.environ, CGO_ENABLED='0', GOOS='linux', GOARCH='arm64',
               GOMAXPROCS='2', GOPROXY='off', GOSUMDB='off', GOTOOLCHAIN='local',
               GOWORK='off', GOFLAGS='', GOENV='off', GOCACHE=str(ROOT / '.work/j21-gocache'))
    with tarfile.open(tmp / 'inputs.tar', 'w', format=tarfile.USTAR_FORMAT) as disk:
        for name, target in [('wrtflow', './daemon'), ('probe-test', './tests/router-quality.go')]:
            subprocess.run(['go', 'build', '-mod=readonly', '-buildvcs=false', '-trimpath',
                            '-ldflags=-s -w', '-o', tmp / name, target], cwd=src,
                           env=env, check=True, timeout=240)
            disk.add(tmp / name, arcname=name)
        subprocess.run(['go', 'test', '-c', '-tags', 'wrtflow_ookla_guest', '-trimpath',
                        '-ldflags=-s -w', '-o', tmp / 'guest.test', './daemon'],
                       cwd=src, env=env, check=True, timeout=240)
        disk.add(tmp / 'guest.test', arcname='guest.test')
        for name in GUEST_FILES:
            disk.add(src / 'package/root' / name, arcname=name, recursive=False)
    return runpy.run_path(str(src / 'tests/router-lifecycle.py'))


def run(tmp, args):
    lifecycle = build(tmp)
    prefix = lifecycle['PREFIX']
    for name, digest in lifecycle['IMAGES'].items():
        file = args.vm_dir / name
        if not file.is_file() or hashlib.sha256(file.read_bytes()).hexdigest() != digest:
            raise RuntimeError('Missing or invalid image: ' + str(file))
    with gzip.open(args.vm_dir / (prefix + 'ext4-rootfs.img.gz')) as source:
        with (tmp / 'root.img').open('wb') as root:
            shutil.copyfileobj(source, root)
    # Reuse only the serial console and shutdown helpers. No host sockets or SLIRP.
    guest = object.__new__(lifecycle['Guest'])
    fast = platform.system() == 'Darwin' and platform.machine() == 'arm64' and not args.tcg
    command = ['qemu-system-aarch64', '-machine', 'virt,accel=' + ('hvf' if fast else 'tcg'),
               '-cpu', 'host' if fast else 'cortex-a72', '-smp', '2', '-m', '256',
               '-nodefaults', '-nic', 'none', '-display', 'none', '-monitor', 'none',
               '-serial', 'stdio', '-no-reboot', '-kernel', str(args.vm_dir / (prefix + 'kernel.bin')),
               '-append', 'console=ttyAMA0 root=/dev/vda rootwait rw wrtflow_j21=isolated',
               '-drive', 'if=virtio,format=raw,file=root.img',
               '-drive', 'if=virtio,format=raw,readonly=on,file=inputs.tar']
    guest.qemu = subprocess.Popen(command, cwd=tmp, stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    try:
        guest.until(b'Please press (Enter|ENTER)', 100)
        time.sleep(3)
        guest.send('')
        guest.until(b'root@.*#', 30)
        print(guest.shell('uname -rm; cat /etc/openwrt_release; ip addr show lo'), flush=True)
        guest.shell('grep -q 25.12.2 /etc/openwrt_release && tar xf /dev/vdb -C /tmp && '
                    'chmod 755 /tmp/usr/libexec/rpcd/wrtflow && cp -R /tmp/usr/* /usr/ && '
                    'ln -s /tmp/wrtflow /usr/sbin/wrtflow && '
                    '/etc/init.d/rpcd restart && /etc/init.d/uhttpd restart')
        # The fixture is trusted only in this guest test process. Remove it
        # before checking the real daemon and its missing-CLI state.
        print(guest.shell('/tmp/guest.test -test.v -test.run "^TestOoklaGuestFlow$" '
                          '-test.timeout 30s && test ! -e /usr/libexec/wrtflow-speedtest',
                          timeout=45), flush=True)
        guest.shell('for i in $(seq 1 20); do ubus -v list wrtflow | grep manage && exit 0; '
                    'sleep 1; done; exit 1')
        guest.shell('mkdir -p /tmp/history; /tmp/wrtflow serve -history /tmp/history/wrtflow '
                    '>/tmp/daemon.log 2>&1 </dev/null & echo $! >/tmp/daemon.pid')
        print('Testing five loopback targets for six rounds and checking missing CLI', flush=True)
        result = guest.shell('/tmp/probe-test' +
                             ' || { tail /tmp/daemon.log; exit 1; }', timeout=150)
        print(result, flush=True)
        if 'J21 PASS' not in result.splitlines():
            raise RuntimeError('Guest checks failed')
        guest.shell('kill -TERM $(cat /tmp/daemon.pid)')
    finally:
        guest.stop()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--vm-dir', type=Path, default=ROOT / '.work/vm')
    parser.add_argument('--tcg', action='store_true')
    args = parser.parse_args()
    args.vm_dir = args.vm_dir.resolve()
    (ROOT / '.work').mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='quality-', dir=ROOT / '.work') as path:
        run(Path(path), args)


if __name__ == '__main__':
    main()
