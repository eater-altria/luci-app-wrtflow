# WRTFlow · LuCI 流量监测

[安装](#安装) · [下载 v1.1.0](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v1.1.0) · [转发计量](#转发计量) · [手机深色预览](docs/phone.png) · [English](README.en.md)

WRTFlow 可以帮你查清这个月用了多少流量、哪台设备正在上传、哪张网卡在某个时段出现了峰值。它在路由器上采集数据，通过 LuCI 登录，在独立页面显示上下行折线图、终端占比和排行。支持自选时间范围、CSV 导出和深色模式，无需开放新端口。

![WRTFlow 桌面预览，使用示例数据展示上传下载曲线、终端占比和排行](docs/overview.png)

## 安装

**v1.1.0 新增[转发计量](#转发计量)**。使用 Socat 或反向代理时，可以把路由器与指定内网服务之间的流量计入该终端。默认关闭，升级后原来的统计范围保持不变。

从旧版本升级时，请先[备份配置和历史](#更新与卸载)。安装完成后退出 LuCI 并重新登录，以刷新设置页权限。

### 1. 确认固件与架构

通过 SSH 以 `root` 登录路由器，执行以下命令。

```sh
cat /etc/openwrt_release
apk --version
cat /etc/apk/arch
df -h / /tmp
```

按 `/etc/apk/arch` 的完整输出选包。两种架构均已在 ImmortalWrt 25.12.2 上验证安装、从 1.0.1 升级、LuCI 规则保存、采样、服务重启和卸载。

| apk 架构 | 1.1.0-r3 安装包 | 验证环境 |
| --- | --- | --- |
| `aarch64_generic` | [下载 ARM64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.1.0/luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk) | `armsr/armv8`，含实际运行的路由器 |
| `x86_64` | [下载 x86-64 APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.1.0/luci-app-wrtflow-1.1.0-r3.x86_64.apk) | `x86/64`，QEMU 虚拟机 |

其他 OpenWrt 系固件需要兼容的 apk-tools、LuCI ucode 和 nftables。终端计数还依赖内核的 netdev 入口、出口及动态集合计数器。**使用 `opkg` 的固件无法安装这些 APK。** 架构不匹配时请勿强制安装。

### 2. 下载、校验并安装

把下面的整段命令粘贴到路由器的 SSH 终端。它会选择安装包，优先读取 `/tmp` 下同名的文件，否则通过 [GitHub 发布附件接口](https://docs.github.com/en/rest/releases/assets#get-a-release-asset) 下载。核对 SHA-256 并通过安装预演后才会安装。无需重启路由器。

发布包未签名。仅在信任本项目时执行这段命令。`--allow-untrusted` 仅用于已校验的本地文件，`--no-network` 让 apk 使用现有依赖。可查阅 [apk 参数说明](https://man.archlinux.org/man/apk.8.en) 和 [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v1.1.0/SHA256SUMS)。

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

**路由器无法直连 GitHub 时**，在电脑上下载对应的 APK，保留原文件名，用 SCP 上传至路由器的 `/tmp/`，再在路由器上执行同一段安装命令。以下命令在电脑上运行，以 ARM64 为例，地址请替换成你的路由器地址。

```sh
scp -O luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk root@192.168.1.1:/tmp/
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
| 转发计量设置只读或返回 HTTP 403 | 退出 LuCI 后重新登录。若仍只能查看，检查账号是否有 `luci-app-wrtflow` 读取权限和 `luci-app-wrtflow-config` 写入权限。 |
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
| 终端 | 在所选 LAN 的入口和出口按 MAC 与 IP 计数，再按 MAC 汇总 IPv4 和 IPv6 | 默认统计与本地网段以外通信的单播流量。可单独计入路由器转给内网服务的流量。交换机内部直通的流量不可见。代理、转发和协议开销会使终端总量与 WAN 不同。 |
| 终端占比 | 分母为选定方向的全部终端流量 | 超过 5 台时展示前 4 台和其余合计。搜索只筛选表格，分母保持不变。 |

终端名称优先采用静态租约，再取 DHCP 主机名。随机 MAC、下游 NAT 或代理会影响归属。软件流量卸载开启时已做穿透测试。硬件卸载或厂商加速路径可能让部分包绕过内核计数。插件不自动改动卸载、代理和转发配置。

插件创建独立的 `table netdev wrtflow`，通过计数规则观察流量，不写入 fw4 或 Nikki 的链。每个地址集合最多容纳 1,024 项，空闲 30 分钟后过期。计数表不可用时页面会给出提示，网卡采样可以继续工作。技术参考见 [Linux 流量卸载路径](https://docs.kernel.org/networking/nf_flowtable.html) 和 [nftables 手册](https://netfilter.org/projects/nftables/manpage.html)。

## 转发计量

当 Socat 或反向代理在路由器上重新建立连接时，内网服务看到的对端是路由器的 LAN 地址。WRTFlow 默认排除这段流量。从 1.1.0 开始，可在「流量监测 → 统计说明 → 设置转发计量」中添加规则，保存并应用后回到「统计说明」查看生效列表。此功能只改变终端计数，不会开放端口，也不修改转发规则或外网总量。

填写**内网服务实际监听的地址、协议和端口**。例如，公网 TCP 443 和 8443 都转到 `192.168.1.50:8443` 时，只添加一条 TCP 8443 规则。同一端口还提供 UDP 服务时，再添加一条 UDP 规则。

![LuCI 转发计量设置，示例中同一台内网服务器有 TCP 和 UDP 两条规则](docs/relay.png)

也可以直接编辑 `/etc/config/wrtflow`。以下示例添加 TCP 规则，保存后运行 `/etc/init.d/wrtflow restart`。

```uci
config relay
    option enabled '1'
    option ip '192.168.1.50'
    option proto 'tcp'
    option port '8443'
```

- 支持所选 LAN 上的 IPv4 或 IPv6 单播地址。请使用与路由器接口同网段的服务地址。最多启用 32 条不同规则。相同规则合并计数，地址无效或未匹配 LAN 的规则会被跳过。
- 以服务端为准，从路由器收到的字节计为下载，发给路由器的字节计为上传。路由器主动访问同一服务也会计入。其他内网互传仍然排除。已通过普通 DNAT 保留外部源地址的流量按原规则计量。
- 容器通过其他网卡出网时，WRTFlow 按 LAN 上实际看到的 MAC 归属流量。规则从生效时起计数，无法补算旧流量。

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

更新前备份 `/etc/config/wrtflow` 和配置中指定的历史目录，默认目录为 `/usr/lib/wrtflow`。从 1.0.1 升级时，直接按[安装步骤](#安装)操作即可，已有历史会保留。旧会话可查看设置。要编辑规则，请重新登录并使用有配置权限的账号。

卸载时执行以下命令。插件会停止服务、移除自己的计数表和 LuCI 页面，保留已存历史。

```sh
apk --no-network del luci-app-wrtflow
```

## 从源码构建

开发机需要 Go 1.23 或更高版本、Node.js 22 和 npm。发布包使用 Go 1.26.12 构建。Go 采集器只使用标准库，前端依赖由 `package-lock.json` 锁定。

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

要构建 x86-64 包，将 `ARCH` 设为 `x86_64` 后重新运行构建脚本。`build/root` 包含文件系统目录树，`build/arch` 记录目标架构。更换目标时需重新构建。

在提供完整 apk-tools v3 和 `apk mkpkg` 的独立 Linux 构建环境中，将 `build/`、`package/`、`tools/` 放在同一目录。以 root 身份执行下列命令，脚本会把 `build/root` 内的文件所有者设为 root，并在 `dist/` 中生成 APK。

```sh
ARCH="$(cat build/arch)" sh tools/package.sh
```

本地测试界面时，先执行 `npm run build`，再运行 `npm run preview`，访问 [本地预览](http://127.0.0.1:33481/)。预览仅在回环地址提供示例数据。安装 Chrome 后执行 `npm run test:ui` 可检查图表交互、键盘操作、移动端布局、无障碍、日期筛选、CSV 导出和登录失效处理。

## 反馈和许可

提交 [Issue](https://github.com/eater-altria/luci-app-wrtflow/issues) 时请注明固件版本、架构、插件版本和复现步骤。请遮盖截图、日志和 CSV 中的 IP、MAC、设备名和登录信息。

WRTFlow 按 [MIT 许可证](LICENSE) 发布。Go 运行时、标准库与 Lucide 图标的许可见 [第三方声明](THIRD_PARTY_NOTICES)。
