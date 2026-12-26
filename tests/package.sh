#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
case "$#:${1:-}" in
  0:) set -- aarch64_generic x86_64 ;;
  1:aarch64_generic|1:x86_64) ;;
  *) echo 'Usage: sh tests/package.sh [aarch64_generic|x86_64]' >&2; exit 2 ;;
esac
python3 tests/package-fetch.py
python3 tests/package-order.py
VERSION="$(cat package/VERSION)"
export FORMAT=both VERSION
unset PACKAGE_TEST PACKAGE_TEST_OUT
name=luci-app-wrtflow
mkdir -p dist
stage=$(mktemp -d dist/.pair.XXXXXXXX)
trap 'rm -rf "$stage"' EXIT
trap 'exit 1' HUP INT TERM
mkdir "$stage/one" "$stage/two"
for ARCH do
  export ARCH
  apk="$name-$VERSION.$ARCH.apk"
  ipk="${name}_${VERSION}_$ARCH.ipk"
  sh tools/build.sh
  PACKAGE_TEST_OUT="$stage/one" PACKAGE_TEST=1 sh tools/package.sh
  first=$(cd "$stage/one" && shasum -a 256 "$apk" "$ipk")
  sh tools/build.sh
  PACKAGE_TEST_OUT="$stage/two" APK_VM=1 sh tools/package.sh
  (cd "$stage/two" && printf '%s\n' "$first" | shasum -a 256 -c -)
  case "$ARCH" in
    aarch64_generic) other=x86_64 ;;
    x86_64) other=aarch64_generic ;;
  esac
  status=0
  reason=$(ARCH="$other" FORMAT=ipk sh tools/package.sh 2>&1) || status=$?
  if [ "$status" != 1 ] || [ "$reason" != "Run ARCH=$other sh tools/build.sh before packaging this target." ]; then
    echo "Architecture guard failed for $ARCH -> $other (exit $status)" >&2
    exit 1
  fi
  for file in "$apk" "$ipk"; do
    test -s "$stage/two/$file"
    cmp "$stage/one/$file" "$stage/two/$file"
    mv -f "$stage/two/$file" dist/
  done
  shasum -a 256 "dist/$apk" "dist/$ipk"
done
