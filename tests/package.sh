#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
case "$#:${1:-}" in
  0:) set -- aarch64_generic x86_64 ;;
  1:aarch64_generic|1:x86_64) ;;
  *) echo 'Usage: sh tests/package.sh [aarch64_generic|x86_64]' >&2; exit 2 ;;
esac
python3 tests/package-fetch.py
VERSION="$(cat package/VERSION)"
export FORMAT=both VERSION
name=luci-app-wrtflow
for ARCH do
  export ARCH
  apk="dist/$name-$VERSION.$ARCH.apk"
  ipk="dist/${name}_${VERSION}_$ARCH.ipk"
  sh tools/build.sh
  PACKAGE_TEST=1 sh tools/package.sh
  first=$(shasum -a 256 "$apk" "$ipk")
  sh tools/build.sh
  APK_VM=1 sh tools/package.sh
  printf '%s\n' "$first" | shasum -a 256 -c -
  printf '%s\n' "$first"
done
case "$ARCH" in
  aarch64_generic) other=x86_64 ;;
  x86_64) other=aarch64_generic ;;
esac
if ARCH="$other" FORMAT=ipk sh tools/package.sh; then
  echo "Accepted mismatched build" >&2
  exit 1
fi
