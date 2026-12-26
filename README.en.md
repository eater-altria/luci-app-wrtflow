# WRTFlow for LuCI

[简体中文](README.md) · [Installation](#installation) · [Release files](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v1.0.1) · [Mobile preview](docs/phone.png)

WRTFlow shows upload and download rates, totals and traffic shares by network interface and LAN client. Pick a date range, open a client or interface to inspect its history, or export the results as CSV. The dashboard runs on the router, uses the existing LuCI login and opens no additional TCP or UDP ports. The current interface is in Simplified Chinese.

![Example data in the desktop dashboard with traffic trends, client shares and rankings](docs/overview.png)

## Installation

### 1. Check your router

Connect to your router over SSH as `root` and run these commands.

```sh
cat /etc/openwrt_release
apk --version
cat /etc/apk/arch
df -h / /tmp
```

Choose the exact architecture reported by `/etc/apk/arch`. Both packages passed installation, sampling, reboot and removal tests on ImmortalWrt 25.12.2.

| apk architecture | Download 1.0.1-r1 | Tested target |
| --- | --- | --- |
| `aarch64_generic` | [ARM64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.0.1/luci-app-wrtflow-1.0.1-r1.aarch64_generic.apk) | `armsr/armv8`, including a live router |
| `x86_64` | [x86-64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.0.1/luci-app-wrtflow-1.0.1-r1.x86_64.apk) | `x86/64` in QEMU |

Other OpenWrt-based builds need compatible apk-tools, LuCI with ucode, nftables JSON support, and kernel support for netdev ingress and egress hooks with dynamic set counters. Firmware using `opkg` cannot install these packages.

### 2. Download, verify and install

Read and run the entire block in your router's SSH shell. It checks the architecture, uses the matching file in `/tmp` if present or downloads it via the [GitHub release asset API](https://docs.github.com/en/rest/releases/assets#get-a-release-asset), verifies its SHA-256 digest and runs a dry run before installing.

These APKs are unsigned. Run this only if you trust the project. The commands use `--allow-untrusted` for the verified local file and `--no-network` to prevent apk from fetching dependencies. See the [apk manual](https://man.archlinux.org/man/apk.8.en) and [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.0.1/SHA256SUMS).

```sh
(
  set -eu
  arch="$(cat /etc/apk/arch)"
  case "$arch" in
    aarch64_generic)
      asset=945520957
      hash=eedebd8405cf336a32c1e78ad18e82520ad69095f497e8345f983fe672160ab7
      ;;
    x86_64)
      asset=945520951
      hash=deb9ea0f1d040f87890c89669a69b4d3d3cead93160d196426bb41bae269a709
      ;;
    *) echo "Unsupported apk architecture: $arch" >&2; exit 1 ;;
  esac
  pkg="luci-app-wrtflow-1.0.1-r1.$arch.apk"
  dir="$(mktemp -d /tmp/wrtflow-install.XXXXXX)"
  trap 'rm -f "$dir/$pkg"; rmdir "$dir"' EXIT
  if [ -f "/tmp/$pkg" ]; then
    cp "/tmp/$pkg" "$dir/$pkg"
  else
    wget --header='Accept: application/octet-stream' -O "$dir/$pkg" \
      "https://api.github.com/repos/eater-altria/luci-app-wrtflow/releases/assets/$asset"
  fi
  cd "$dir"
  printf '%s  %s\n' "$hash" "$pkg" | sha256sum -c -
  apk --no-network add -s --allow-untrusted "./$pkg"
  apk --no-network add --allow-untrusted "./$pkg"
  /etc/init.d/wrtflow enabled
  /etc/init.d/wrtflow running
)
```

If the download times out or returns HTTP 403, open the download link in a browser on your computer, keep the original filename and copy it to `/tmp/`. For example, run the following command on your computer for ARM64, replacing the address with your router's IP. Then run the same installation block on the router.

```sh
scp -O luci-app-wrtflow-1.0.1-r1.aarch64_generic.apk root@192.168.1.1:/tmp/
```

If verification fails, stop and check the version and architecture. Replace the incorrect file in `/tmp/` before retrying. If apk reports missing dependencies, use your firmware's matching repositories to install the missing packages. WRTFlow depends on `luci-base`, `luci-mod-status`, `ucode-mod-fs`, `nftables-json` and `kmod-nft-core`.

### 3. Open the dashboard

Sign back in to LuCI and select **Status → 流量监测**. Alternatively, append `/cgi-bin/luci/admin/status/wrtflow` to your router's management URL. Allow about ten seconds for two samples. No reboot is required. Verify the service with `/etc/init.d/wrtflow status`.

## Reading the numbers

- WAN totals include traffic from the router itself. Adding the WAN, PPPoE and physical interface totals can double-count packets.
- Client statistics cover unicast traffic crossing the configured LAN prefixes. They group IPv4 and IPv6 by MAC address. Switched traffic on the same subnet is excluded. Hardware offloading, downstream NAT and proxying can affect attribution.
- WRTFlow creates its own `netdev wrtflow` nftables table. If clients do not appear, generate some internet traffic from a client, check the logical LAN name, then inspect `nft list table netdev wrtflow`.
- Dates use the browser's time zone. The end of a custom range is exclusive. The dashboard can only show periods actually sampled.

## Storage and maintenance

Edit the `main` section of `/etc/config/wrtflow`. The `wan` and `lan` options refer to logical networks. Apply changes with `/etc/init.d/wrtflow restart`. By default the service samples every five seconds, keeps about an hour of raw samples in memory, and saves summaries every 15 minutes and on clean shutdown. Sudden power loss can discard unsaved readings.

The default history directory is `/usr/lib/wrtflow`. The default limits are 90 days and 16 MiB, with a 12 MiB free space reserve. The service can evict old data earlier under resource pressure. History and exports may contain IP addresses, MAC addresses and device names. Remove identifying data from [issue reports](https://github.com/eater-altria/luci-app-wrtflow/issues).

Back up the configuration and history directory before upgrading. Use the new release's installation instructions and checksums. To uninstall, run `apk --no-network del luci-app-wrtflow`. This removes the service, dashboard and traffic counters while keeping saved history.

## Building from source

Use Go 1.23 or newer, Node.js 22 and npm. This release used Go 1.26.12. Set `ARCH=x86_64` instead for the x86-64 build.

```sh
git clone https://github.com/eater-altria/luci-app-wrtflow.git
cd luci-app-wrtflow
npm ci
go test -race ./daemon
go vet ./daemon
npm test
export ARCH=aarch64_generic
sh tools/build.sh
```

On an isolated Linux build host with full apk-tools v3 and `apk mkpkg`, place `build/`, `package/` and `tools/` together and run the following command as root. It sets ownership under `build/root` to root and writes the package to `dist/`.

```sh
ARCH="$(cat build/arch)" sh tools/package.sh
```

Run `npm run preview` after building for a [local preview](http://127.0.0.1:33481/) with simulated data. Run `npm run test:ui` with Chrome installed to test the dashboard.

## License

[MIT](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES)
