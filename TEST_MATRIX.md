# 验收矩阵

| 组 | 边界和场景 | 验证方式 |
| --- | --- | --- |
| B | 上下行、并发、局域网、VLAN、多 WAN、IPv4/6、DNAT、回流、代理、本机、回绕、重置、重拨、时间跳变、断采 | Go fixture、计数器差分、规则审查和隔离系统 |
| C | DHCP、睡眠、离线、未知、地址变动、合并拆分、标签、批量、敏感字段 | 状态转移、跨重启、详情与历史交叉验证 |
| D | 同期对齐、闰年、跨月、时区、夏令时、缺测、95 分位、预测、导出 | 固定时间、已知样本、公式注入回归 |
| E | 各类探测、双栈、代理、失败和恢复、重拨、断网、Ookla CLI 安装校验、进度和结果、错误、取消、历史来源 | 本地网络与 CLI 替身、可控时间 |
| F | 旧档、降采样、缺失覆盖、满盘、损坏、掉电、进程退出、外置盘断开、备份、校验、恢复 | 临时目录与故障注入，校验字节守恒和取舍 |
| G | 阈值边界、组合、持续、静默、去重、冷却、恢复、通知失败、断网 | 确定性时钟、本地接收端、重启恢复 |
| H | Prometheus、MQTT、HA、Nikki、InfluxDB、Webhook、ubus、认证、事件、秘密 | 协议替身、权限检查、输入范围与响应限制 |
| I | 全页、时段、日夜主题、交互、加载与错误、隐私、超长名称和极端数值、多标签、刷新 | Chromium、axe、视觉审查，宽度 320、375、390、430、768、1024、1440、1920 |
| J | 10、80、200、500 设备，单客户端和并发，采样、API、写入、RSS、CPU、页面和图表 | 本机测量与模拟工作负载分别报告 |
| J | 安装、升级、保留配置、启停、自启、卸载、回滚、重复构建 | 独立镜像、包内容检查、脚本和历史回归 |

基线为 Apple M4，Go 1.26.12，原有 `go test -race ./...` 与 `go vet ./...` 通过。原 90 天、48 列模拟查询三次为 4.76、4.82、4.81 ms/op，每次分配 38,448 字节。

## 在干净的开发机上复现

所有命令从项目根目录运行。请在单独工作副本中顺序执行。制包、浏览器和性能脚本共用 `build/` 和 `.work/`。准备镜像时联网，实际测试只使用回环、临时目录和隔离客机。不要将脚本中的测试接口改成家庭路由器地址。

### 环境与输入

安装 Go 1.23 或更新版本、Node.js 22、npm、Python 3.9+、Chrome、curl、shasum、Git、cpio、bsdtar、find、hexdump、`qemu-system-x86_64` 与 `qemu-system-aarch64`。`backend` 和 `ha` 需要支持 Go `-race` 的宿主平台、CGO 和本机 C 编译器。macOS 可安装 Command Line Tools。若默认 tar 是 GNU tar，另装 bsdtar。生命周期与探测工具可按宿主使用 HVF 或 TCG。多机网络与 PPPoE 脚本明确使用 ARM64 macOS 的 HVF。实际版本及测量条件见[测试报告](TEST_REPORT.md)。

```sh
npm ci
python3 tools/package-fetch.py
python3 tools/router-inputs.py --fetch-images
```

