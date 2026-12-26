# 设备档案

配置为空对象。模块只读取本机 DHCP 租约、所有已识别 LAN 的邻居表、连接跟踪表及已有采样，不主动探测。MAC 键采用 d: 加小写冒号地址。保留至多 512 个原始档案，满额时 list.full 为真，不淘汰归档。厂商仅匹配内置常见前缀。

- devices.list 接收 {}，返回 {devices,full}。每项扩展 DeviceInfo，含 profile（name、group、note、kind、icon、tags、pinned、archived）、vendor、fresh（首次发现后一天）、online（累计秒）、continuous（连续秒）、known（已判定秒）、addresses（每个成员最近的 IPv4、IPv6 地址，含 key、ip、at）。状态为 online、unknown 或 offline。流量、可达邻居或近期双向连接支持在线，租约或陈旧邻居单独存在时保持待确认。缺少有效采样不计时。合并时从主档案延续在线统计，合并期间按成员在线时间并集计时，各原始成员仍独立计时。拆分后恢复原始成员统计。
- devices.detail 接收 {key,from,to,zone}，按成员键查找逻辑档案，区间为正 Unix 秒，最长 93 天。返回 {device,connections,periods}。device 另含完整保留的 addresses 和 timeline（at、state）。connections 为可用连接摘要字符串数组，缺失来源时为 null。periods 包括 selected、today、week（周一开始）、month、history（保留期）、current，均含 down、up、seconds，零覆盖时数值不可用。selected 附 peak（双向 B/s）、peakAt、sharePct、rank，按逻辑设备统计。曲线沿用原始键，合并另提供 series（最多 96 个区间的平均 B/s，无覆盖为 null）。页面另读取 alerts.history({key}) 及 traffic.services({from,to})，失败时独立提示。
- 管理写 devices.update 接收 {keys,profile}，仅修改提供的字段。名称和备注分别至多 64 和 160 字节，组名 32 字节，标签至多 8 个各 24 字节，类型及图标限内置选项。devices.merge 接收 {keys}，首项为主档案，合并后最多 8 个成员。devices.split 接收 {keys}，解散所选逻辑组。批量最多 64 个唯一主键，整体校验后生效，返回 {}。无效参数返回 invalid_arguments，未知操作返回 unknown_method。

快照保存原始档案与成员关系，地址和状态变更分别滚动保留最近 8 和 16 条。若快照超过 1 MiB，优先缩短旧时间线和地址记录，完整保留用户资料和成员关系。重启后待重新确认在线状态。发布 devices 快照及 device.new、device.online、device.offline 事件。
