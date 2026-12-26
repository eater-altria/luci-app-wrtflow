# WRTFlow 2 · LuCI 流量监测

[安装与升级](MIGRATION.md) · [使用指南](USER_GUIDE.md) · [接口文档](API.md) · [测试报告](TEST_REPORT.md) · [手机深色预览](docs/phone.png) · [English](README.en.md)

WRTFlow 在 OpenWrt 和 ImmortalWrt 上持续记录家庭网络流量。可以从总览找到占用带宽的设备，查看它以前的地址和在线时间，再结合出口、端口转发、网络质量和告警定位异常。关闭网页后采集继续，多人查看共用同一个采集进程。

![WRTFlow 总览。截图由本机预览服务使用 80 台合成设备生成，曲线留白表示没有采样](docs/overview.png)

## 下载与安装

[WRTFlow v2.0.0](https://github.com/eater-altria/luci-app-wrtflow/releases/tag/v2.0.0) 的软件包版本为 `2.0.0-r3`。安装包未签名，请先核对 [SHA256SUMS](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/SHA256SUMS)。

| 处理器与固件架构 | 使用 apk 的固件 | 使用 opkg 的固件 |
| --- | --- | --- |
| ARM64 · `aarch64_generic` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow-2.0.0-r3.aarch64_generic.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow_2.0.0-r3_aarch64_generic.ipk) |
| x86-64 · `x86_64` | [APK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow-2.0.0-r3.x86_64.apk) | [IPK](https://github.com/eater-altria/luci-app-wrtflow/releases/download/v2.0.0/luci-app-wrtflow_2.0.0-r3_x86_64.ipk) |

1. 使用 apk 时运行 `cat /etc/apk/arch`，使用 opkg 时运行 `opkg print-architecture`。按固件支持的完整架构名选包，不要强制跨架构安装。
2. 按[安装与回滚指南](MIGRATION.md)检查依赖、空间和校验值。已有 1.x 时先保存原包、配置和完整历史，再覆盖升级。2.x 保留原件，独立维护活动副本，旧版与新版后续采样不会自动合并。
3. 重新登录 LuCI，打开 **状态 → 流量监测**。直接访问路径为 `/cgi-bin/luci/admin/status/wrtflow`。只有读取权限的账户可以查看，管理操作和 LuCI 配置保存分别需要写权限。
4. 在 **网络诊断** 核对逻辑 WAN、LAN 和实际出口。至少等两个有效样本，再与 **网络接口** 对照。在 **系统设置** 填入上下行带宽后，才有对应的利用率。

标准档默认每 5 秒采样、每 15 分钟保存。新装历史上限为 16 MiB，保留天数只是上限。已有实例沿用自己的配置。短时断电可能丢失上次保存后的样本。主动探测、大流量测速、外部通知和集成默认关闭。

## 去哪里看

| 问题 | 页面与读法 |
| --- | --- |
| 谁在占带宽 | **网络总览、终端设备、网络接口**。按累计流量排序，点进设备核对地址、连接、在线记录、关联告警和转发服务。当前带宽排行在 **流量分析 → 流量排行 → 实时**，依赖本期最近 30 秒的有效样本 |
| 这个月会超额吗 | **流量分析**。设置账单日，检查同期覆盖、排行、分位和估算，按需叠加设备或接口。热力图可以区分缺测和实际零流量 |
| 公网流量去了哪里 | **网络服务、网络诊断**。分别看 DNAT 公网入站和内网回流。对账只比较共同覆盖区间，保留正负差异，不把未知流量算给某台设备 |
| 为什么 PPPoE 比终端合计小 | **网络诊断 → PPPoE 双层对照**。核对同一时段的会话、承载接口及覆盖。默认沿用会话接口。只有明确独占时才考虑[改用承载计量](USER_GUIDE.md#pppoe-两层对照与切换)，切换只影响以后的汇总 |
| 断网是线路还是 DNS | **网络质量、告警中心**。先检查被动 WAN 事件，再按需配置双栈目标、直连和代理路径。对照失败率、延迟和告警时间线 |
| 如何备份、接入现有系统 | **系统设置、外部集成**。配置保留策略、挂载和备份，选择 Prometheus、MQTT / Home Assistant、Nikki、InfluxDB 或事件 Webhook |

终端、接口、代理、测速和服务是同一批流量的不同观察角度。**请勿把它们叠加到 WAN 总量。** 卸载和硬件加速可能影响可见性，插件不会自动关闭加速。Nikki 展示控制器可提供的活跃连接与节点信息，连接关闭后字节数可能下降。详细口径见[已知限制](KNOWN_LIMITATIONS.md)。

### 转发计量

普通端口转发在 **网络服务** 中配置，也可以自动读取 UCI 转发规则。每条手动规则填写名称、协议、外部端口、后端地址和后端端口。例如公网 8443 映射到内网 8080 时，两个端口应分别填写。仅支持单端口映射。

Socat 和反向代理重新建连时，仍可在 LuCI 里使用原有的[转发计量设置](docs/relay.png)。填写内网服务实际监听的单播地址、协议和端口。路由器主动访问同一后端也可能计入这种重连规则。设置只改变统计范围，不开放端口。详见[计量范围与服务](USER_GUIDE.md#计量范围与服务)。

## 从源码构建

开发机使用 Go 1.23 或更高版本、Node.js 22、npm 和 Python 3.9 或更高版本。测试工具链见[测试报告](TEST_REPORT.md)。路由器端由 procd 运行静态 Go 程序，前端资源随包安装，无需 Node.js、Docker 或外部数据库。

```sh
npm ci
export ARCH=aarch64_generic
sh tools/build.sh
FORMAT=ipk sh tools/package.sh
```

直接制 APK 需要在独立的临时 Linux 环境中以 root 运行 apk-tools v3。下列隔离流程可用普通宿主账户，需另装 `qemu-system-x86_64`、curl、bsdtar、cpio 和 find。首次联网下载镜像后，脚本会按固定 SHA-256 校验，随后可以离线构建。更换架构后先重新执行 `tools/build.sh`。

```sh
python3 tools/package-fetch.py
export ARCH=aarch64_generic
sh tools/build.sh
APK_VM=1 FORMAT=both sh tools/package.sh
```

产物位于 `dist/`。软件包未签名，先验证可信来源及 SHA-256。完整的系统依赖、镜像和重复构建方法见[制包契约](contracts/package.md)。安装脚本只处理插件的服务、菜单及权限，不需要重启路由器。

## 开发与验证

- `npm run preview` 在 [127.0.0.1:33481](http://127.0.0.1:33481/) 打开合成数据预览。它运行本地测试服务，不采集开发机流量，不连接生产网络。
- `sh tools/verify.sh host` 运行 Go 竞态、存储故障、协议、网页和浏览器回归。宿主平台须支持 Go `-race`，启用 CGO 并安装本机 C 编译器。浏览器测试需要已安装的 Chrome。
- `sh tools/verify.sh package` 检查双架构重复构建及安装脚本。准备对应历史包和固件后，`sh tools/verify.sh router` 运行隔离客机。准备方法见[验收矩阵](TEST_MATRIX.md)。
- `sh tools/verify.sh bench` 运行四档合成负载及浏览器实测。设备数、内存和并发边界见[性能报告](PERFORMANCE.md)。

首次接入可参照 [MQTT 与 Home Assistant](USER_GUIDE.md#mqtt-与-home-assistant) 和 [Telegram 通知](USER_GUIDE.md#连接通知渠道)。路由器不需要开放额外的监听端口。

[变更记录](CHANGELOG.md) · [系统架构](ARCHITECTURE.md) · [开发契约](CONTRACTS.md) · [设计决策](DECISIONS.md) · [任务台账](TASKS.md) · [独立审查](REVIEWS.md)

反馈时请注明固件、架构、插件版本和复现步骤，先遮盖 IP、MAC、主机名和会话信息。项目采用 [MIT 许可](LICENSE)，运行时、标准库和图标等许可见[第三方声明](THIRD_PARTY_NOTICES)。
