"""OpenWrt opkg format (gzip tar containing two gzip tar archives)."""
import gzip
import io
import os
from pathlib import Path
import sys
import tarfile

EPOCH = int(os.environ['SOURCE_DATE_EPOCH'])


def archive(entries):
    out = io.BytesIO()
    with gzip.GzipFile(fileobj=out, mode='wb', mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode='w', format=tarfile.USTAR_FORMAT) as tar:
            for path, (mode, content) in sorted(entries.items()):
                info = tarfile.TarInfo('./' + path)
                info.mode = mode
                info.mtime = EPOCH
                info.uname = info.gname = 'root'
                if content is None:
                    info.type = tarfile.DIRTYPE
                    tar.addfile(info)
                else:
                    info.size = len(content)
                    tar.addfile(info, io.BytesIO(content))
    return out.getvalue()


def hook(upgrade, normal):
    def body(script):
        return Path('package/scripts', script).read_text().split('\n', 1)[1]
    return ('''#!/bin/sh
if [ "$PKG_UPGRADE" = 1 ] || [ "$1" = upgrade ]; then
''' + body(upgrade) + 'else\n' + body(normal) + 'fi\n').encode()


def build(output, name, version, arch, deps):
    root = Path('build/root')
    data = {}
    for path in root.rglob('*'):
        key = path.relative_to(root).as_posix()
        execute = path.is_dir() or path.stat().st_mode & 0o100
        data[key] = (0o755 if execute else 0o644, None if path.is_dir() else path.read_bytes())
    size = sum(len(content or b'') for _, content in data.values())
    control = f'''Package: {name}
Version: {version}
Architecture: {arch}
Depends: {", ".join(deps.split())}
Section: luci
License: MIT
Installed-Size: {size}
Description: Home network observability for LuCI
'''
    metadata = {
        'control': (0o644, control.encode()),
        'conffiles': (0o644, b'/etc/config/wrtflow\n'),
        'postinst': (0o755, hook('post-upgrade', 'post-install')),
        'prerm': (0o755, hook('pre-upgrade', 'pre-deinstall')),
        'postrm': (0o755, Path('package/scripts/post-deinstall').read_bytes()),
    }
    Path(output).write_bytes(archive({
        'debian-binary': (0o644, b'2.0\n'),
        'control.tar.gz': (0o644, archive(metadata)),
        'data.tar.gz': (0o644, archive(data)),
    }))


if __name__ == '__main__':
    build(*sys.argv[1:])
