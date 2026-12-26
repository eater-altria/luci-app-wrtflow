# J04 隔离网络回归

在 Apple Silicon 主机上安装 QEMU、Go 和 Python 3，设置 IMAGES 指向已校验的 ImmortalWrt 25.12.2 ARM64 内核和压缩 ext4 根盘所在目录。运行 `python3 tests/router-network.py --images "$IMAGES"`，默认使用 build/wrtflow，也可用 `--daemon FILE` 指定可信的 Linux ARM64 守护程序。脚本只构建测试流量工具，守护程序原样运行。可通过 `--config FILE` 指定与下列拓扑匹配的 traffic.json，默认内容如下。

```json
{"version":1,"data":{"wans":["wan","wan2"],"lans":["lan","guest"],"lanTotal":true,"autoServices":true,"services":[{"name":"echo","proto":"udp","ip":"10.22.0.2","port":9000,"external":19000}]}}
```

每次创建四台临时虚拟机，路由器与客户端、访客后端、双接口上游只用私有 Unix socket 点对点连接。内核版本 6.12.103，根盘使用临时副本和 snapshot，数据盘只读。没有宿主网卡、默认用户网络或外部转发。测试脚本仅在带本次标记的客体内配置 netifd、fw4、/etc/wrtflow.d/traffic.json 和测试 NAT 表。路由器的 wan2 走 VLAN 44。fw4 按 UCI 转发 TCP 19080 到访客后端 9080，守护程序需自动发现该服务。UDP 19000 和 19001 转发到相同后端 9000，只有 19000 应进入服务计量。允许从 LAN 访问访客后端，阻断反向新建的访客访问。

每条成功 UDP 路径发送 5 个 128 字节请求，每个回复 512 字节。IPv4 的 inet 请求和回复共计 780、2700 字节，IPv6 为 880、2800 字节。此内核 netdev 出口还计入每包 14 字节以太网头。路由器自身允许少量邻居发现等背景流量。回流仅计入 hairpin，不能累加到外部服务、LAN 互传、终端及分族 Internet 汇总。脚本通过真实应答、nft 计数差和 query 历史共同验收。重建 WAN2 接口及暂停采集后还需验证计量恢复，长暂停必须保留历史缺口。任何失败返回非零。范围不含物理硬件卸载、真实运营商拨号及生产网络。

## 复现与故障定位

在仓库根目录运行。脚本输出实际守护程序的 SHA-256，镜像目录需提供 `immortalwrt-25.12.2-armsr-armv8-generic-kernel.bin` 和 `immortalwrt-25.12.2-armsr-armv8-generic-ext4-rootfs.img.gz`。需允许 HVF 和本地 Unix socket，构建测试流量工具时 Go 使用离线模式。测试通常耗时数分钟。

```sh
python3 tests/router-network.py --images "$IMAGES" --daemon build/wrtflow
```

- 客体配置目录权限为 0700，配置文件为 0600。验收自动发现时，手动配置仅包含 UDP。TCP 服务须由测试防火墙的 j04-auto 重定向发现，成功传输 8192 字节应答后，检查服务名称、方向、终端边缘计量及历史一致性。
- 访客隔离需先确认客户端监听正常，再验证访客请求超时且 fw4 的 j04-isolate 丢弃规则恰好命中一次。
- 断开 wan2 后检查 VLAN 设备消失，同时验证 wan 可用。重连后要求 eth3.44 的 ifindex 改变，重新验证 WAN2 上的客户端流量、UDP DNAT 和历史增量，排除计数器重建导致的异常跳变。
- 仅暂停客体内本次启动的守护程序，暂停期间仍发送流量。至少 21 秒后恢复，检查暂停区间内部的 WAN 与终端覆盖均为零、暂停流量未补计、下一组请求的设备增量符合预期。
- 默认验收不配置 excludeCIDRs。若回流同时增加终端和 IPv4 汇总，先检查 netdev 入口与出口是否排除了路由器的 WAN 本机地址。显式排除本机地址仅用于对照实验，不能替代默认验收。

## J14 验收与边界

复测 J20 时，在 `9956789` 独立归档中加入本轮改动，按顺序运行以下命令。第一条只用内存夹具验证错误数据会被拒绝。后三条分别启动一组四台 384 MiB 客机，每次独立开机。

```sh
python3 tests/router-network-checks.py
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOPROXY=off go build -ldflags='-s -w' -o build/wrtflow ./daemon
python3 tests/router-network.py --images "$IMAGES"
python3 tests/router-network.py --images "$IMAGES" --exclude-guest
python3 tests/router-network.py --images "$IMAGES" --software-offload
```

