# traffic 计量契约

配置由 config.get/set 管理。空对象沿用启动参数中的 WAN、LAN 和旧 relay。wans、lans 各接受最多 8 个 UCI 逻辑网络名，可选 VLAN、访客网络。excludeInterfaces 接受最多 16 个实际接口名，excludeCIDRs 接受最多 32 个规范网段，作用于终端与服务筛选，不改变接口原始字节。localCIDRs 以逻辑 LAN 名为键，每个值为附加本地网段数组，合计最多 32 条，支持无接口地址的下游路由前缀。lanTotal 开启可观测 LAN 互传计量。仅在 forward 统计选定 LAN 之间、双方均属于本地前缀且未发生 DNAT 的连接，每包计一次，原向记下载、回复记上传。桥内直通及未跟踪流量不可见。autoServices 开启每 30 秒读取本机 firewall redirect。以上两个开关默认关闭。services 最多 32 个手动服务，每项含 name、ip、proto（tcp 或 udp）、port（后端端口）、external（原始目的端口），端口为 1 至 65535。手动优先，相同端点与外部端口去重，合计最多 32 项。仅支持单播地址和单端口。配置不发起网络请求。

只读方法均接收 Unix 秒 {from,to}，左闭右开，最长 93 天。未知操作返回 unknown_method，参数错误返回 invalid_arguments。

- traffic.services 返回 {services:[{key,name,ip,proto,port,external,down,up,seconds,hairpinDown,hairpinUp,hairpinSeconds}]}。仅返回有历史记录的服务，seconds 为 WAN 入站覆盖，hairpinSeconds 为 LAN 回流覆盖。零覆盖时忽略对应字节。s: 键按协议、后端地址与两端端口生成，回流使用独立的 hairpin: 键。历史名称取最新标签。
- traffic.diagnostics 返回 {telemetry,hardwareOffload,meters,history,difference,issues}。meters 按 wan、lan、router、ipv4、ipv6、devices 等键提供 {down,up,seconds}，无覆盖则省略。hardwareOffload 为最近采样的硬件卸载开关。difference 按共同覆盖时段汇总差值和秒数，零覆盖时忽略字节。history 最多 96 桶，每桶含 from、to、seconds，仅同时覆盖 WAN、终端和本机时计算有符号 down、up 差值，公式为 WAN 减终端减本机。差值包含封装、代理、卸载和统计边界差异，不能当作未归属流量。无独立来源时省略 unattributed。issues 含 level、code、message、advice，描述当前影响和处理建议。

全部历史通过公共 Frame 和 Entity 持久化。LAN 入口与出口按 MAC 和 IP 计量并排除已配置的本地对端。老 relay 仍按精确网关和后端端口匹配，会包含路由器主动连接。独立服务计量在 inet forward 依据 DNAT 状态、连接方向和原始目的端口统计，不覆盖本机代理重新建连。公网指从选定 WAN 进入，不能证明远端地址可公网路由。硬件加速和软件流卸载均可能绕过 forward。路由器本机按 WAN input/output 独立统计。配置变化、计数器重建、集合满载或不可用时保留缺口，不补零。各视角不能相加。
