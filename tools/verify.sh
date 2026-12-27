#!/bin/sh
# Use an isolated checkout. No SSH, firmware download or external service.
set -eu
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off GOENV=off GOFLAGS='' PYTHONDONTWRITEBYTECODE=1
export GOMAXPROCS="${GOMAXPROCS:-4}"
mkdir -p .work/checks

backend() {
    go vet -tags wrtflow_integration ./...
    go test -race -count=1 -tags wrtflow_integration -list '^Test' ./daemon >.work/checks/go.list
    if ! go test -json -race -tags wrtflow_integration -timeout 360s -count=1 ./... >.work/checks/go.jsonl; then
        grep -E '"Action":"fail"|--- FAIL:|WARNING: DATA RACE' .work/checks/go.jsonl >&2 || :
        exit 1
    fi
    python3 tools/go_results.py
    python3 tools/test-storage-limits.py
    go run -race tests/router-quality.go --self-test
    python3 tests/router-minor-checks.py
    python3 tests/router-network-checks.py
    python3 tests/router-pppoe-checks.py
    python3 tests/router-reconcile-checks.py
    sh -n tests/router-pppoe.sh
    python3 tests/router-transport-checks.py
    python3 tests/router-transport-fixed.py
    python3 tests/router-transport-http-checks.py
    case "$(uname -s)" in
        Darwin) python3 tests/router-host-queue-checks.py ;;
    esac
    go test -race tests/router-http-client.go tests/router-http-client_test.go
}

browser() {
    npm test
    npm run test:features
    node --test --test-concurrency=2 tests/preferences.mjs tests/chart-inspection.mjs \
        tests/chart-gestures.mjs tests/panels-r2.mjs
    npm run test:ui
    FULL_AXE=1 REVIEW_CONTRAST=1 QUICK=0 npm run test:platform
    node tests/shell-history.mjs
    node tests/browser-benchmark.mjs
}

packages() {
    sh tests/package.sh
    ARCH=aarch64_generic sh tools/build.sh
    revision="$(cat package/VERSION)"
    shasum -a 256 "dist/luci-app-wrtflow-$revision.aarch64_generic.apk" \
        "dist/luci-app-wrtflow-$revision.x86_64.apk" build/wrtflow >.work/checks/current.sha256
}

routers() {
    # All guest commands require pre-verified local images and local packages.
    test "$(cat build/arch)" = aarch64_generic
    previous="${PREVIOUS_DIR:-.work/legacy}"
    python3 tools/router-inputs.py --previous-dir "$previous"
    PREVIOUS_DIR="$previous" python3 tests/router-inputs.py
    python3 tests/router-lifecycle.py --ram 256
    python3 tests/router-lifecycle.py --ram 256 --upgrade --reboot \
        --previous "$previous/luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk"
    python3 tests/router-transport.py --ram 256
    python3 tests/router-transport-sessions.py --ram 256
    python3 tests/router-transport-http.py --ram 256
    python3 tests/router-network.py --images .work/vm --daemon build/wrtflow
    python3 tests/router-network.py --images .work/vm --daemon build/wrtflow --software-offload
    python3 tests/router-network.py --images .work/vm --daemon build/wrtflow --exclude-guest
    python3 tests/router-pppoe.py --run --images .work/vm --daemon build/wrtflow
    python3 tests/router-reconcile.py --run --images .work/vm --daemon build/wrtflow
    python3 tests/router-quality.py --vm-dir .work/vm
    python3 tests/router-lifecycle.py --arch x86_64 --ram 256
    python3 tests/router-lifecycle.py --arch x86_64 --ram 256 --upgrade --reboot \
        --previous "$previous/luci-app-wrtflow-1.1.0-r3.x86_64.apk"
}

minor_pair() {
    for arch in aarch64_generic x86_64; do
        python3 tests/router-minor.py --arch "$arch" --ram 256 \
            --legacy "${PREVIOUS_DIR:-.work/legacy}/luci-app-wrtflow-1.1.0-r3.$arch.apk" \
            --previous-version "$1" --previous "$2/luci-app-wrtflow-$1.$arch.apk" \
            --current "dist/luci-app-wrtflow-$revision.$arch.apk"
    done
}

minor() {
    revision="$(cat package/VERSION)"
    minor_pair 2.0.0-r1 "${R1_DIR:-dist}"
    if [ -n "${R2_DIR:-}" ]; then minor_pair 2.0.0-r2 "$R2_DIR"; fi
    if [ -n "${PATCH1_DIR:-}" ]; then minor_pair 2.0.1-r1 "$PATCH1_DIR"; fi
    if [ -n "${PATCH2_DIR:-}" ]; then minor_pair 2.0.1-r2 "$PATCH2_DIR"; fi
    if [ -n "${PATCH3_DIR:-}" ]; then minor_pair 2.0.1-r3 "$PATCH3_DIR"; fi
    if [ -n "${V210_DIR:-}" ]; then minor_pair 2.1.0-r1 "$V210_DIR"; fi
    if [ -n "${V203_DIR:-}" ]; then minor_pair 2.0.3-r1 "$V203_DIR"; fi
    if [ -n "${V202_DIR:-}" ]; then minor_pair 2.0.2-r1 "$V202_DIR"; fi
}

ha() {
    "${HA_PYTHON:-python3}" -I -B tests/home-assistant.py
}

benchmarks() {
    go test ./daemon -run '^$' -bench '^Benchmark90DayQuery$' -benchmem -count=3
    go test ./daemon -run '^$' -bench '^Benchmark(F07Idle|F07Active|StorageQuarterHourCheckpoints)$' -benchmem -benchtime=10x
    WRTFLOW_SCALE=1 sh tools/scale-benchmark.sh >.work/checks/scale.jsonl
    cat .work/checks/scale.jsonl
    npm run build
    GOMAXPROCS=2 node tools/browser-benchmark.mjs
}

case "${1:-host}" in
    backend) backend ;;
    browser) browser ;;
    host) backend; browser ;;
    package) packages ;;
    legacy) ARCH=aarch64_generic sh tools/legacy-package.sh; ARCH=x86_64 sh tools/legacy-package.sh ;;
    router) routers ;;
    minor) minor ;;
    ha) ha ;;
    bench) benchmarks ;;
    all)
        backend; browser; packages; routers
        if [ -n "${R1_DIR:-}${R2_DIR:-}${PATCH1_DIR:-}${PATCH2_DIR:-}${PATCH3_DIR:-}${V202_DIR:-}${V203_DIR:-}${V210_DIR:-}" ]; then minor; fi
        if [ -n "${HA_PYTHON:-}" ]; then ha; fi
        benchmarks ;;
    *) echo "Usage: $0 [host|backend|browser|package|legacy|router|minor|ha|bench|all]" >&2; exit 2 ;;
esac
