# WRTFlow 2 · LuCI 流量监测

[安装与升级](MIGRATION.md) · [使用指南](USER_GUIDE.md) · [接口文档](API.md) · [测试报告](TEST_REPORT.md) · [手机深色预览](docs/phone.png) · [English](README.en.md)

WRTFlow 运行在 OpenWrt 和 ImmortalWrt 路由器上，用来持续记录家里的网络流量。打开总览就能找出占带宽的设备，顺着看它的历史地址和在线记录，再结合外网出口、端口转发、网络质量和告警排查异常。后台由单个进程持续采集，关掉浏览器也不会停，多人同时打开页面也是共用同一份采集。

![WRTFlow 总览（由本地预览服务用 80 台模拟设备生成，曲线空白处表示没有采样）](docs/overview.png)

在 **网络诊断 → [同期外网差异](USER_GUIDE.md#比较同期外网差异)** 中，可以对照同一时段的原始计数和 IP 层计量，查看路由器本机承接了多少终端流量。使用 PPPoE 和透明代理时，这能帮助解释外网总量与终端合计之间的差距。

## 下载与安装

在 **网络质量** 中可以使用 [Ookla Speedtest CLI](USER_GUIDE.md#使用-ookla-speedtest-cli-测速) 手动或[定时测速](USER_GUIDE.md#定时测速)，也可以通过[告警中心上报结果](USER_GUIDE.md#测速结果上报)。CLI 需单独安装，升级后可继续查看已有测速记录。

[WRTFlow v2.1.0](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v2.1.0) 的发布包版本为 `2.1.0-r2`。由于安装包未签名，安装前请先对照 [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.1.0/SHA256SUMS) 核对校验值。

| 处理器与固件架构 | 使用 apk 的固件 | 使用 opkg 的固件 |
| --- | --- | --- |
| ARM64 · `aarch64_generic` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.1.0/luci-app-wrtflow-2.1.0-r2.aarch64_generic.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.1.0/luci-app-wrtflow_2.1.0-r2_aarch64_generic.ipk) |
| x86-64 · `x86_64` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.1.0/luci-app-wrtflow-2.1.0-r2.x86_64.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.1.0/luci-app-wrtflow_2.1.0-r2_x86_64.ipk) |

1. 先确认固件架构：apk 固件执行 `cat /etc/apk/arch`，opkg 固件执行 `opkg print-architecture`，严格按输出的完整架构名选包，不要强行跨架构安装。
2. 安装前对照[安装与回滚指南](MIGRATION.md)检查依赖、剩余空间和校验值。如果你之前装过 1.x，务必先备份原安装包、配置和完整历史再覆盖升级——2.x 会原样保留 1.x 的旧数据，自己另建一套运行副本，升级前后两份采样不会自动合并。
3. 装完后退出重新登录 LuCI，进入 **状态 → 流量监测**（也可以直接访问 `/cgi-bin/luci/admin/status/wrtflow`）。只读账户只能看数据，应用内管理和修改 LuCI 配置各自需要对应的写权限。
4. 首次打开先去 **网络诊断** 确认逻辑 WAN、LAN 和实际出口没认错，至少等两次有效采样后再去 **网络接口** 对照数据。另外，在 **系统设置** 里填好宽带的上下行带宽，界面才会算出对应的利用率。

