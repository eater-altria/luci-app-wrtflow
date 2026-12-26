# 设备档案

配置为空对象。模块只读取本机 DHCP 租约、所有已识别 LAN 的邻居表、连接跟踪表及已有采样，不主动探测。MAC 键采用 d: 加小写冒号地址。保留至多 512 个原始档案，满额时 list.full 为真，不淘汰归档。厂商仅匹配内置常见前缀。

- devices.list 接收 {}，返回 {devices,full}。每项扩展 DeviceInfo，含 profile（name、group、note、kind、icon、tags、pinned、archived）、vendor、fresh（首次发现后一天）、online（累计秒）、continuous（连续秒）、known（已判定秒）、addresses（每个成员最近的 IPv4、IPv6 地址，含 key、ip、at）。状态为 online、unknown 或 offline。流量、可达邻居或近期双向连接支持在线，租约或陈旧邻居单独存在时保持待确认。仅在采样有效、终端计量有覆盖且前后状态一致并已判定时累计时长。其他计量维度的局部异常不打断终端计时，卸载风险仍由计量诊断单独提示。合并时从主档案延续在线统计，合并期间按成员在线时间并集计时，各原始成员仍独立计时。拆分后恢复原始成员统计。
- devices.detail 接收 {key,from,to,zone}，按成员键查找逻辑档案，区间为正 Unix 秒，最长 93 天。返回 {device,connections,periods}。device 另含完整保留的 addresses 和 timeline（at、state）。connections 为可用连接摘要字符串数组，缺失来源时为 null。periods 包括 selected、today、week（周一开始）、month、history（保留期）、current，均含 down、up、seconds，零覆盖时数值不可用。首次发现前仅统计明确记录成员计数的帧，缺少覆盖时不生成峰值、占比或排名。current.seconds 表示覆盖秒数，当前速率用字节数除以 current.rateSeconds（单调采样时长）。仅当最新有效终端样本与最近 15 秒内的历史帧起止一致时提供该分母，缺失时显示“—”。selected 附 peak（双向 B/s）、peakAt、sharePct、rank，按逻辑设备统计。曲线沿用原始键，合并另提供 series（最多 96 个区间的平均 B/s，无覆盖为 null）。每段从 from 起按 ceil((to−from)/96) 秒划分，末段截至 to。合并曲线支持点按柱形、拖动滑块和键盘逐段查看，零速率和无采样分开显示。页面另读取 alerts.history({key}) 及 traffic.services({from,to})，失败时独立提示。
- 管理写 devices.update 接收 {keys,profile}，仅修改提供的字段。文本长度按原文 UTF-8 字节数校验，不计 JSON 转义。名称和备注分别至多 64 和 160 字节，组名 32 字节，标签至多 8 个各 24 字节，类型及图标限内置选项。devices.merge 接收 {keys}，首项为主档案，合并后最多 8 个成员。devices.split 接收 {keys}，解散所选逻辑组。批量最多 64 个唯一主键，整体校验后生效，返回 {}。无效参数返回 invalid_arguments，未知操作返回 unknown_method。

快照保存原始档案与成员关系，地址和状态变更分别滚动保留最近 8 和 16 条。若快照超过 1 MiB，优先缩短旧时间线和地址记录，完整保留用户资料和成员关系。若裁剪至 8 条时间线和 4 条地址后仍超限，快照以 text64 标记使用 Base64 编码的主机名、名称、分组、备注和各标签，再缩短历史。恢复时解码并按原文字节校验，兼容无标记旧档。重启后待重新确认在线状态。发布 devices 快照及 device.new、device.online、device.offline 事件。

## 峰值口径

devices.detail 的 periods.selected 保留 peak 和 peakAt，表示所选区间内双向合计的最高帧均速及该帧在区间内的起点。frameDown、frameUp 分别为下载、上传的最高帧均速，含 rate（B/s）、at（区间内起点）、seconds（原帧秒数）。同一帧先按成员合计再比较。旧档或多 MAC 仅展示帧均速，无法还原帧内瞬时峰值。

