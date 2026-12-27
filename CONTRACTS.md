# WRTFlow 2 接口契约

## 时间序列和身份

- 保留 `Query{From,To,Target}`、`Entity`、`Frame{Start,End,Clients,Values}`、`Value{Key,Bytes}`、`Bytes{Down,Up}` 的既有字段和位置。时间戳为 Unix 秒，区间为 [from,to)。速率为 B/s，延迟为 ms，占比字段名带 Pct 时取 0 至 100，覆盖时长为秒。未知为 null、字段缺失或无覆盖，不填零。分段取整数前缀差，禁止重复计量。
- `wan` 是去重后的 WAN 总量。`i:<ifname>` 为接口，`d:<mac>` 为小写带冒号 MAC，`devices` 为全部终端，`router` 为独立本机计数，`unattributed` 仅用于独立测量，`ipv4`、`ipv6` 为终端分族合计，`lan` 为可选局域网，`s:<id>` 为服务。其他维度不能以 `d:` 开头。除 wan 外每个 Value 有同键 Entity。服务、代理、测速、分族统计都是独立视角。新键不进入旧网卡列表。
- 保留原有 /data 和 CLI query 的请求格式，含 93 天单次限制。/data 走 history.dashboard，CLI query 走物理键兼容视图。长周期分析走独立接口。设备合并不改历史键。逻辑设备用主 MAC 的 d: 键，Members 是包括主键在内的全部原始 d: 键。分组采用原始键集去重求和。全局时间区间由浏览器传递，日历接口附 IANA 时区。
- 采集器扩展点由 B 负责。保持 Sampler.observe(now int64) (Observation,error) 与现有接口。Observation 新增经公共类型传递的 Telemetry 字段。F 保持既有 History.query 和 Store.load/save，提供 h.snapshot() *History 复制帧头和可变索引并共享不可变值，支持并发保存和查询。

## 模块边界

公共类型见 `daemon/platform.go`。每个模块通过 `register(name, func() Module)` 注册每个运行实例独立的闭包。严禁跨模块访问私有状态。

- `Validate(json.RawMessage) (any,error)` 为无副作用的严格解码及范围校验，空对象给出安全默认值。`Apply(*Runtime, any)` 接收已校验类型。配置由平台串行提交。原子替换前失败时原配置继续生效。替换成功但目录同步失败时，新配置立即生效，返回 `config_sync_uncertain`，调用方须先重读。凭据字段统一以 `secret`、`password`、`token`、`apiKey` 或 `url` 命名，私有地址若嵌入凭据也须视为秘密。配置读取统一脱敏，返回的掩码表示保留原值，显式空串清除。禁止填入日志、事件、响应和状态快照。
- `Read` 和 `Write` 各自接收 ctx、runtime、操作名和 JSON 对象。Read 无副作用。写权限由网关检查。错误返回稳定英文下划线代码，未知操作返回 errMethod。模块使用 `decodeArgs(raw,&v)` 严格解码。
- `Sample(*Runtime, Sample)` 在采集锁外顺序执行，只做有界内存工作，不能发起外部 I/O。顺序为 devices、quality、alerts、integrations，其余按名称。使用 `Run(context.Context,*Runtime)` 处理长时任务。事件回调异步、有界，不持锁互调。持久化通过 `Snapshot() any` 返回只读副本，`Restore(json.RawMessage) error` 先验证再替换。单独状态限额见平台代码。
- `Runtime.History()` 返回快照，`Status()` 返回状态，`Latest()` 返回最近观测。设备发布 `SetDevices([]DeviceInfo)`。质量、告警、系统、代理发布 `SetSignals(source,map[string]float64)`，读取 `Signals()` 得到带来源前缀的键。删除或未知值直接省略。
- 信号包括 `quality.wanDown`、`quality.redials`（最近一小时）、`quality.ipv6Down`、`quality.dnsDown`、`quality.rtt`、`quality.lossPct`、`quality.jitter`、`alerts.active`、`system.storagePct`、`system.storeFailed`、`system.collectorFailed`、`nikki.down`。布尔量用 0/1。
- `Runtime.Emit(kind,key,message,level)` 发布 Event。kind 采用 `device.new`、`device.offline`、`device.online`、`wan.down`、`wan.up`、`wan.redial`、`wan.ip`、`system.start`、`system.gap`、`system.storage`、`quality.change`、`speed.complete`、`nikki.down`、`nikki.up`、`alert.open`、`alert.recover` 等。level 为 info、warning 或 critical。事件键为对象 ID，无秘密。

