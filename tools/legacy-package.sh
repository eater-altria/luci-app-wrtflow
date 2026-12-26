#!/bin/sh
# Local upgrade fixture only. Never publish this unsigned rebuild.
set -eu
umask 022
root=$(CDPATH='' cd "$(dirname "$0")/.." && pwd -P)
rev=8339e9c5665723d80cf971588b6779d4198e20be
out="$root/.work/legacy"
arch=${ARCH:-aarch64_generic}
case "$arch" in
  aarch64_generic) machine=183 ;;
  x86_64) machine=62 ;;
  *) echo 'Expected ARCH=aarch64_generic or ARCH=x86_64' >&2; exit 2 ;;
esac
file="luci-app-wrtflow-1.1.0-r3.$arch.apk"
case $# in
  0) source_dir= ;;
  1) source_dir=$(CDPATH='' cd "$1" && pwd -P) ;;
  *) echo "Usage: $0 [original-source-directory]" >&2; exit 2 ;;
esac
mkdir -p "$out"
tmp=$(mktemp -d "$out/.build.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
cd "$tmp"
if [ -z "$source_dir" ]; then
  GIT_NO_LAZY_FETCH=1 git -C "$root" archive --format=tar -o "$tmp/source.tar" "$rev" \
    daemon package web go.mod package.json package-lock.json tools/build.sh tools/build-web.mjs tools/package.sh
  tar xf source.tar
else
  mkdir tools
  cp -R "$source_dir/daemon" "$source_dir/package" "$source_dir/web" .
  cp "$source_dir/go.mod" "$source_dir/package.json" "$source_dir/package-lock.json" .
  cp "$source_dir/tools/build.sh" "$source_dir/tools/build-web.mjs" "$source_dir/tools/package.sh" tools/
fi

# Pin the same files in a source export without access to the original Git object.
python3 - "$root" <<'PY'
import hashlib
import json
import sys
from pathlib import Path

digest = hashlib.sha256()
inputs = 'daemon package web go.mod package.json package-lock.json tools'.split()
for path in sorted(p for key in inputs for p in [Path(key), *Path(key).rglob('*')]):
    if path.is_symlink() or not (path.is_file() or path.is_dir()):
        raise SystemExit(f'Invalid source entry: {path}')
    if path.is_file():
        sha = hashlib.sha256(path.read_bytes()).hexdigest()
        digest.update(f'{path}:{path.stat().st_mode & 0o111}:{sha}\n'.encode())
if digest.hexdigest() != 'a605b90f0c90b4f29a3f8fc8a3262b181645414af6a55d8cf0d782524e832053':
    raise SystemExit('Expected original 8339e9c source files and executable bits')

root = Path(sys.argv[1])
images = json.loads((root / 'tools/package-images.json').read_text())
Path('.work').mkdir()
for role in ('mini', 'iso'):
    filename = Path(images[role]['url']).name
    (Path('.work') / filename).symlink_to(root / '.work' / filename)
PY
ln -s "$root/node_modules" node_modules
node <<'JS'
const lock = require('./package-lock.json')
for (const name of ['esbuild', 'lucide-static']) {
  if (require('./node_modules/' + name + '/package.json').version !== lock.packages['node_modules/' + name].version)
    throw new Error('Expected locked ' + name)
}
JS
export GOTOOLCHAIN=local GOPROXY=off GOENV=off GOWORK=off GOFLAGS= GOARM64=v8.0 GOAMD64=v1
export GOCACHE="$root/.work/gocache" npm_config_offline=true npm_config_update_notifier=false
export npm_config_cache="$tmp/npm-cache" SOURCE_DATE_EPOCH=1704067200
ARCH="$arch" sh tools/build.sh
test "$(cat build/arch)" = "$arch"
python3 - "$arch" "$machine" <<'PY'
import sys

with open('build/root/usr/sbin/wrtflow', 'rb') as binary:
    header = binary.read(64)
if (len(header) != 64 or header[:7] != b'\x7fELF\x02\x01\x01'
        or int.from_bytes(header[18:20], 'little') != int(sys.argv[2])):
    raise SystemExit(f'Expected a little-endian ELF64 executable for {sys.argv[1]}')
PY

# The VM copies package/scripts independently of build/root. Run the original
# mkpkg invocation there, without inheriting any new hooks or dependencies.
cp "$root/tools/package-vm-init.sh" tools/
cp tools/package.sh package/scripts/legacy-mkpkg
cat >tools/package-apk.sh <<'GUEST'
#!/bin/sh
set -eu
mkdir tools build
mv package/scripts/legacy-mkpkg tools/package.sh
mv "$1" build/root
echo "$5" >build/arch
find build/root -exec touch -d "@$SOURCE_DATE_EPOCH" {} +
ARCH="$5" VERSION="$4" sh tools/package.sh
mv "dist/$3-$4.$5.apk" "$2"
apk --no-network --allow-untrusted verify "$2"
mkdir check
apk --no-network --allow-untrusted extract --destination check "$2"
diff -r build/root check
GUEST
PACKAGE_TEST=0 python3 "$root/tools/package-vm.py" "$file" luci-app-wrtflow 1.1.0-r3 "$arch" ''
mv -f "$file" "$out/$file"
(cd "$out" && shasum -a 256 "$file" >"$tmp/verified" && mv "$tmp/verified" "$file.sha256")
cat "$out/$file.sha256"