默认标准档每 5 秒采样一次、每 15 分钟写盘保存一次。全新安装默认历史空间上限为 16 MiB（保留天数和容量上限哪个先到就按哪个清理），升级后保留原有存储设置。路由器突然断电时，上次保存之后的这部分采样可能会丢。主动探测、外部通知和第三方集成默认关闭。管理员可手动测速，或单独授权[定时测速](USER_GUIDE.md#定时测速)，指定时间测一次或按固定间隔重复。计划默认关闭。

## 去哪里看

| 问题 | 页面与读法 |
| --- | --- |
| 谁在占带宽 | 看 **网络总览、终端设备、网络接口**。按累计流量排个序，点进设备就能查历史地址、当前连接、在线记录、关联告警和转发服务；想看此刻谁跑得最快，去 **流量分析 → 流量排行 → 实时**（需要当前时段内最近 30 秒有正常采样） |
| 这个月会超额吗 | 去 **流量分析** 设好账单日，对照同期的采样覆盖、排行、分位和估算，也可以把特定设备或接口叠到图上一起看；热力图会把“缺测”和“真的零流量”分开显示 |
| 公网流量去了哪里 | 看 **网络服务** 和 **网络诊断**。DNAT 公网入站和内网回流分开统计；外网对账只拿共同有采样的区间来比，正负差值都如实保留，不会把未知流量硬摊给某台设备 |
| 为什么 PPPoE 比终端合计小 | 去 **网络诊断 → PPPoE 双层对照**，把同一时段里 PPP 会话口、底层承载口和采样覆盖放一起对比。默认按会话接口统计，只有确认底层承载口由这条线路独享时，才考虑[改用承载计量](USER_GUIDE.md#pppoe-两层对照与切换)；切换只影响之后的新汇总，不回算旧账 |
| 断网是线路还是 DNS | 看 **网络质量** 和 **告警中心**。先翻被动的 WAN 事件，不够的话再配双栈探测目标、直连和代理路径，把失败率、延迟和告警时间线对照着看 |
| 哪条宽带更快 | 在 **网络质量** 按提示安装官方 CLI，逐条选择 WAN 和同一测速节点，对比下载、上传和负载延迟。测速可能短时占满带宽，按量计费时请先确认余量 |
| 如何备份、接入现有系统 | 在 **系统设置** 里管保留策略、挂载盘和备份；在 **外部集成** 里接 Prometheus、MQTT / Home Assistant、Nikki、InfluxDB 或事件 Webhook |

终端、接口、代理、测速和端口转发统计的是同一批流量在不同位置经过的记录，**千万别把它们加起来去凑 WAN 总量**。路由器开启软件或硬件卸载后，部分流量会绕过统计规则，WRTFlow 不会自动帮你关闭加速。Nikki 页展示的是控制器里当前活跃的连接和节点信息，连接关闭后累计字节数可能会回落。完整的统计边界可以参考[已知限制](KNOWN_LIMITATIONS.md)。

### 转发计量

普通端口转发直接在 **网络服务** 里配置就行，也可以开启自动读取 UCI 转发规则。手动添加时填写名称、协议、外部端口、后端地址和后端端口——比如公网 8443 映射到内网 8080，两个端口分开填写，仅支持单端口映射。

如果用的是 Socat 或反向代理这类在路由器上重新建连的方式，可以继续使用 LuCI 里原有的[转发计量设置](docs/relay.png)，填内网服务实际监听的单播地址、协议和端口。注意这种重连规则可能会把路由器自己主动访问同一后端的流量也算进去。这两处设置都只用来调整统计范围，不会帮你开放端口，具体用法请看[计量范围与服务](USER_GUIDE.md#计量范围与服务)。

## 从源码构建

编译机需要 Go 1.23+、Node.js 22、npm 和 Python 3.9+（测试工具链要求可以看[测试报告](TEST_REPORT.md)）。路由器端由 procd 直接运行静态编译的 Go 程序，前端资源已经打进安装包，不需要在路由器上装 Node.js、Docker 或外部数据库。

```sh
npm ci
export ARCH=aarch64_generic
sh tools/build.sh
FORMAT=ipk sh tools/package.sh
```

直接打 APK 包需要在独立的临时 Linux 环境里以 root 运行 apk-tools v3。下面这套隔离构建流程在宿主机用普通账户就能跑，只需要额外装好 `qemu-system-x86_64`、curl、bsdtar、cpio 和 find。首次运行会联网下载镜像并按固定 SHA-256 校验，缓存下来之后就能离线构建。切架构打包前记得先重新跑一遍 `tools/build.sh`。

```sh
python3 tools/package-fetch.py
export ARCH=aarch64_generic
sh tools/build.sh
APK_VM=1 FORMAT=both sh tools/package.sh
```

构建产物在 `dist/` 目录。软件包未签名，分发或安装前请确认来源可信并核对 SHA-256。完整的系统依赖、镜像说明和可复现构建方法放在[制包契约](contracts/package.md)里。安装脚本只会处理插件自身的服务、菜单和权限，装完不用重启路由器。

## 开发与验证

- `npm run preview`：在 [127.0.0.1:33481](http://127.0.0.1:33481/) 启动本地模拟数据预览，只跑测试服务，不采集本机流量，也不连接生产网络。
- `sh tools/verify.sh host`：跑 Go 竞态检测、存储故障、协议、前端和浏览器回归。宿主机需要支持 Go `-race`、启用 CGO 并装有本机 C 编译器，浏览器测试还需要已安装的 Chrome。
- `sh tools/verify.sh package`：检查双架构可复现构建和安装脚本。准备好对应历史包和固件后，还能用 `sh tools/verify.sh router` 启动隔离虚拟机实测，准备步骤见[验收矩阵](TEST_MATRIX.md)。
- `sh tools/verify.sh bench`：跑四档模拟负载和浏览器实测，设备数、内存和并发边界可以看[性能报告](PERFORMANCE.md)。

想接入外部系统或推送通知，可以直接对照 [MQTT 与 Home Assistant](USER_GUIDE.md#mqtt-与-home-assistant) 和 [Telegram 通知](USER_GUIDE.md#连接通知渠道)，整个过程不需要在路由器上额外开监听端口。

[变更记录](CHANGELOG.md) · [系统架构](ARCHITECTURE.md) · [开发契约](CONTRACTS.md) · [设计决策](DECISIONS.md) · [任务台账](TASKS.md) · [独立审查](REVIEWS.md)

提反馈时请带上固件版本、架构、插件版本和复现步骤，截图和日志里的 IP、MAC、主机名和会话信息记得先打码。本项目采用 [MIT 许可](LICENSE)，依赖的运行时、标准库和图标许可见[第三方声明](THIRD_PARTY_NOTICES)。