## 传输

- 版本 1 请求为 `{"version":1,"method":"quality.summary","args":{}}`。返回 `{"version":1,"data":...}` 或 `{"version":1,"error":"code"}`。读写由独立路由决定，不能在请求体自选权限。配置采用 `config.get` 与 `config.set`，参数为 `{module,config?}`。响应含 `config`。管理写经 LuCI 会话、写 ACL 与 CSRF 校验，凭据不进入 URL 和进程参数。
- 业务前缀为 traffic、devices、analytics、quality、alerts、integrations、storage、system。通用 `events.list` 按序号读取。所有方法先在各自 `contracts/<name>.md` 声明输入、输出、限制、可用性，之后实现。未声明的跨模块依赖通过本文件修订。
- 领域页面位于 `web/features/<name>.js`，同名 CSS 由构建机打包。导出 `mount(root, ctx)`，可异步，返回可选清理函数。容器由外壳管理，页面切换时取消，自动刷新不应破坏已编辑的表单。ctx 提供 `read(method,args={})`、`write(method,args={})`（解包 data 或抛错误）、`config(module)`、`save(module,config)`、`go(view,target?)`、`toast(text)`、`refresh(fn)`（注册刷新函数）、`signal`、`from,to,now`（已解析的正数）、`zone`、`target`、`privacy`、`bits`、`writable`、`data`（旧 Result）。复用 web/lib.js，所有外部文本转义。使用内置图标，无外部资源。各模块独立 CSS 前缀。
- 页面名称为 analytics、quality、services、alerts、diagnostics、settings、integrations。devices 在既有列表和详情增加独立容器。settings 为系统/存储与偏好设置，链接到 integrations。保留 overview、devices、interfaces 和 LuCI 转发规则。

## 联调补充

history.dashboard 的参数与 history.query 相同，返回使用当前设备合并关系的行、当前速率及曲线，供 LuCI /data 使用。按原始键逐项裁剪后再求和，避免不同查询的小数舍入误差。单独的 history.query、裸套接字查询与 CLI query 仍按原始键读取。逻辑组中主键只有在线记录时也能打开详情。合并、拆分不重写存量文件。

Runtime.Checkpoint(name) 允许外部发布模块先同步保存不含秘密的协议状态，防止重启遗留实体。调用方必须先释放模块锁。所有配置写入在合并掩码前递归检查重复字段。事件分发常备 128 项缓冲，突发时额外容纳 2048 项，超出上限记录 runtime.eventDrops。

## 组合回归修订

- History.orderedTiers() 以时间递增顺序提供只读帧切片，先包含等待持久化的受保护分片，再包含常规层。聚合禁止直接遍历 h.tiers。短区间优先用 h.visit，长查询须保留超时和取消检查。
- 设备页 ctx.from、ctx.to 与已显示的 data.from、data.to 相同。设备更新、合并或拆分成功后调用 ctx.invalidateHistory()，外壳重读当前区间的逻辑排行，保留暂停状态和筛选。该方法不等待刷新完成。
- storage.status 的每项 backups 增加不透明的 ref。storage.restore 和 storage.delete 需传入该项原始 name、ref 及 confirm，目录、文件身份或清单已变时拒绝执行。每次管理操作返回 {accepted:true,jobId:string}。状态中 jobId 表示最近的任务，jobs 是最近 8 条管理任务的 {jobId,op,result,at} 数组，result 为 running、ok、failed。多会话以 jobId 核对结果，清单缺项不能用来判断操作成功。切换目录后立即清除旧清单，由工作线程重新读取。

## 多会话与采样时效

