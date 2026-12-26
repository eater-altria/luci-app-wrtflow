#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
# Run as root on a build host with full apk-tools v3 (or in a disposable VM).
# The staging tree must be owned by root. mkpkg never runs on the live router.
apktool="${APK_TOOL:-apk}"
name=luci-app-wrtflow
arch="${ARCH:-aarch64_generic}"
version="${VERSION:-1.1.0-r3}"
umask 022
if [ ! -f build/arch ] || [ "$(cat build/arch)" != "$arch" ]; then
  echo "Run ARCH=$arch sh tools/build.sh before packaging this target." >&2
  exit 1
fi
test -x build/root/usr/sbin/wrtflow
test -s build/root/usr/share/wrtflow/index.html
test -x build/root/etc/init.d/wrtflow
test "$(id -u)" = 0 || { echo 'Run mkpkg in a root-owned build environment or fakeroot.' >&2; exit 1; }
chown -R 0:0 build/root
mkdir -p dist
"$apktool" mkpkg \
  --info name:"$name" --info version:"$version" --info arch:"$arch" \
  --info description:"Per-interface and per-client traffic monitor for LuCI" \
  --info license:MIT --info depends:"luci-base luci-mod-status ucode-mod-fs nftables-json kmod-nft-core" \
  --script post-install:package/scripts/post-install \
  --script pre-upgrade:package/scripts/pre-upgrade \
  --script post-upgrade:package/scripts/post-upgrade \
  --script pre-deinstall:package/scripts/pre-deinstall \
  --files build/root --output "dist/$name-$version.$arch.apk"
