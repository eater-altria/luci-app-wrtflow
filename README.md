# WRTFlow · LuCI 流量监测

[安装](#安装) · [下载 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v1.0.1) · [手机深色预览](docs/phone.png) · [English](README.en.md)

WRTFlow 可以帮你查清这个月用了多少流量、哪台设备正在上传、哪张网卡在某个时段出现了峰值。它在路由器上采集数据，通过 LuCI 登录，在独立页面显示上下行折线图、终端占比和排行。支持自选时间范围、CSV 导出和深色模式，无需开放新端口。

![WRTFlow 桌面预览，使用示例数据展示上传下载曲线、终端占比和排行](docs/overview.png)

## 安装

### 1. 确认固件与架构

通过 SSH 以 `root` 登录路由器，执行以下命令。

```sh
cat /etc/openwrt_release
apk --version
cat /etc/apk/arch
df -h / /tmp
```

下表中的两个包都在 ImmortalWrt 25.12.2 上验证过安装、采样、重启和卸载。按 `/etc/apk/arch` 的完整输出选包，不能只看 CPU 型号。

| apk 架构 | 1.0.1-r1 安装包 | 验证环境 |
| --- | --- | --- |
| `aarch64_generic` | [下载 ARM64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.0.1/luci-app-wrtflow-1.0.1-r1.aarch64_generic.apk) | `armsr/armv8`，含实际运行的路由器 |
| `x86_64` | [下载 x86-64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.0.1/luci-app-wrtflow-1.0.1-r1.x86_64.apk) | `x86/64`，QEMU 虚拟机 |

其他 OpenWrt 系固件需要兼容的 apk-tools、LuCI ucode 和 nftables。终端计数还依赖内核的 netdev 入口、出口及动态集合计数器。**使用 `opkg` 的固件无法安装这些 APK。** 架构不匹配时请勿强制安装。

### 2. 下载、校验并安装

把下面的整段命令粘贴到路由器的 SSH 终端。它会选择安装包，优先读取 `/tmp` 下同名的文件，否则通过 [GitHub 发布附件接口](https://docs.github.com/en/rest/releases/assets#get-a-release-asset) 下载。核对 SHA-256 并通过安装预演后才会安装。无需重启路由器。

发布包未签名。仅在信任本项目时执行这段命令。`--allow-untrusted` 仅用于已校验的本地文件，`--no-network` 让 apk 使用现有依赖。可查阅 [apk 参数说明](https://man.archlinux.org/man/apk.8.en) 和 [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.0.1/SHA256SUMS)。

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

**路由器无法直连 GitHub 时**，在电脑上下载对应的 APK，保留原文件名，用 SCP 上传至路由器的 `/tmp/`，再在路由器上执行同一段安装命令。以下命令在电脑上运行，以 ARM64 为例，地址请替换成你的路由器地址。

```sh
scp -O luci-app-wrtflow-1.0.1-r1.aarch64_generic.apk root@192.168.1.1:/tmp/
```

### 3. 打开面板

重新登录 LuCI，选择 **状态 → 流量监测**。也可以在路由器管理地址后加 `/cgi-bin/luci/admin/status/wrtflow`。首次打开请等约 10 秒，产生两次采样后就能看到曲线。只有安装后实际采集的时段才有记录。

服务由 procd 管理，默认开机自启。页面和数据接口沿用 LuCI 会话和读取权限，采集器通过私有 Unix 套接字提供数据。截图使用本地生成的示例数据。

### 安装排查

| 现象 | 处理方法 |
| --- | --- |
| 下载超时或出现 HTTP 403 | 使用上面的 SCP 方法离线安装。部分固件自带的 `wget` 在访问 GitHub 网页下载链接时会超时，请在电脑浏览器中打开表格里的链接。 |
| `sha256sum` 报 `FAILED` | 停止安装。检查版本和架构，移走 `/tmp` 下的错误文件，重新下载。 |
| apk 提示依赖缺失 | 核对固件源后执行 `apk update`，再用 `apk add` 安装缺失的依赖。依赖列表见下文。 |
| 登录后没有菜单 | 重新登录并刷新页面，检查 LuCI 账号权限和 `/etc/init.d/wrtflow status`。 |
| 有网卡数据，终端列表为空 | 让一台终端访问外网，检查 LAN 逻辑网络名，并执行 `nft list table netdev wrtflow`。仅在同一网段互传不会产生外网记录。 |

软件包依赖 `luci-base`、`luci-mod-status`、`ucode-mod-fs`、`nftables-json` 和 `kmod-nft-core`。若内核模块与固件版本不匹配，请使用对应固件的包源。离线安装时可能出现 `opening from cache` 警告，可通过 `/etc/init.d/wrtflow status` 确认服务是否为 `running`。

## 怎么看

- **查当月用量**　进入「网络总览 → 自定时段 → 本月」。顶部显示下载、上传和合计。
- **查谁在占用带宽**　进入「终端设备」，按上传或下载排序。点设备名称查看它的曲线和上下行占比。搜索支持名称、IP 和 MAC。
- **查某张网卡**　在「网络接口」里点接口名。也可以直接点桌面侧栏的快捷入口。接口和终端均可单独选时段。
- **查峰值和历史**　「实时」显示近 10 分钟。另有近 1 小时、今天、近 7 天、近 30 天和自定起止时间。日期采用浏览器时区，结束时刻不计入区间。点曲线、移动鼠标或用方向键查看单个时段。右上角可切换传输速率和分时流量。
- **导出**　「导出」可保存当前趋势、终端清单或网卡清单。CSV 以字节为单位，趋势另含每段的有效采样秒数。导出清单包含本地设备信息，请妥善保管。暂停刷新不影响后台采集。

## 如何计量

| 视图 | 数据来源 | 需要注意 |
| --- | --- | --- |
| 外网总量 | 从 ubus 确定逻辑 WAN 的三层接口，读取内核收发字节差值 | 包含路由器自身流量。PPPoE 与底层物理口会看到部分相同的流量，不能把多张网卡直接相加。 |
| 网卡 | `/proc/net/dev` 中可识别的接口，排除回环口 | WAN 和其他接口按接收为下载、发送为上传。LAN 桥及其成员口按终端视角反向显示。 |
| 终端 | 在所选 LAN 的入口和出口按 MAC 与 IP 计数，再按 MAC 汇总 IPv4 和 IPv6 | 统计与所选 LAN 本地前缀以外通信的单播流量。排除同网段互传，交换机内部直通的流量也不可见。多个路由网段、代理、转发、隧道及协议开销会使终端总量与 WAN 不同。 |
| 终端占比 | 分母为选定方向的全部终端流量 | 超过 5 台时展示前 4 台和其余合计。搜索只筛选表格，分母保持不变。 |

终端名称优先采用静态租约，再取 DHCP 主机名。随机 MAC、下游 NAT 或代理会影响归属。软件流量卸载开启时已做穿透测试。硬件卸载或厂商加速路径可能让部分包绕过内核计数。插件不自动改动卸载、代理和转发配置。

插件创建独立的 `table netdev wrtflow`，通过计数规则观察流量，不写入 fw4 或 Nikki 的链。每个地址集合最多容纳 1,024 项，空闲 30 分钟后过期。计数表不可用时页面会给出提示，网卡采样可以继续工作。技术参考见 [Linux 流量卸载路径](https://docs.kernel.org/networking/nf_flowtable.html) 和 [nftables 手册](https://netfilter.org/projects/nftables/manpage.html)。

## 存储与运维

默认每 5 秒采样一次，内存保留约 1 小时的原始采样。每 15 分钟及正常停止时写入分钟汇总。较旧数据按 15 分钟汇总。重启后恢复已保存的历史，分钟内的部分时段按覆盖比例分摊字节。意外断电可能丢失上次保存之后的采样。没有采样的时段不会补造历史数据。

配置文件为 `/etc/config/wrtflow`，节名为 `main`。历史含 IP、MAC、设备名称和流量统计，不存储包内容。默认最多保留 90 天、16 MiB，文件系统预留 12 MiB。达到容量、内存或记录数上限时可能提前淘汰较旧记录。可在「统计说明」中查看首条记录、最近保存时间和磁盘占用。

| 选项 | 默认值 | 用途 |
| --- | --- | --- |
| `wan`、`lan` | `wan`、`lan` | UCI 逻辑网络名，各选一个。其他网卡仍会出现在接口列表。 |
| `days` | `90` | 1 至 90 天 |
| `limit` | `16` | 历史文件上限，1 至 128 MiB |
| `history` | `/usr/lib/wrtflow` | 私有目录，路径必须以 `/wrtflow` 结尾，可位于 `/usr/lib`、`/mnt`、`/etc` 或 `/tmp` 下。`/tmp` 中的数据会在重启后消失。 |

排查时可执行以下只读命令。诊断输出可能包含设备信息。

```sh
uci show wrtflow
/etc/init.d/wrtflow status
logread -e wrtflow
nft list table netdev wrtflow
wrtflow query -600 0 wan
wrtflow query -3600 0 devices
wrtflow query -3600 0 i:br-lan
```

改动配置后执行 `uci commit wrtflow` 和 `/etc/init.d/wrtflow restart`。更换历史目录前先停服务，另行备份或迁移原目录。刷机前也应单独备份历史目录和安装包。

## 更新与卸载

更新前备份 `/etc/config/wrtflow` 和配置中指定的历史目录。下载新版本时，使用对应版本 README 中的文件名和校验值，按安装步骤操作。1.0.1 修复了同一分钟内外网延迟接通或网卡变化时有效时长被高估的问题，保留旧版已经合并的历史记录。

卸载时执行以下命令。插件会停止服务、移除自己的计数表和 LuCI 页面，保留已存历史。

```sh
apk --no-network del luci-app-wrtflow
```

## 从源码构建

开发机需要 Go 1.23 或更高版本、Node.js 22 和 npm。发布包使用 Go 1.26.12 构建。Go 采集器只使用标准库，前端依赖由 `package-lock.json` 锁定。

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

要构建 x86-64 包，将 `ARCH` 设为 `x86_64` 后重新运行构建脚本。`build/root` 包含文件系统目录树，`build/arch` 记录目标架构。更换目标时需重新构建。

在提供完整 apk-tools v3 和 `apk mkpkg` 的独立 Linux 构建环境中，将 `build/`、`package/`、`tools/` 放在同一目录。以 root 身份执行下列命令，脚本会把 `build/root` 内的文件所有者设为 root，并在 `dist/` 中生成 APK。

```sh
ARCH="$(cat build/arch)" sh tools/package.sh
```

本地测试界面时，先执行 `npm run build`，再运行 `npm run preview`，访问 [本地预览](http://127.0.0.1:33481/)。预览仅在回环地址提供示例数据。安装 Chrome 后执行 `npm run test:ui` 可检查图表交互、键盘操作、移动端布局、无障碍、日期筛选、CSV 导出和登录失效处理。

## 反馈和许可

提交 [Issue](https://github.com/eater-altria/luci-app-wrtflow/issues) 时请注明固件版本、架构、插件版本和复现步骤。请遮盖截图、日志和 CSV 中的 IP、MAC、设备名和登录信息。

WRTFlow 按 [MIT 许可证](LICENSE) 发布。Go 运行时、标准库与 Lucide 图标的许可见 [第三方声明](THIRD_PARTY_NOTICES)。