- config.get、config.set 在 data 中增加不透明字符串 revision。页面通过 ctx.config 和 ctx.save 自动记住并回传对应配置的 revision，ctx.revision(module) 返回页面最后实际读取或保存的版本。revision 在每次配置改变或服务重启时更新，过期写入以 config_changed 拒绝。集成、质量与告警模块写回掩码，以及开启 MQTT 清理时必须带正确版本。
- integrations.summary 和 storage.status 返回与当前配置一致的 revision。若与页面版本不符，禁止依据旧表单发起确认、恢复或删除。integrations.confirmCleanup 由 gateway 与 web/api.js 自动在参数中校验和传递 revision，领域操作仍然只处理 ref 和 confirm。
- 采样器把失去载波后尚未重新基准化的 netifd uptime 标记为未知，避免恢复事件与下一次刷新按两次重拨计数。Runtime.SampleInterval() 返回采样周期秒数，诊断按照两倍周期另加两秒判断过期。

## rpcd 大响应

LuCI 经 ubus 回退读取时，保留 request 输入和 response 字符串。超过安全单次消息大小的响应由 rpcd 插件以有界分块返回，next 非空时使用相同操作及 cursor 请求后续部分，连接各 response 字符串后一次解析。分块保留原响应的字节、整数和时序一致性，不重新查询。临时分块限时、限量并仅限本机私有运行目录。原生结构化 ubus 超限时返回 response_limit，客户端可选择字符串接口。Unix 套接字和带 socket 扩展的 LuCI 仍使用现有协议。任何情况下禁止因传输失败重放管理操作。

## 并发编辑与主动操作

- 带副作用的 quality.speedInstall、quality.speedServers、quality.speedRun、quality.speedCancel、alerts.test、alerts.ack、alerts.mute 和 integrations.confirmCleanup 必须使用页面已读取的模块 revision。网关持有管理锁时检查并移除该参数，模块只接收原业务参数。旧版编辑页面重新读取配置后再提交。storage 各管理操作接受并校验 revision，恢复和删除还需要匹配 ref。
- ctx.save(module, config, revision) 优先使用显式版本，再使用配置对象读取时的版本。ctx.revision(module, original) 可锁定原始表单对象的版本。重新构造 payload 时由编辑器保存并传入读取时的版本。已打开的 MQTT 目标发生变化时必须先单独保存，禁止在同次请求执行清理。
- 设备批量操作允许附带 expected，以逻辑设备键映射到编辑开始时的设备版本。设备模块生成不含个人信息的版本串，只在档案字段或成员关系变化时改变，普通采样不改变版本。任意目标版本不符时，以 device_changed 拒绝整个批次。既有无版本脚本仍可直接提交。写入已在内存生效但状态未写入时返回 state_not_saved，页面主动重读并提示风险。
- devices.list 允许 limit 和 offset 分页，省略时保留全部设备的读法。分页时返回 total，列表编辑器不依赖一次响应容纳所有设备的完整长备注。响应过大必须明确报错。设备页不得静默丢弃草稿。
- storage.status 中 earliest 反映磁盘清理后仍保留的最早历史，memoryEarliest 为当前可查询历史。lastBackupSuccess 和 lastBackupFailure 记录本次运行中当前目标的最近结果时间。backupProblem 区分 manual、scheduled、both 和 inventory。信号 backup.failed 计入 system.storeFailed。
- alerts.status、alerts.history 和 quality.summary 与 integrations.summary 一样，返回查询期间保持一致的模块 revision。状态查询跨越配置变更时返回 config_changed。

## 并发读写和恢复

- `alerts.ack` 除模块版本外，必须提交 `states[id].incidentRef`。恢复后再次触发会更换引用。旧实例报 `incident_changed`，静默仍作用于规则。
- `integrations.metrics` 在导出前后校验配置版本。跨版本返回 `config_changed`，成功时仍返回文本。只读请求在并发配额已满时最多等候 350 毫秒，连接池上限 8，查询及排队合用 5 秒期限。管理套接字独立，管理操作不重放。
- `devices.list` 支持 offset、limit、catalog。设备写入可以带完整 expected 版本映射。设备清单的分页与 rpcd 传输层的游标互相独立。详见 [设备契约](contracts/devices.md) 和 [传输契约](contracts/router-transport.md)。
- 分析页面用 `ctx.explicitRange` 识别用户切换区间。暂停应冻结轮询并保留主动查询。写入提交状态尚未确认时，旧报表不得作为已核实的结果导出。
- 归档清理、手动备份、定时备份和恢复的暂存名均受目录项上限约束。与活动历史共用目录时，为原子替换留出一个名额。首次创建嵌套目录前检查上级预算。

