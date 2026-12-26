# traffic 计量契约

配置由 config.get/set 管理。空对象沿用启动参数中的 WAN、LAN 和旧 relay。wans、lans 各接受最多 8 个 UCI 逻辑网络名，可选 VLAN、访客网络。excludeInterfaces 接受最多 16 个实际接口名，excludeCIDRs 接受最多 32 个规范网段，作用于终端与服务筛选，不改变接口原始字节。localCIDRs 以逻辑 LAN 名为键，每个值为附加本地网段数组，合计最多 32 条，支持无接口地址的下游路由前缀。lanTotal 开启可观测 LAN 互传计量。仅在 forward 统计选定 LAN 之间、双方均属于本地前缀且未发生 DNAT 的连接，每包计一次，原向记下载、回复记上传。桥内直通及未跟踪流量不可见。autoServices 开启每 30 秒读取本机 firewall redirect。以上两个开关默认关闭。services 最多 32 个手动服务，每项含 name、ip、proto（tcp 或 udp）、port（后端端口）、external（原始目的端口），端口为 1 至 65535。自动发现先去重，最多保留 64 个不同候选。手动优先，相同端点与外部端口去重，合计最多 32 项。诊断区分重复、无效、超限及范围外的规则。仅支持单播地址和单端口。配置不发起网络请求。

counterLimits 按实际接口名设置已知计数器位宽与单方向物理速率上限，例如 `{"eth0":{"bits":32,"maxMbps":1000}}`。最多 32 项，bits 仅支持 32 或 64，maxMbps 为 1 至 1000000 的整数。用单调时间计算两次读数之间的字节上限。仅在区间内最多回绕一次且差额合理时接受回绕。位宽未知时计数器回退留空。nft 计数器按 64 位处理，单方向上限 1000000 Mbps。接口拓扑按 iflink、lower 设备、网桥成员和 netifd 关系去重，缺少拓扑时对标准 VLAN 名保守去重并提示。

两个页面读取并提交 revision。缺省版本为 0，每次编辑提交当前版本加 1。平台串行执行校验、保存、应用，过期提交返回 config_conflict。历史无版本配置仍可加载，原样重验允许幂等提交。附加网段只接受已选 LAN，使用非标准启动名称时可显式填写该名称。整轮采样的外部命令共用 4 秒预算。traffic.failed 和 traffic.partial 信号报告采样失败与不完整状态。记录历史时调用 h.recordTraffic(o) 可取得已过滤的 Observation 及入库结果，原始采样保持不变。

只读方法均接收 Unix 秒 {from,to}，左闭右开，最长 93 天。未知操作返回 unknown_method，参数错误返回 invalid_arguments。

- traffic.services 返回 {services:[{key,name,ip,proto,port,external,down,up,seconds,hairpinDown,hairpinUp,hairpinSeconds}]}。仅返回有历史记录的服务，seconds 为 WAN 入站覆盖，hairpinSeconds 为 LAN 回流覆盖。零覆盖时忽略对应字节。s: 键按协议、后端地址与两端端口生成，回流使用独立的 hairpin: 键。历史名称取最新标签。
- traffic.diagnostics 返回 {defaultLAN,telemetry,hardwareOffload,meters,history,difference,issues}，defaultLAN 为启动指定的内网逻辑名称。meters 按 wan、lan、router、ipv4、ipv6、devices 等键提供 {down,up,seconds}，无覆盖则省略。hardwareOffload 为最近采样的硬件卸载开关。difference 按共同覆盖时段汇总差值和秒数，零覆盖时忽略字节。history 最多 96 桶，每桶含 from、to、seconds，仅同时覆盖 WAN、终端和本机时计算有符号 down、up 差值，公式为 WAN 减终端减本机。差值包含封装、代理、卸载和统计边界差异，不能当作未归属流量。无独立来源时省略 unattributed。issues 含 level、code、message、advice，描述当前影响和处理建议。

WAN 状态未知、接口缺失或拓扑冲突时保留网卡原始记录，暂停 WAN 汇总与共同对账。已确认离线的 WAN 不影响其他在线 WAN。排除 LAN 接口仍保留其已知网段作为本地对端。终端外网统计还排除选定 WAN 已知的本机单播地址，仅按 IPv4 /32、IPv6 /128 匹配。独立回流服务继续计量。入口与出口可见的封装层级可能不同，例如某些内核出口每包多计 14 字节以太网头，差值不做固定扣减。LAN 汇总和终端计量分别检查 64 个本地前缀的上限，终端计量额外支持 192 个排除对端前缀，超限时整项留空。

全部历史通过公共 Frame 和 Entity 持久化。LAN 入口与出口按 MAC 和 IP 计量并排除已配置的本地对端。老 relay 仍按精确网关和后端端口匹配，会包含路由器主动连接。独立服务计量在 inet forward 依据 DNAT 状态、连接方向和原始目的端口统计，不覆盖本机代理重新建连。公网按逐包路径分类，请求看入口，回复看出口。非对称路由可能使回复漏计或落入另一分类，无法证明连接原始入口或远端地址可公网路由。硬件加速和软件流卸载均可能绕过 forward。路由器本机按 WAN input/output 独立统计。配置变化、计数器重建、集合满载或不可用时保留缺口，不补零。各视角不能相加。

## 页面交互

诊断页按接口返回的原始区间显示上下行差值，单位为字节及其十进制倍数。正值在零轴上方，负值在下方。无共同覆盖的区间断线，部分覆盖只展示实测字节和时长，不推算缺失部分。鼠标、触摸、方向键和 Home、End 均可点读。明细按时间倒序，每页 6 条。服务页按 TCP 和 UDP 分组，分别展示外网入站与内网回流的覆盖及流量。两页可相互跳转，不向路由传递服务地址。

## 采样状态与恢复

netifd 的 `up` 缺失或为 null 时，WAN 状态为未知。载波丢失或状态未知时清除该 WAN 的缓存 uptime。恢复后在下一次有效的 netifd 刷新前，uptime 为 0，表示尚无新基线。诊断与系统页均在样本无效、样本来自未来或样本年龄超过两倍采样周期加 2 秒时报告过期。

软硬件卸载开关取自 UCI，无法据此确认实际加速路径。读取失败或配置值无法识别时报告 `offload_unknown`。同一接口代次及相同规则的 nft 失败重试间隔为 30 秒。规则内容或接口代次改变后，下一轮采样可立即尝试。保存配置后，需等待规则加载和连续有效采样，再核对覆盖。

诊断页和服务页显示实际覆盖秒数。仅完整覆盖显示 100.0%，零覆盖显示“无覆盖”。不足 0.1% 或超过 99.9% 的部分覆盖分别显示 `<0.1%` 或 `>99.9%`。
