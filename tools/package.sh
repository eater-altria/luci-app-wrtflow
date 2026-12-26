#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
umask 022
name=luci-app-wrtflow
arch=${ARCH:-aarch64_generic}
version=${VERSION:-$(cat package/VERSION)}
test -n "$version"
format=${FORMAT:-apk}
deps='luci-base luci-mod-status ucode-mod-fs nftables-json kmod-nft-core rpcd ucode-mod-ubus'
export SOURCE_DATE_EPOCH=${SOURCE_DATE_EPOCH:-1704067200}
case "$version:$arch" in *[!A-Za-z0-9._:+~-]*|*:*:*) exit 2;; esac
case "$SOURCE_DATE_EPOCH" in *[!0-9]*) exit 2;; esac
case "$arch" in
  aarch64_generic|aarch64_cortex-*|aarch64) machine=183 ;;
  x86_64) machine=62 ;;
  *) exit 2 ;;
esac
case "$format" in apk|ipk|both) ;; *) exit 2;; esac
if [ "${PACKAGE_TEST:-0}" = 1 ]; then
  test "$format" = both || { echo 'PACKAGE_TEST requires FORMAT=both' >&2; exit 2; }
  APK_VM=1
fi
if [ ! -f build/arch ] || [ "$(cat build/arch)" != "$arch" ]; then
  echo "Run ARCH=$arch sh tools/build.sh before packaging this target." >&2
  exit 1
fi
root=build/root
exe=$root/usr/sbin/wrtflow
test -x "$exe"
test "$(od -An -tu1 -N6 "$exe" | xargs)" = "127 69 76 70 2 1"
test "$(od -An -tu1 -j18 -N2 "$exe" | xargs)" = "$machine 0"
test -s "$root/usr/share/wrtflow/index.html"
test -s "$root/etc/config/wrtflow"
test -x "$root/etc/init.d/wrtflow"
test -z "$(find "$root" ! -type d ! -type f -print)"
mkdir -p dist
out=dist
if [ -n "${PACKAGE_TEST_OUT:-}" ]; then
  # Keep both verification passes separate from old artifacts in dist/.
  printf '%s\n' "$PACKAGE_TEST_OUT" | grep -Eq '^dist/\.pair\.[A-Za-z0-9]{8}/(one|two)$' || exit 2
  test "${#PACKAGE_TEST_OUT}" -eq 23 || exit 2
  test -d "$PACKAGE_TEST_OUT" && test ! -L "$PACKAGE_TEST_OUT" && test ! -L "${PACKAGE_TEST_OUT%/*}" || exit 2
  out=$PACKAGE_TEST_OUT
fi
tmp=$(mktemp -d dist/.package.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
apkfile=$name-$version.$arch.apk
ipkfile=${name}_${version}_$arch.ipk
if [ "$format" != apk ]; then
  python3 tools/package-ipk.py "$tmp/$ipkfile" "$name" "$version" "$arch" "$deps"
fi
if [ "$format" != ipk ]; then
  if [ "${APK_VM:-0}" = 1 ] || { [ -z "${APK_TOOL:-}" ] && ! command -v apk >/dev/null; }; then
    IPK_PATH="$tmp/$ipkfile" python3 tools/package-vm.py "$tmp/$apkfile" "$name" "$version" "$arch" "$deps"
  else
    test "$(id -u)" = 0 || { echo 'Use root in a disposable Linux environment or APK_VM=1.' >&2; exit 1; }
    cp -R "$root" "$tmp/root"
    sh tools/package-apk.sh "$tmp/root" "$tmp/$apkfile" "$name" "$version" "$arch" "$deps"
  fi
fi
for file in "$tmp"/*.apk "$tmp"/*.ipk; do
  if [ -s "$file" ]; then mv -f "$file" "$out/"; fi
done