## 计量边界与故障回执

- `history.dashboard`、设备详情、流量分析、告警及诊断终端合计按首次发现边界裁剪每条物理列，再按当前逻辑身份合并。首次证据在合并段内部时，按首次证据之后的有效区间分配字节。诊断的采集秒数表示链路覆盖，独立于单台设备何时出现。兼容查询 `history.query` 保留整帧分摊。
- `config_sync_uncertain` 与 `state_not_saved` 表示操作已生效但持久化结果需核实。先重读再决定如何处理，特别是测试通知、测速、确认和静默。不从错误推断未执行，也不在页面自动重复提交。
- 标量和版本不能以 null 清空。服务端返回的空集合若为 null，可在相同字段仍为空时回传。主动清空列表用 `[]`。字段名、掩码、变更版本和调用示例见 [API.md](API.md)。
- `unattributed` 只代表独立的未归属计数源。无此来源时显示未知。禁止把有符号对账差异改名为未归属，或把代理、服务、测速字节再加回 WAN。
- 质量指标标示端点和路径，来源是本机观测。主动测速、大流量请求、通知、遥测和第三方控制器均由管理员显式启用。部署动作不附带启用这些选项的权限。

## 2.0.0-r2 对账补充

`traffic.diagnostics` 兼容新增 `commonWAN`，格式为 `{down,up,seconds}`。只加总 WAN、终端与本机同时有读数的区间，秒数同 `difference.seconds`。各方向差异率采用该方向有符号差异除以该方向共同覆盖的 WAN 字节，合计采用上下行字节之和。共同覆盖缺失、分母为零或读取旧版响应时显示未知，禁止用全时段 WAN 代替分母。无独立证据时未归属一律显示不可用。IPv6 当前选定 WAN 地址与选定时段终端计量覆盖分别说明，无法观测不能推断断网。详见[计量契约](contracts/traffic.md)。

## r2 的附加读数和交互约定

- `system.status.timeSync` 取 `synchronized`、`unsynchronized` 或 `unknown`，只反映内核对校时的报告。`clockStable` 继续判断增量计算是否安全。已确认不同系统启动身份时记录 `system.reboot`，普通服务启动保留 `system.start`。`system.summary.interval` 和 `saveMinutes` 为生效中的秒数和分钟数。
- 设备档案及详情可返回 `lastOnline`，时间为 Unix 秒，零或省略表示无确认在线证据。连接明细保持原有上限，另用 `connectionCount` 和 `connectionsTruncated` 表示观测到的连接总数与明细截断，未取得数据时不返回总数。地址历史按成员和地址族记录变化，重复出现时保留先后顺序。列表 `profile.icon` 和仪表盘 `row.icon` 只接受本地图标名称。
- `quality.summary` 的实时目标区分显式 IPv4、IPv6 和未知族。不同端点的记录不得因重用显示 ID 而聚合。接口变化、已确认外部地址变化、PPPoE 拨号和普通重连分别标记。可选 `publicip` 探测只接受用户指定的 HTTPS 纯文本 IP 端点，发送最少信息，地址不明时不推断。`quality.publicIPChanged` 和 `quality.pppoeRedials` 分别表示确认的公网地址变化和近一小时确认的 PPPoE 重拨次数。保留 `wan.ip`、`wan.redial` 的原接口级语义。告警可独立选择公网变更和 PPPoE 重拨，小时增幅评估可读最近基线及测量覆盖。
- `web/lib.js` 的 `units` 跟随字节单位偏好切换，`bitrateUnits` 始终十进制。图表可按 `units[1]` 是否为 `KiB` 区分进制。`stamp(t,'display')` 是用户选定的日期和时分秒，`export`、`input` 保留稳定的传输格式。自然周从浏览器当地周一零点开始，自然月从一日零点开始，截止到实际已过时间。保留滚动 7、30 天。分组排行展开成员、选择设备进入原详情，避免把组名写进 URL。
- 旧数据缺少新证据时显示未知。未配置任何新功能时，现有配置须可原样加载。新增目标、规则和历史需按[回退指南](MIGRATION.md)保留升级前的私有状态，禁止向旧解析器盲目覆盖。

