# WRTFlow 2 for LuCI

[中文](README.md) · [Migration](MIGRATION.md) · [User guide](USER_GUIDE.md) · [API](API.md) · [Verification](TEST_REPORT.md) · [Mobile preview](docs/phone.png)

WRTFlow collects traffic on an OpenWrt or ImmortalWrt router even when no browser is open. One procd service supplies all viewers. Open LuCI's **Status → 流量监测** or visit `/cgi-bin/luci/admin/status/wrtflow` after signing in. The interface and detailed guides are in Chinese.

![Dashboard rendered by the local test service with 80 synthetic devices](docs/overview.png)

## Installation and upgrades

[WRTFlow v2.0.0](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v2.0.0) ships package revision `2.0.0-r3`. Match the full architecture name from `cat /etc/apk/arch` or `opkg print-architecture`. The packages are unsigned. Verify your download against [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/SHA256SUMS) before installing.

| CPU and firmware architecture | apk-tools | opkg |
| --- | --- | --- |
| ARM64 · `aarch64_generic` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow-2.0.0-r3.aarch64_generic.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow_2.0.0-r3_aarch64_generic.ipk) |
| x86-64 · `x86_64` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow-2.0.0-r3.x86_64.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow_2.0.0-r3_x86_64.ipk) |

1. Check the firmware, free space, clock and architecture. Dependencies are `luci-base`, `luci-mod-status`, `ucode-mod-fs`, `nftables-json`, `kmod-nft-core`, `rpcd` and `ucode-mod-ubus`. Kernel modules must match the firmware.
2. Before upgrading, keep a working copy of the old package. Record a completed interval's WAN totals and coverage. Stop WRTFlow and save its UCI configuration, private state and entire history directory including hidden files off the router. Confirm the actual mount before copying any external directory.
3. Follow the [package-specific installation and rollback steps](MIGRATION.md). WRTFlow 2 preserves 1.x archives and writes to a separate active directory. If you downgrade, use the original matching settings and history. Samples collected on each branch will diverge.
4. Sign in again to refresh LuCI permissions. Read access, in-app management and UCI edits use separate grants. Confirm the WAN and LAN selection in **网络诊断**. Wait for two valid samples before judging rates. Enter the contracted line rates in **系统设置** to calculate utilization.

## Reading the dashboard

For PPPoE, Diagnostics compares the session and its underlying device over the same observed intervals. WAN totals use the session by default. Select the lower device only if it is dedicated to this line. This starts a new baseline and leaves previous totals intact. Accelerated traffic can bypass some counters. A proxy can also create a second connection that the router records separately. Keep these views separate when reconciling totals.

The **网络总览** dashboard links to devices, interfaces and history. Use **流量分析** for aligned period comparisons, rankings, billing cycles, heatmaps, bandwidth percentiles and exports. Missing samples break the curve. Estimates depend on coverage. The WAN, device, proxy, speed test and service views overlap. Never add them together. Reconciliation uses common coverage and can show a negative difference. Offloading may bypass some counters.

**网络服务** separates inbound DNAT from hairpin traffic. Enter a name, protocol, external port, backend address and backend port, or enable discovery of UCI redirects. A rule maps one external port to one backend port, which may differ. The original [relay settings](docs/relay.png) remain available for reverse proxies that create a new connection. Such rules may count the router's own requests to the same backend. They do not open ports.

**网络质量** records WAN events and supports optional ICMP, TCP, DNS, HTTP and HTTPS probes. Active testing, speed tests, remote notifications and integrations are off by default. **告警中心** handles alerts. **外部集成** offers Prometheus, MQTT / Home Assistant, Nikki, InfluxDB and event webhooks. Nikki's live connection totals can decrease when connections close.

The standard profile samples every five seconds and saves every fifteen minutes. The default active archive limit is 16 MiB. Memory and disk limits may shorten retention. Built-in backups cover traffic history only. Review [operational limits](KNOWN_LIMITATIONS.md) and [performance measurements](PERFORMANCE.md) before choosing a profile.

## Build and test

Use Node.js 22, npm, Go 1.23 or later and Python 3.9 or later on the build host. The router needs no Node.js runtime, container or external database.

```sh
npm ci
export ARCH=aarch64_generic
sh tools/build.sh
FORMAT=ipk sh tools/package.sh
```

For APK and IPK together, install `qemu-system-x86_64`, curl, bsdtar, cpio and find on the build host. Cache the [pinned images](contracts/package.md) with `python3 tools/package-fetch.py` and run `APK_VM=1 FORMAT=both sh tools/package.sh` after the build. Output goes to `dist/`. Rebuild with `ARCH=x86_64` for x86-64.

`npm run preview` starts a loopback-only demo with synthetic data. Run `sh tools/verify.sh host` with Chrome installed, CGO enabled and a C compiler on a host that supports the Go race detector. See the [test matrix](TEST_MATRIX.md) for firmware checks and reproducible builds. Never include private network identifiers, access tokens or cookies in bug reports.

[MIT license](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES)