默认关闭两种卸载。下表单位为字节，按下载、上传排列。接口计数允许链路头和邻居发现等额外流量，WAN 汇总必须与两个接口之和相等。每组历史差分固定起点，要求最新样本推进，WAN 新增至少 5 秒有效覆盖。关闭卸载时，客户端也必须新增至少 5 秒有效覆盖。

| 场景 | 核对内容 |
|---|---|
| 十条基础路径 | WAN1 至少 7060 / 7060，WAN2 至少 6180 / 4260，同时逐条核对 nft 与设备历史 |
| TCP DNAT | 上下行各 1 至 32 包，每包 IP 与 TCP 头合计 40 至 120 字节，后端下载比服务下载每包多 14 字节。同步核对服务、后端、IPv4 与 WAN |
| VLAN 重建 | 客户端 2770 / 780，后端 850 / 2700，IPv4 合计 3620 / 3480，外部 UDP 780 / 2700，回流 0 / 0，WAN2 各方向至少 3480 |
| 恢复采集 | 暂停至少 21 秒，内部窗口无覆盖、无 WAN 字节。恢复后不补记整组暂停流量，下一组 WAN1 至少 2700 / 780 且小于两组，客户端及 IPv4 均为 2770 / 780 |
| 并发与回流 | 两路 IPv4 并发，另由 WAN2 发出 IPv6 请求，经 WAN1 返回。TCP 回流只增加对应回流服务，外部服务、客户端、后端、IPv4 均无增量 |

VLAN 移除后必须观测到已知的断开状态，重建后核对诊断中的设备名和新 ifindex。接口消失可能造成未知区间，因此这一次允许缺少断开事件，恢复和重拨必须各一次。接着通过私有 QMP Unix socket 切断 WAN2 虚拟载波，观测到断开即恢复，37 秒后再查，必须恰有一次断开、恢复和重拨。两轮累计重拨分别为 1 和 2。客体内配置重拨告警，不发送通知，检查活动状态与历史只有一次打开事件。

`--exclude-guest` 将 eth1 排除出采集，检查本地双栈前缀仍保留。先用公网方向的模拟上游验证可计量，再核对双栈内网回复和反向阻断没有增加终端 Internet 流量。

`--software-offload` 仅在临时防火墙中打开软件卸载，检查 fw4 生成的流表和加入规则、诊断中的 offload 提示与 partial 标志。相同 UDP 流须收到 64 次回复，独立 forward 计数须介于 1 至 63 包，WAN1 仍须覆盖全部请求与回复的 IP 字节。该场景验证真实软件旁路与缺口提示，不据此推断硬件卸载或终端精确计量。

### J20 卸载边界对照

运行 `python3 tests/router-network-checks.py`。宿主夹具将 WAN1 的下载和上传设为恰好达标的 34560 / 9984 字节，分别验证 forward 命中 1 包和 63 包通过，0 包和 64 包失败。再将任一方向的 1 字节移到 WAN2，保持 WAN 合计不变，要求拒绝 WAN1 下载 34559 或上传 9983 字节的结果。移除上传门槛或旁路范围检查时，测试均会失败。本轮未启动客机，下方保留此前的实测记录。

### J17 宿主复核

软件卸载可能导致终端计量缺失，验收时允许客户端覆盖不增加。固定查询起点，核对最新采样推进、WAN 新增覆盖、两个接口各方向增量非负及 WAN 合计与接口之和一致。WAN1 至少下载 34560 字节、上传 9984 字节，其他接口不能补足 WAN1 的差额。

运行 `python3 tests/router-network-checks.py` 可在宿主复核。卸载对照沿用下方 J14 的报文与 WAN1 数值，其余历史字段由夹具构造。分别改变起点、最后采样时间、覆盖或合计均须失败。双 WAN 对照从恰好达标的数据开始，独立降低每条链路的单向字节并保持汇总相等，再分别检查 WAN 覆盖、客户端覆盖及汇总错误。J17 没有启动客机，新增的卸载历史断言仍需在客机复跑。

### J14 实测（`202e230`）

守护程序 SHA-256 为 `0e322b8f83de1588039d76a6ee4acd90728ce19f255cd5f884b77704a4889809`。三组客机独立运行均通过。VLAN 的 ifindex 从 7 变为 8，WAN2 增加 3508 / 3662，WAN1 无增量。暂停 21 秒后，下一组 WAN1 增加 2770 / 850，客户端增加 2770 / 780。载波恢复后重拨累计两次，活动告警与打开事件各一条。排除访客后，双栈内网回包未增加客户端 Internet 计量。

开启软件卸载后收到 64 次回复，forward 只命中 1 次，WAN1 增加 35498 / 10922。诊断同时返回 `softwareOffload=true`、`partial=true` 和 `offload` 警告。