- `package-fetch.py` 按 [清单](tools/package-images.json)获取两份 Alpine 输入和一份 OpenWrt 24.10.4 根文件系统。
- `router-inputs.py` 按 [生命周期脚本](tests/router-lifecycle.py)中的摘要准备 ImmortalWrt 25.12.2 的 [ARM64](https://downloads.immortalwrt.org/releases/25.12.2/targets/armsr/armv8/) 和 [x86-64](https://downloads.immortalwrt.org/releases/25.12.2/targets/x86/64/) 两套 `generic-kernel.bin`、`generic-ext4-rootfs.img.gz`。允许从可信镜像手动下载，保留包含版本和平台前缀的原文件名，放到 `.work/vm/`。内容仍须通过固定 SHA-256 校验。
- 默认升级夹具来自本地 Git 对象 `8339e9c`。在包含该对象的完整仓库运行 `sh tools/verify.sh legacy`。若使用源码压缩包，请另外准备可信原版源码目录，依次执行 `ARCH=aarch64_generic sh tools/legacy-package.sh /path/to/v1` 和 `ARCH=x86_64 sh tools/legacy-package.sh /path/to/v1`。不得用 2.x 源码修改版本号代替原版。详见[旧包重建](contracts/legacy-package.md)。
- 如已有经过校验的原版发布包，可在下方 `router` 或 `all` 命令前设置 `PREVIOUS_DIR=dist`，跳过重建。目录中需同时有 `luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk` 和 `luci-app-wrtflow-1.1.0-r3.x86_64.apk`。默认目录是 `.work/legacy/`。不要信任未知来源的包和配套摘要。

### 验收入口

准备好输入后可运行 `sh tools/verify.sh all`，也可依次执行以下各项。

```sh
sh tools/verify.sh backend
sh tools/verify.sh browser
sh tools/verify.sh package
sh tools/verify.sh router
sh tools/verify.sh bench
```

| 阶段 | 验收条件和输出 |
| --- | --- |
| backend | 启用 `wrtflow_integration` 与竞态检测，核对 `.work/checks/go.list` 和 `go.jsonl`。仅有 6 个依赖缩限的用例允许首次跳过。改用 Go overlay 跑齐容量、冲突中断和版本保护。另跑质量、网络、传输及 HTTP 负例 |
| browser | 原版网页、功能模块、外壳交互、全平台布局、实际写入、跨标签和首屏判定。`.work/platform/` 下的 `matrix.json`、`contrast.json`、`actions.json` 和截图供复核。合成样本由本地 Go 服务提供 |
| package | 两种架构各构建两次 APK 和 IPK 并比较哈希。测试真实包管理器的安装、升级、配置保留和卸载。最后重新构建 ARM64，`build/arch` 必须为 `aarch64_generic`。`.work/checks/current.sha256` 绑定两份 APK 和网络测试用守护程序 |
| router | 检查两套固件、两个旧包、两个新包与 ARM64 程序。两架构在 256 MiB 下跑新装、带历史升级、重启、挂载和回退。ARM64 另测 LuCI、会话和回环探测。四机双栈、VLAN、DNAT、排除规则及三机 PPPoE 每台使用 384 MiB |
| minor | 先提供摘要固定的 r1 双架构包。另设 `R2_DIR` 增加 r2 两条链。逐次核验 v1、前版、当前版、插件重启与回退。核对 WAN、地址观测连续起点、主档和扩展证据 |
| ha | 预装 Home Assistant Core、MQTT 集成及其全部依赖的独立 Python 虚拟环境，另需 Mosquitto 和 mosquitto_passwd。Paho MQTT 必须支持 v2 回调。测试时禁止在线安装依赖。使用合成账号和临时目录，仅连接回环。检查独立实体和设备、遗嘱、版本更新、定时发布、部分撤销和完整清理 |
| bench | 固定查询、空闲写、活动写、每 15 分钟保存和四档规模。保存 `.work/checks/scale.jsonl` 和 `.work/browser-benchmark.json`，确认四档恢复成功和全部已发起的页面均有结果 |

**独立的宿主转发诊断** 使用 `python3 tests/router-transport-http.py --ram 256 --single-forward`。它保留原始同一个 QEMU 监听端口的并发验收，连接丢失即失败。该路径与双转发、同一个客机 HTTP 服务的回环并发分别报告。处理失败时，先区分静态请求、业务请求、会话和客机进程证据。详见[传输契约](contracts/router-transport.md)。

### 验收范围

单独运行 `minor` 前先跑 `sh tools/verify.sh package`，保留两份当前 APK、摘要和 ARM64 程序，准备固件及 v1 包。下例还需将 2.0.0-r1、2.0.0-r2 和 2.0.3-r1 原包放入指定目录。运行 `all` 时设置相同变量即可纳入这些场景。

`ha` 本次使用 Home Assistant Core 2026.12.3 和 Paho MQTT 2.2.0。macOS 需有 `/usr/bin/sandbox-exec`。Linux 可在仅有回环接口的容器内执行，或启用用户和网络命名空间并安装 `unshare` 与 iproute2。不要移除脚本的网络隔离。只做 PPPoE 固件、发现握手和交叉编译预检时，将 `--run` 换成 `--check`。

```sh
R1_DIR=dist R2_DIR=dist/2.0.0-r2 V203_DIR=dist/2.0.3-r1 sh tools/verify.sh minor
HA_PYTHON=/path/to/ha-venv/bin/python sh tools/verify.sh ha
python3 -B tests/router-pppoe.py --run --images .work/vm --daemon build/wrtflow
```

PPPoE 使用客户端、拨号路由器和上游三台私有虚拟机。上游只用测试助手完成发现，由固件的 pppd 接手会话。五个窗口各发 768 次 UDP 请求，检查每次应答、普通转发命中、两层独立字节范围、WAN 选源、覆盖、卸载与差异诊断、绑定冲突和撤销后旧历史不变。网卡重建、失效索引、共享成员和身份重名等反例另由[宿主夹具](daemon/traffic_carrier_test.go)验证。告警中心的消息投递另测。

- 10 个页面和 9 个详情、展开、确认状态分别在 8 档宽度与两种配色运行。除自动检查外，复核图表缺测、热图强度、键盘焦点、窄屏排序与操作反馈。多标签及动态刷新另行跑，热图颜色与可访问性名称对照时暂停页面刷新。
- 历史文件损坏、目录同步失败、挂载更换、进程中断通过故障注入验证。实际电源中断、硬件卸载、真实拨号和家用设备休眠另由目标环境验收。
- 外部通知和集成用本地协议接收器验证，不向真实第三方投递。用户暂缓 128 MiB 专项，保留既有测试记录。当前的 256 MiB 客机结果不可推断 128 MiB 表现。

## 宿主监听队列对照

macOS 的 `backend` 还会执行进程组退出与负面对照。`router` 在启动第一个客机前拒绝架构、版本、包名、结构或大小错误的旧包，两架构共 18 个反例。二者均不需要外网。

如需定位单端口并发失败，在有 Ninja、pkg-config、GLib 和 Meson 1.8.5 的 macOS 开发机上，下载 [libslirp 4.9.1 原始归档](https://gitlab.freedesktop.org/slirp/libslirp/-/archive/v4.9.1/libslirp-v4.9.1.tar.gz)，放到 `.work/slirp/src.tgz`。脚本只接受 SHA-256 为 `3970542143b7c11e6a09a4d2b50f30a133473c41f15ed0bdcc3b7a1c450d9a5c` 的归档。若通过 `python3 -m venv .work/meson` 及 `.work/meson/bin/pip install meson==1.8.5` 准备 Meson，可按下列方式复验。

```sh
PATH="$PWD/.work/meson/bin:$PATH" python3 -B tests/router-host-queue.py .work/slirp/src.tgz
```

两次均使用同一个未注入的安装包和原单端口断言。临时编译的库分别使用 1 和 16 的监听队列，只交给一次性 QEMU 进程。脚本核实实际队列、进程身份和请求集合。如果第一组重现连接重置，会记录严格检查失败的退出码。任意业务校验失败、串行失败、第二组失败或更换安装包都会使对照失败。

## 2.0.1-r2 至 2.0.1-r4 · 对账回归

- 单元验证会话字节序、独占承载、双栈、异常封装、重拨、规则重建、计数回退、零流量、正负差额、覆盖切割、分层聚合与重载。
- 诊断页检查原始与同期 IP 差额、无新帧、部分覆盖、零分母、明暗模式、窄屏和键盘读图。
- 三机隔离拨号验证直连、重定向、透明代理和本机混合流量，开关软件卸载并独立核对字节。校验旧版升级、配置与历史保留。
- r3 在专用 Unix 链路重放 34 B 的 ICMP 报文。正确填充应计 34 B，声明冲突和两包相互抵消的异常必须只中断当轮 IP 对账，随后恢复。
- r4 的出站专项在三台隔离客机间发送一帧。发送端 68 字节，接收端 54 字节，独立 IP 参考值增加 40 字节。该测试直接构造帧，不能用来判断哪类加速路径产生了填充。
- 通过后仅升级目标主机的插件，核对进程、旧区间、配置、采样连续性和同期实测差异。实机只用自然业务，不做断网、重拨或压测。

### 2.0.2-r1 发布回归与复现命令

在独立源码目录内使用已校验的本地固件、依赖与上一版安装包。先运行宿主和制包验证，再用同一个 ARM64 守护进程执行网络回归。四台路由器的双 WAN 夹具和三台路由器的 PPPoE 夹具分别通过私有套接字互联。

```sh
sh tools/verify.sh backend
sh tools/verify.sh browser
sh tools/verify.sh package
python3 -B tests/router-network.py --images .work/vm --daemon build/wrtflow
python3 -B tests/router-pppoe.py --run --images .work/vm --daemon build/wrtflow
python3 -B tests/router-reconcile.py --run --images .work/vm --daemon build/wrtflow
python3 -B tests/router-reconcile.py --run --egress-only --images .work/vm --daemon build/wrtflow
for arch in aarch64_generic x86_64; do
    python3 -B tests/router-minor.py --arch "$arch" --ram 256 \
        --previous-version 2.0.1-r1 --previous "dist/luci-app-wrtflow-2.0.1-r1.$arch.apk" \
        --current "dist/luci-app-wrtflow-2.0.2-r1.$arch.apk"
done
```

## I29 · 密集事件与时间轴

运行 `node --test tests/chart-gestures.mjs`。用 115 个十分钟分段回放 256 条合成事件。核对主图和分析图的事件标记都位于基线下，原曲线路径、峰值和缺测阴影保持一致。检查同秒事件、边界归属、同类计次、窄屏缩放与重排、隐私和 SVG 导出。整段缺测时，用键盘放大到没有事件的区间，检查可以重置，再展开有 12 项内容的事件列表。