`analytics.report.groups[].deviceIndexes` 按同一份报告的 `devices` 数组提供从零开始的下标。设备目录未知、索引重复或越界时不拼接其他时刻的数据。旧版未返回成员索引时，分组排行仍可查，展开成员显示不可用。

### 主图的事件与时间

`history.dashboard.events` 可选，元素与 `events.list` 一致，从最近 256 条中保留落在实际查询区间 `[from,to)` 的记录，排除未来时间。原始物理列接口 `history.query` 不附带事件。总览的最近事件列表继续使用 `system.summary.events` 最多 32 条。设备和接口页可以随主图取得同一时段标记，避免额外聚合查询。隐私模式隐藏标记，导出流量时不带事件详情。

### r1 兼容状态与扩展证据

原始 `devices.state.gz`、`quality.state.gz` 保持 r1 可解码的字段集合。独立的私有 `devices-extra.state.gz` 和 `quality-extra.state.gz` 只记录扩展证据，按原始状态 JSON 的 SHA-256 绑定主文件。额外证据缺失、损坏或与主文件不符时不得覆盖主档案。扩展记录失效时，原有档案、基础观测、已累计时长与历史记录仍可用。降级前先制作完整私有备份，停用旧版无法识别的探测类型和规则。

存储层接收 `splitDeviceState(in map[string]deviceRecord) (base map[string]deviceRecord, evidence any)` 与 `splitQualityState(in qualityHistory) (base qualityHistory, evidence any)`。无扩展证据时返回 `nil`。恢复入口 `joinDeviceState(base, evidence json.RawMessage) (json.RawMessage, error)` 和 `joinQualityState(base, evidence json.RawMessage) (json.RawMessage, error)` 只补回新字段，补完后仍执行各模块的完整校验。主档及扩展各自的 JSON 上限为 1 MiB。

## r3 的 PPPoE 对照和计量选择

- `WANState` 新增可选 `carrier` 和 `counterDevice`。`device` 保持 netifd 三层接口，仅在协议为 `pppoe` 且存在不同的合法 `device` 与 `l3_device` 时设置 `carrier`。`counterDevice` 为当前选定的计量接口名，不能证明当轮增量有效或查询区间有覆盖。网络质量、服务、本机入站出站和终端过滤继续使用原来的三层设备和网络边界。
- `traffic.diagnostics.pppoe` 可选数组，按当前选中的逻辑外网给出 `{name,logical,carrier,source,session,underlay}`。`logical` 是 PPP 接口名，`carrier` 是承载接口名，`source` 为 `logical`、`carrier` 或 `unavailable`。`session` 和 `underlay` 都是 `{down,up,seconds}`。取所选时间内这两个接口原始列均有读数的相同区间，保持字节裁剪和秒数一致。秒数为零时未知。显示的是当前映射的接口历史，无法证明历史上始终为同一拓扑或会话。接口列进入 WAN 汇总最多一次。字段和告警均不影响原有有符号差额。
- 若下载或上传方向的两层字节绝对差达到 128 KiB 且不低于较大读数的 15%，诊断返回一条 `pppoe_gap` 提示。阈值仅用于引导检查。封装、共享承载和流量卸载都可能影响差异。不能仅凭差值确认卸载或归因到代理。
- `traffic` 配置可选 `pppoeCarriers`，键为 `wans` 中明确选择的逻辑网络名，值为此 PPPoE 网络的独占承载接口名，最多八项，禁止重复承载或使用回环设备。默认空映射，空映射持久化省略。只在管理员明确设置后影响后续 WAN 汇总，旧历史不回算。应用新的来源时重新建基线。默认逻辑计量遇到上下层重叠时可排除底层并提示 `wan_overlap`。网络变更、接口重建、绑定不符、非 PPPoE、共用承载或上下层重叠导致任一在线线路的显式绑定失效时，整个区间的 WAN 汇总留空并提示 `pppoe_conflict`，各有效接口的原始列仍保留。已确认离线的线路保留原有多 WAN 行为。所选外网中每条路径只取一个计数器，服务和探测仍跟随逻辑接口。
- 旧版不认识 `pppoeCarriers`。回退前清空并保存，或恢复与原包配套的配置。保留原生接口列、独立路由器流量及负差异。透明代理、路由器反代和旧中继可能观察到同一业务的不同连接，不能把终端和本机相加作为外网总量。旧中继规则只匹配解析到的 LAN 接口，规则存在不代表已经测到了流量。
- 若历史实体把任一层标为 LAN，方向和 WAN 定义不同，诊断提示 `pppoe_direction`，对应对照行共同覆盖为 0，保留两层各自的接口历史。现有格式没有逐帧保存角色，跨拓扑变更不能假定方向恒定。显式绑定的接口重建当轮可保留映射，实际来源为 `unavailable`。默认计量时当轮仍可能返回 `logical`。相互矛盾的真实下层和缓存映射未解除前持续拒绝承载计量。
- `traffic.pppoeCarriers`、`counterLimits`、`localCIDRs` 的直接键是接口或网络标识符，允许与凭据键同名。仅这一层按标识符处理，值仍需通过各自的领域校验。其他模块和嵌套字段沿用凭据掩码。旧中继的网关与接口按最长直连前缀匹配，等长时保留配置顺序，禁止因排除规则改用较宽网段。

