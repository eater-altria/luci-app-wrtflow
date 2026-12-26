#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
umask 022
export GOENV=off GOWORK=off GOFLAGS= GOAMD64=v1 GOARM64=v8.0
mkdir -p build
rm -f build/arch
case "${ARCH:-aarch64_generic}" in
  aarch64_generic|aarch64_cortex-*|aarch64) arch=arm64 ;;
  x86_64) arch=amd64 ;;
  *) echo 'Unsupported ARCH' >&2; exit 1 ;;
esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o build/wrtflow ./daemon
npm run build
test -x build/root/usr/sbin/wrtflow
printf '%s\n' "${ARCH:-aarch64_generic}" > build/arch
