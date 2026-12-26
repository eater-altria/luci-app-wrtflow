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
