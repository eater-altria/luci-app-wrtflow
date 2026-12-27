# WRTFlow 2 for LuCI

[中文](README.md) · [Migration](MIGRATION.md) · [User guide](USER_GUIDE.md) · [API](API.md) · [Verification](TEST_REPORT.md) · [Mobile preview](docs/phone.png)

WRTFlow runs on OpenWrt and ImmortalWrt routers to continuously track home network traffic, even when no browser is open. A single procd daemon serves all viewers. After signing in to LuCI, open **Status → 流量监测** or visit `/cgi-bin/luci/admin/status/wrtflow`. The web UI and detailed documentation are currently in Chinese.

![Dashboard rendered by the local test service with 80 simulated devices](docs/overview.png)

Source build `2.0.1-r3` supports a [same-window comparison](API.md#同期外网差异) on eligible PPPoE links. Diagnostics shows the original counters alongside the IP-layer result and reports how much client traffic the router handled locally. The collector checks for padding before and after encapsulation of short packets. The release links below still point to `2.0.1-r1`.

## Installation and upgrades

[WRTFlow v2.0.1](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v2.0.1) ships as package revision `2.0.1-r1`. Match the exact architecture reported by `cat /etc/apk/arch` (apk) or `opkg print-architecture` (opkg). Because the packages are unsigned, verify your download against [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.1/SHA256SUMS) before installing.

| CPU and firmware architecture | apk-tools | opkg |
| --- | --- | --- |
| ARM64 · `aarch64_generic` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.1/luci-app-wrtflow-2.0.1-r1.aarch64_generic.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.1/luci-app-wrtflow_2.0.1-r1_aarch64_generic.ipk) |
| x86-64 · `x86_64` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.1/luci-app-wrtflow-2.0.1-r1.x86_64.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.1/luci-app-wrtflow_2.0.1-r1_x86_64.ipk) |

1. Check your firmware version, free storage, system clock, and architecture. Required dependencies are `luci-base`, `luci-mod-status`, `ucode-mod-fs`, `nftables-json`, `kmod-nft-core`, `rpcd`, and `ucode-mod-ubus`; kernel modules must match your running firmware.
2. Before upgrading from 1.x, keep a working copy of the old package and note down the WAN totals and coverage from a completed interval. Stop WRTFlow, then back up its UCI config, private state, and entire history directory (including hidden files) off the router. If your history lives on external storage, confirm the actual mount point before copying.
3. Follow the [package-specific installation and rollback steps](MIGRATION.md). WRTFlow 2 leaves 1.x archives untouched and writes to a separate active directory, so samples collected on each branch will diverge. If you ever downgrade, restore the original matching settings and history together.
4. Sign out and back into LuCI so permissions refresh—read access, in-app management, and UCI edits each use separate grants. Open **网络诊断** to confirm WAN and LAN detection, wait for at least two valid samples before reading rates, and enter your contracted line speeds in **系统设置** to calculate bandwidth utilization.

## Reading the dashboard

**Overview and analytics:** **网络总览** links directly to devices, interfaces, and history, while **流量分析** handles aligned period comparisons, rankings, billing cycles, heatmaps, bandwidth percentiles, and exports. Missing samples leave gaps in the curve rather than zeroing out, and billing estimates depend on sampling coverage. Because the WAN, device, proxy, speed test, and service views track overlapping paths of the same traffic, never add them together. Reconciliation compares only intervals with common coverage and can show a negative difference—for instance, when a proxy opens a second connection that the router records separately. Software or hardware offloading can also bypass some counters.

**PPPoE accounting:** For PPPoE links, **网络诊断** compares the PPP session interface against its underlying carrier device over the same observed intervals. WAN totals use the session interface by default; only switch to the carrier device if you know it is dedicated solely to this line. Switching starts a fresh baseline going forward and leaves previous totals intact.

**Port forwarding and relays:** **网络服务** tracks inbound DNAT and LAN hairpin traffic separately. You can enable automatic discovery of UCI redirects or add single-port rules manually (name, protocol, external port, backend address, and backend port—the two ports do not have to match). For Socat or reverse proxies that open a new connection from the router, the original LuCI [relay settings](docs/relay.png) remain available; note that those rules may also count the router's own requests to the same backend. Neither setting opens any firewall ports.

**Quality, alerts, and integrations:** **网络质量** logs passive WAN events and supports optional ICMP, TCP, DNS, HTTP, and HTTPS probes. **告警中心** handles alerts, and **外部集成** connects to Prometheus, MQTT / Home Assistant, Nikki, InfluxDB, and event webhooks—note that Nikki reports live controller connections, so its byte totals can drop when connections close. Active probes, speed tests, remote notifications, and third-party integrations are all off by default.

**Storage and profiles:** The standard profile samples every 5 seconds and saves to disk every 15 minutes, with a default active archive limit of 16 MiB; memory and disk caps can shorten actual retention. Built-in backups cover traffic history only, not configs or credentials. Check [operational limits](KNOWN_LIMITATIONS.md) and [performance measurements](PERFORMANCE.md) before tuning the profile.

## Build and test

Building from source requires Node.js 22, npm, Go 1.23+, and Python 3.9+ on the build host. The router runs a single static Go binary with bundled web assets—no Node.js runtime, container, or external database is needed.

```sh
npm ci
export ARCH=aarch64_generic
sh tools/build.sh
FORMAT=ipk sh tools/package.sh
```

To package both APK and IPK, install `qemu-system-x86_64`, `curl`, `bsdtar`, `cpio`, and `find` on the build host, cache the [pinned images](contracts/package.md) with `python3 tools/package-fetch.py`, and run `APK_VM=1 FORMAT=both sh tools/package.sh` after building. Packages are written to `dist/`. For x86-64, rebuild first with `ARCH=x86_64`.

Run `npm run preview` to start a loopback-only demo with simulated data. To run the host test suite (`sh tools/verify.sh host`), you need Chrome installed, CGO enabled, a C compiler, and a host that supports the Go race detector. See the [test matrix](TEST_MATRIX.md) for firmware checks and reproducible builds. Strip any private network identifiers, access tokens, or cookies before filing bug reports.

[MIT license](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES)
