#!/bin/sh
set -eu
if [ "${WRTFLOW_SCALE:-}" != 1 ]; then
    echo 'Set WRTFLOW_SCALE=1 to run the synthetic benchmark.' >&2
    exit 2
fi
cd "$(dirname "$0")/.."
umask 077
work=$(mktemp -d /tmp/wrtflow-scale.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
export TMPDIR="$work" GOMAXPROCS=2 GOWORK=off GOPROXY=off GOTOOLCHAIN=local
go test -c -tags wrtflow_scale -buildvcs=false -o "$work/scale.test" ./daemon
for n in 10 80 200 500; do
    if ! WRTFLOW_SCALE_DEVICES=$n "$work/scale.test" -test.run '^TestBackendScale$' -test.timeout 5m >"$work/result"; then
        cat "$work/result" >&2
        exit 1
    fi
    grep '^{.*"benchmark":"wrtflow-scale-v1",' "$work/result"
done
