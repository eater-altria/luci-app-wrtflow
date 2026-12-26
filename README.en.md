# WRTFlow for LuCI

[简体中文](README.md) · [Installation](#installation) · [Download v1.1.0](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v1.1.0) · [Relay accounting](#relay-accounting) · [Mobile preview](docs/phone.png)

WRTFlow shows upload and download rates, totals and traffic shares by network interface and LAN client. Pick a date range, open a client or interface to inspect its history, or export the results as CSV. The dashboard runs on the router, uses the existing LuCI login and opens no additional TCP or UDP ports. The current interface is in Simplified Chinese.

![Example data in the desktop dashboard with traffic trends, client shares and rankings](docs/overview.png)

## Installation

**New in v1.1.0** — [Relay accounting](#relay-accounting) lets you count traffic between the router and a specific backend when you use Socat or a reverse proxy. It is off by default, so upgrading preserves the existing accounting scope.

Before upgrading, [back up your configuration and history](#storage-and-maintenance). Sign out of LuCI and sign back in after installation to refresh access to the settings page.

### 1. Check your router

Connect to your router over SSH as `root` and run these commands.

```sh
cat /etc/openwrt_release
apk --version
cat /etc/apk/arch
df -h / /tmp
```

Choose the exact architecture reported by `/etc/apk/arch`. We tested installation, upgrades from 1.0.1, saving rules in LuCI, sampling, service restarts and removal on both architectures with ImmortalWrt 25.12.2.

| apk architecture | Download 1.1.0-r3 | Tested target |
| --- | --- | --- |
| `aarch64_generic` | [ARM64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.1.0/luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk) | `armsr/armv8`, including a live router |
| `x86_64` | [x86-64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.1.0/luci-app-wrtflow-1.1.0-r3.x86_64.apk) | `x86/64` in QEMU |

Other OpenWrt-based builds need compatible apk-tools, LuCI with ucode, nftables JSON support, and kernel support for netdev ingress and egress hooks with dynamic set counters. Firmware using `opkg` cannot install these packages.

### 2. Download, verify and install

Read and run the entire block in your router's SSH shell. It checks the architecture, uses the matching file in `/tmp` if present or downloads it via the [GitHub release asset API](https://docs.github.com/en/rest/releases/assets#get-a-release-asset), verifies its SHA-256 digest and runs a dry run before installing.

These APKs are unsigned. Run this only if you trust the project. The commands use `--allow-untrusted` for the verified local file and `--no-network` to prevent apk from fetching dependencies. See the [apk manual](https://man.archlinux.org/man/apk.8.en) and [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.1.0/SHA256SUMS).

```sh
(
  set -eu
  arch="$(cat /etc/apk/arch)"
  case "$arch" in
    aarch64_generic)
      asset=945792446
      hash=b6740df781bc3b0ea34cc460b9439dfa3eb869fcda11e69346789986593bc280
      ;;
    x86_64)
      asset=945792441
      hash=c72999170304361f5787911a88f68d34c57f21370871e920e7a5b6b2c3c3f1eb
      ;;
    *) echo "Unsupported apk architecture: $arch" >&2; exit 1 ;;
  esac
  pkg="luci-app-wrtflow-1.1.0-r3.$arch.apk"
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
scp -O luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk root@192.168.1.1:/tmp/
```

If verification fails, stop and check the version and architecture. Replace the incorrect file in `/tmp/` before retrying. If apk reports missing dependencies, use your firmware's matching repositories to install the missing packages. WRTFlow depends on `luci-base`, `luci-mod-status`, `ucode-mod-fs`, `nftables-json` and `kmod-nft-core`.

### 3. Open the dashboard

Sign back in to LuCI and select **Status → 流量监测**. Alternatively, append `/cgi-bin/luci/admin/status/wrtflow` to your router's management URL. Allow about ten seconds for two samples. No reboot is required. Verify the service with `/etc/init.d/wrtflow status`.

## Reading the numbers

- WAN totals include traffic from the router itself. Adding the WAN, PPPoE and physical interface totals can double-count packets.
- Client statistics cover unicast traffic crossing the configured LAN prefixes. They group IPv4 and IPv6 by MAC address. Switched traffic on the same subnet is excluded. Hardware offloading, downstream NAT and proxying can affect attribution.
- WRTFlow creates its own `netdev wrtflow` nftables table. If clients do not appear, generate some internet traffic from a client, check the logical LAN name, then inspect `nft list table netdev wrtflow`.
- Dates use the browser's time zone. The end of a custom range is exclusive. The dashboard can only show periods actually sampled.

## Relay accounting

When Socat or a reverse proxy on the router opens a new connection to a LAN service, the service sees the router's LAN address as its peer. By default WRTFlow excludes this traffic. In 1.1.0, open **流量监测 → 统计说明 → 设置转发计量**, add a rule, then save and apply. Return to **统计说明** to see active rules. This changes client accounting only. It leaves firewall policy, forwarding and WAN totals unchanged.

Use the **backend IP, protocol and listening port**. If public TCP ports 443 and 8443 both lead to `192.168.1.50:8443`, add just one TCP rule for port 8443. Add a separate UDP rule if needed.

![LuCI relay settings with one TCP rule and one UDP rule for the same backend](docs/relay.png)

If settings are read-only or return HTTP 403 after an upgrade, sign out of LuCI and sign back in. Viewing requires read access to `luci-app-wrtflow`. Editing also requires write access to `luci-app-wrtflow-config`.

Alternatively, add the following TCP rule to `/etc/config/wrtflow` and restart the service with `/etc/init.d/wrtflow restart`.

```uci
config relay
    option enabled '1'
    option ip '192.168.1.50'
    option proto 'tcp'
    option port '8443'
```

- Use an IPv4 or IPv6 unicast address on a subnet of the selected LAN interface. WRTFlow accepts up to 32 distinct rules, merges duplicates and skips invalid or off-LAN targets.
- Downloads count bytes the service receives from the router. Uploads count bytes it sends back. Direct requests from the router to the same service also count. Other LAN transfers remain excluded. DNAT traffic that preserves the external peer already counts under normal rules.
- Traffic leaving through a separate container interface is attributed to the MAC visible on the LAN. Rules apply prospectively. They cannot recover earlier traffic.

## Storage and maintenance

Edit the `main` section of `/etc/config/wrtflow`. The `wan` and `lan` options refer to logical networks. Apply changes with `/etc/init.d/wrtflow restart`. By default the service samples every five seconds, keeps about an hour of raw samples in memory, and saves summaries every 15 minutes and on clean shutdown. Sudden power loss can discard unsaved readings.

The default history directory is `/usr/lib/wrtflow`. The default limits are 90 days and 16 MiB, with a 12 MiB free space reserve. The service can evict old data earlier under resource pressure. History and exports may contain IP addresses, MAC addresses and device names. Remove identifying data from [issue reports](https://github.com/eater-altria/luci-app-wrtflow/issues).

Back up the configuration and history directory before upgrading. Use the new release's installation instructions and checksums. To uninstall, run `apk --no-network del luci-app-wrtflow`. This removes the service, dashboard and traffic counters while keeping saved history.

## Building from source

Use Go 1.23 or newer, Node.js 22 and npm. This release used Go 1.26.12. Set `ARCH=x86_64` instead for the x86-64 build.

```sh
git clone --branch v1.1.0 --depth 1 https://github.com/eater-altria/luci-app-wrtflow.git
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