## 2.0.1-r2 · IP 层共同覆盖

`traffic.diagnostics` 保留全部原字段和原符号。可选 `reconciliation` 仅在区间内有共同覆盖时提供。其 `seconds` 是下列各项均有效且原对账有效的共同秒数。`rawWAN`、`rawDevices`、`router`、`reference`、`clients`、`local` 均为非负 `{down,up}` 字节数，分别对应原 WAN、原终端、本机 WAN、PPPoE 会话 IP、终端 IP 和本机承接的终端 IP 段。`rawDifference` 和 `difference` 为有符号 `{down,up}`。每个方向分别计算，原差额等于 rawWAN − rawDevices − router，IP 差额等于 reference − clients + local − router。百分比按双向差额之和除以对应的双向 WAN 之和计算。分母为零时无百分比。`history` 是与顶层 history 对齐的 IP 差额桶，结构仍为 `{from,to,seconds,down,up}`，零覆盖表示缺测。旧客户端可忽略扩展，旧帧不回填。

采集使用 `recon:wan`、`recon:clients`、`recon:local` 独立历史列，角色为 `diagnostic`。只在确认独占的普通以太网 PPPoE 会话、已知 LAN 封装和有效计数器基线时提供。客户端段可能包括透明代理、DNS 重定向和旧中继，不能推断具体程序。本机主动访问和代理上游都保留在 router 中。缺失、重置、拓扑冲突或未验证的封装不得用零或差额替代。不得以此修改 WAN 来源、原终端计量或账单历史。

### 2.0.1-r3 兼容修订

外部契约不变。小于 46 字节的 IP 数据报可能在封装之前或之后补齐长度。对于短帧，匹配会话后必须核对 PPPoE 声明长度和 IPv4 总长度或 IPv6 负载长度。只计 IP 首部给出的总字节数。长度矛盾、证据缺失或实际字节超过允许的两层填充上限时，保留原始列并省略该帧 IP 对账。禁止给既有缺口补写估算。

### 2.0.1-r4 出站填充

真实承载可在补齐 46 字节的以太网净荷之后再加 PPPoE 头，PPP 的长度声明也随之包含这部分填充。仅在会话、方向、IP 协议和版本已校验的出站链上，当实际长度恰好 68 字节、PPPoE 声明恰好 48 且 IPv4 总长度在 20 至 45 或 IPv6 负载长度在 0 至 5 时，将其按内层 IP 长度计入对应短帧计数器。保留原始观察字节。入站、长度偏一、错误协议和异常累加继续执行原检查。API、历史、覆盖与原始 WAN 口径不变。