单 MAC 另从 F01 的 h.peak 获取 measuredDown 和 measuredUp，各含 rate（B/s）、at（原始采样起点）。两个方向独立，缺测、旧档无索引或所存峰值落在查询区间外时省略对应字段。截断聚合桶时可能丢失次峰。不同方向和不同成员的实测峰值都不能直接相加。

## 可选本地厂商库

Linux 上可由管理员放置 /etc/wrtflow-oui.txt，UTF-8 纯文本，每行一个 24 位前缀和厂商名，以空格或制表符分隔。支持 AABBCC、AA:BB:CC、AA-BB-CC 及 IEEE 文本中的 (hex) 和 (base 16) 标记。示例为 `00:11:22 Example Networks`。忽略注释、无效行、组播和本地管理地址。厂商名最长 96 字节，同前缀以首个有效名称为准。匹配优先于内置库，私有地址始终显示为私有地址。

文件须为 root 所有的普通文件，禁止符号链接和组或其他用户写入，最大 4 MiB，单行小于 4096 字节。建议以 0644 权限原子替换，每 20 秒检查文件和待识别前缀的变化。缺失、权限不符、超限或读取失败时退回内置库。只在内存缓存本机设备匹配结果，不写入快照，不上传地址，也不自动下载数据库。

## 关联证据与时间边界

devices.detail 另返回 serviceEvidence，按 s: 服务键记录成员后端地址与服务计数帧相交的最近观测秒。采样末秒可作为该帧的观测证据。若区间内其他逻辑设备也记录同一地址，则不关联。服务总量来自 traffic.services 的所选区间，WAN 与回流分别按 seconds 和 hairpinSeconds 判断覆盖。地址观测只能提示候选服务，不能证明整个区间内流量都属于该设备。未保留相交地址证据时不推断归属。

详情查询各成员和当前非空分组的 alerts.history，按目标键、规则、时间及事件类型去重。当前分组仅表示查询当下的归属，无法还原历史分组。开启隐私模式或撤销写权限会清除编辑状态。日、周和月从当地首个有效时刻开始，午夜重复时取第一次。时钟回拨时清除未来的状态变更和地址证据，重建采样基线，保留已累计秒数。

## 版本与分页

devices.list 的空参数仍请求全表，超出网关响应上限返回 response_limit。传入 limit（1 至 128）或 offset（0 至 512）时启用分页，默认每页 128 条，从 0 起按逻辑主键升序排列。响应另含逻辑档案数 total 和目录标记 catalog。标记只跟随档案版本和归属关系变化。页面分段读取时校验标记和总数，变化时从头重读一次，不混用不同目录的分页结果。

devices.list 和 devices.detail 中每个逻辑档案都有不透明字符串 revision，普通采样、厂商和系统识别名变化不更新版本。devices.update、devices.merge、devices.split 可附带 expected 对象，其键必须与 keys 完全一致，值为读取时的 revision。结构错误返回 invalid_arguments。设备锁内逐一检查，任一主键失效或版本不符均返回 device_changed，整个批次不生效。省略 expected 的既有脚本保留原写入语义。

批量操作从勾选时保留版本，成员或资料变动后需重新选择。详情刷新仅同步未编辑的字段。相同字段有不同修改时可明确确认覆盖或放弃草稿，覆盖仍校验最新已展示版本。主键或成员发生变化时冻结原草稿的提交，禁止将草稿转移至新档案。手动放弃草稿需确认。收到 state_not_saved 表示内存已改变，页面重读档案并通知外壳刷新排行，提示重启可能丢失修改，不自动重放写请求。

页面用逗号或中文逗号分隔标签。标签内的逗号、中文逗号和反斜杠前加反斜杠转义，其他反斜杠原样保留。接口和快照仍使用原文字符串数组。
