# WRTFlow 2 接口指南

本文依据 `071d8ac` 的 [公共契约](CONTRACTS.md)、[LuCI 控制器](package/root/usr/share/ucode/luci/controller/admin/wrtflow.uc) 和 [守护进程网关](daemon/api.go)。产品版本为 2，调用协议仍为 **1**。守护进程只监听本机 Unix 套接字。浏览器通过已登录的 LuCI 访问。

**默认不外发。** 本文的读取示例不会开启探测、测速、通知、控制器轮询或指标推送。写操作请先确认目标与影响。设备地址、组名、事件、历史和存储路径仍可能包含私人信息，前端隐私模式仅控制显示。

## 快速读取

在已登录的 LuCI 页面中打开浏览器控制台执行。使用自定义 LuCI 挂载点时相应调整 `base`。示例只请求当前站点。

```js
const base = '/cgi-bin/luci/admin/status/wrtflow'
async function wrt(path, form) {
  const res = await fetch(base + path, {
    credentials: 'same-origin',
    cache: 'no-store',
    ...(form ? { method: 'POST', body: new URLSearchParams(form) } : {})
  })
  if (!res.headers.get('content-type')?.includes('application/json'))
    throw Error('请检查 LuCI 登录状态和路径')
  const reply = await res.json()
  if (!res.ok || reply.error || reply.version !== 1)
    throw Error(reply.error || String(res.status))
  return reply.data
}
const read = (method, args = {}) =>
  wrt('/api', { request: JSON.stringify({ version: 1, method, args }) })
const status = await read('system.status')
console.log(status.profile, status.last, status.issues)
const report = await read('history.dashboard', { from: -600, to: 0, target: 'wan' })
console.log(report.covered, report.total)
```

需要管理权限时可使用下列函数。定义函数不会发起写请求。每次写入使用当前会话的令牌，避免把令牌放入 URL、日志或命令行。

```js
async function manage(method, args = {}) {
  const session = await wrt('/session')
  if (!session.writable || !session.token) throw Error('当前会话无写权限')
  return wrt('/manage', {
    token: session.token,
    request: JSON.stringify({ version: 1, method, args })
  })
}
```

## 传输和权限

### LuCI

下表路径均相对 `/cgi-bin/luci/admin/status/wrtflow`。按 [菜单](package/root/usr/share/luci/menu.d/luci-app-wrtflow.json) 和 [ACL](package/root/usr/share/rpcd/acl.d/luci-app-wrtflow.json) 授权。读取需 `luci-app-wrtflow` 的 read 权限，包含 ubus `wrtflow.read`。管理需 `luci-app-wrtflow-manage` 的 write 权限，包含 ubus `wrtflow.manage`。交互式管理员还需读取会话。`luci-app-wrtflow-config` 管理 UCI `wrtflow`，与业务管理授权分开。

| 路径 | 请求 | 成功响应 |
| --- | --- | --- |
| `/session` | GET，沿用 LuCI 登录 Cookie | 版本 1 的 `data={writable,token}`。只读时 token 为 null |
| `/api` | GET 参数 `method`、可选 `args`（URL 编码的 JSON 对象，默认 `{}`），或 POST 表单 `request` | 只读结果。GET 由控制器补版本 1，方法最长 56 字节，args 最长 4096 字节 |
| `/manage` | 仅 POST 表单，同时传 `request` 与 `token` | 管理结果。检查登录会话、写 ACL 及匹配当前会话的 CSRF 令牌 |
| `/events` | GET，可带 `after`，优先使用 `Last-Event-ID` 请求头 | `text/event-stream`，按下文游标规则重连 |
| `/data` | GET，可带 `from=-600&to=0&target=wan` | `history.dashboard` 的裸 Result，成功时没有版本外层 |
| `/metrics` | GET，无参数，需显式启用 `integrations.prometheus` | `text/plain; version=0.0.4; charset=utf-8`。关闭或取不到文本时 HTTP 503，仍需 LuCI 读权限 |

POST 使用 `application/x-www-form-urlencoded`，`request` 是完整的单行 JSON 字符串，最长 73728 字节。不要直接提交裸 JSON 请求体。控制器优先使用 Unix 套接字，系统没有 ucode socket 扩展时使用 rpcd 桥接。连接失败后不会自动重放写请求。LuCI 结果标记 `private, no-store`。

### 协议 1

请求、成功和失败分别如下，每行是独立消息。

```jsonl
{"version":1,"method":"config.get","args":{"module":"system"}}
{"version":1,"data":{"config":{"profile":"standard","interval":5,"saveMinutes":15,"downMbps":0,"upMbps":0}}}
{"version":1,"error":"invalid_arguments"}
```

- `method` 为 `模块.操作`，模块名 1–24 个小写英文字母，操作名以小写字母开头，总长 1–32，可含大小写字母、数字及下划线。`args` 省略时补 `{}`，显式传入必须是对象。按实际字段名发送，不附加未知字段。写请求拒绝重复 JSON 键。
- 读写由入口决定。请求体不能提升权限。HTTP 200 也要检查 `error`。控制器参数、权限、连接失败通常分别是 400 `invalid_arguments`、403 `forbidden`、503 `unavailable`。`/data` 的入口校验失败为 400 `{"error":"invalid_query"}`，下游错误可能保留版本外层。登录失效还可能返回 LuCI 登录页。
- 网关错误包括 `unsupported_version`、`unknown_method`、`invalid_arguments`、`forbidden`、`busy`、`timeout`、`response_limit`、`operation_failed`。读取遇忙可退避，结果过大应缩小查询。写入超时或断连时先读回状态。`state_not_saved` 表示业务更新已在内存生效但快照保存失败。`config_sync_uncertain` 表示配置已生效但目录同步失败。两者都不能当作未执行处理。

### ubus、Unix 套接字和 CLI

在已安装并运行 WRTFlow 的 OpenWrt 本机，以获授权的账户执行下列只读命令。

```sh
ubus call wrtflow read '{"version":1,"method":"system.status","args":{}}'
printf '%s\n' '{"version":1,"method":"quality.summary","args":{}}' | /usr/sbin/wrtflow api
/usr/sbin/wrtflow query -600 0 wan
```

| 入口 | 读 | 写 |
| --- | --- | --- |
| ubus 对象 `wrtflow` | `read` | `manage` |
| CLI，标准输入传协议 JSON，标准输出读响应 | `wrtflow api` | `wrtflow manage` |
| Unix 流套接字 | `/var/run/wrtflow/data.sock` | `/var/run/wrtflow/manage.sock` |

- [rpcd 插件](package/root/usr/libexec/rpcd/wrtflow) 支持直接传 `version,method,args`，直接模式版本缺省或 0 时补 1。也可传 `{"request":"完整协议 JSON 字符串"}`，非空 request 优先，返回 `{"response":"协议响应 JSON 字符串"}`，需再次解析，可避开 ubus 对大整数的转换。插件外层输入上限 148480 字节，内层仍限 72 KiB。使用远程 rpcd 时由会话 ACL 授权。浏览器 CSRF 令牌只用于 LuCI 管理表单。
- 本机直连依赖私有目录及套接字权限。每次连接发送一帧 UTF-8 JSON，以 LF 结束，读取一帧后关闭。请求最多 72 KiB，响应最多 2 MiB，均另加换行。服务端读、写连接期限分别为 5、14 秒。读取并发按 lite、standard、advanced 分别为 2、4、8，管理最多 2 个连接，写操作串行，竞争可返回 `busy`。
- [CLI](daemon/main.go) 的 `query FROM TO TARGET` 和 data.sock 上带非空 target 的旧裸 Query 继续返回原始键的裸 Result。CLI 本地传输失败可能输出 `{"error":"unavailable"}` 并以 1 退出。进程退出成功也应检查业务错误。向管理员入口发送凭据时通过受保护的标准输入传递。

## 时间、单位与身份

- 时间戳为 Unix 秒，范围 `[from,to)`。日历计算使用 IANA 时区，例如 `Asia/Shanghai`。一般查询用正整数绝对时间，负起点和结束值 0 的特殊含义只适用于历史 Query。夏令时切换日可能不足或超过 24 小时。
- `down/up` 是下行和上行。流量以 B 计，速率以 B/s 计，测速吞吐和配置带宽用 Mbps，延迟用 ms，`Pct` 是百分数。`covered`、`seconds` 等覆盖时长以秒计。保留 64 位整数精度时需使用支持大整数的 JSON 解析器。
- 未知值可能为 null、字段缺失、空状态或零覆盖。覆盖为 0 时忽略相应计数。终端采集完整时，已知设备的稀疏缺项可表示空闲。采集失败、时钟跳变、无有效基线和归档缺口均不可补零。区间裁剪按整数前缀差分摊，均速按实际覆盖时间计算。
- `wan` 是去重后的出口总量，`i:<ifname>` 是接口，`devices` 为终端合计，`d:aa:bb:cc:dd:ee:ff` 为小写 MAC 键，`g:<组名>` 用于分组。`router`、`ipv4`、`ipv6`、`lan`、`s:<id>`、`hairpin:<id>` 分别是本机、终端分族、可选内网、服务与回流视角。`unattributed` 仅用于独立测量。各视角及代理统计不得与 WAN 重复相加。
- 逻辑设备以主 MAC 为键，`members` 含主键与原始成员。合并和拆分改变当前映射，不重写历史。服务端返回的显示名称和地址均按外部文本处理。

## 方法索引

以下各节列出 `args` 和成功时的 `data`。`?` 表示可选。除标明“写”的方法外，均走只读入口。配置统一使用 `config.get` 和 `config.set`。

### 配置与脱敏

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `config.get` | `{module}` | `{config}`，当前模块的脱敏配置 |
| `config.set`（写） | `{module,config}` | `{config}`，校验、规范化和脱敏后的完整配置 |

支持 `system`、`storage`、`traffic`、`devices`、`quality`、`alerts`、`integrations`。`devices` 配置只有 `{}`。历史、分析、事件没有配置入口。先读取，修改后提交完整单模块对象，缺省字段可能恢复默认值。每模块配置及规范化结果上限 64 KiB，集成模块另限 32 KiB。配置写失败可能返回 `config_write_failed`。

[配置处理](daemon/runtime_config.go) 将非空 `url`、`token`、`secret`、`password`、`apiKey` 等私密字段替换为字符串 `********`。原样回传表示保留，空字符串表示清除，启用状态下仍须满足必填项。字段名使用规范大小写。数组按 `id` 与 `kind` 的组合匹配旧项。更换地址不能沿用旧接收端的令牌或密码，缺少可保留值返回 `missing_secret`。不要把掩码作为新凭据提交。

### 系统与事件

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `system.status` | `{}` | `version,started,now,clockStable,last,status,profile,budgets,issues,signals,modules`。status 含下文历史状态字段，budgets 按档位给出 `heapMiB,readings,frames,readers` |
| `system.summary` | `{zone?}`，默认 UTC，最长 80 字节 | `today,month,online,downMbps,upMbps,signals,events,issues,activeAlerts`。两个 WAN 周期为 `{down,up,covered}` 或 null，事件最多最近 32 条 |
| `events.list` | `{after?,wait?}`，默认均为 0。after 为无符号序号，wait 为 0–3 整秒 | `{events,last,reset}`。游标等于当前序号时才等待，全局同时最多一个等待者 |

[系统配置](contracts/system.md) 的 `profile` 取 lite、standard（默认）、advanced。`interval` 为 1–15 秒，默认 5。`saveMinutes` 为 1–1440 分钟，默认 15。`downMbps/upMbps` 各为 0–1000000，0 表示未设置。`issues` 中系统诊断项含 `level,code,message,advice`。

事件为 `{id,at,kind,key,message,level}`，级别为 info、warning、critical。事件窗口最多 256 条，按序号递增。首次读取用 `after=0`，以后传上次的 `last`。游标超前或非零游标落在已淘汰区间时，`reset=true` 并返回当前可用窗口。清除旧游标和去重缓存，重新读取领域状态，再采用新窗口的 last，不能只取旧值和新值的最大值。

`/events` 使用相同游标，接受最多 16 位十进制数字。每次等待最多 3 秒，写入 `retry: 1500` 和本批消息后结束。普通消息的 `id` 为事件序号，`data` 为事件 JSON。跨重启游标失效时支持自动重设，服务端先发送 `event: reset`、`id: 0`、`data: {}`。原生 EventSource 会重连，客户端仍须处理 reset。空批次不证明没有状态变化。

```js
const stream = new EventSource(base + '/events?after=0')
stream.onmessage = e => console.log(e.lastEventId, JSON.parse(e.data).kind)
stream.addEventListener('reset', async () => {
  const current = await read('system.status')
  console.log(current.last, current.signals)
})
// 离开页面时执行 stream.close()
```

| 来源 | 事件 kind | signals 键 |
| --- | --- | --- |
| 系统与计量 | `system.start`、`system.gap`、`system.storage`、`system.config` | `system.storagePct`、`system.storeFailed`、`system.collectorFailed`、`traffic.failed`、`traffic.partial`、`runtime.eventDrops` |
| 设备 | `device.new`、`device.online`、`device.offline` | 在线数见 system.summary |
| 质量 | `wan.down`、`wan.up`、`wan.redial`、`wan.ip`、`quality.change`、`speed.complete` | `quality.wanDown`、`quality.redials`、`quality.ipv6Down`、`quality.dnsDown`、`quality.rtt`、`quality.jitter`、`quality.lossPct` |
| 告警与控制器 | `alert.open`、`alert.recover`、`nikki.down`、`nikki.up` | `alerts.active`、`alerts.failed`、`nikki.down`、`nikki.active` |

信号是实时数值，布尔量用 0/1，缺键表示未知。redials 为近一小时次数。事件通知异步分派，缓冲 128 项，突发额外容纳 2048 项。eventDrops 反映分派丢弃，独立于告警或集成的投递计数。

### 历史和计量

`history.query` 和 `history.dashboard` 均接收 `{from,to,target}`。`to=0` 取最新帧终点，空历史取当前时间。负 from 相对解析后的 to 倒推。要求 `1 ≤ from < to ≤ now + 86400`，跨度最多 93 天，target 最长 64 字节。除 wan、devices 外目标须可解析为实体。失败可返回 `invalid_time` 或 `unknown_target`。

`history.query` 保留原始键。`history.dashboard` 按当前成员关系合并曲线和行，成员键也能查所属逻辑设备。`/data` 使用后者，默认最近 600 秒 WAN，from 最多 11 个字符，to 最多 10 位数字，target 仅允许 wan、devices 或以 `i:`、`d:` 开头且后续仅含英文字母、数字、点、下划线、冒号、短横线的键。

[Result](daemon/history.go) 是一个扁平对象。

| 字段 | 含义 |
| --- | --- |
| `from,to,target,now,first,last,step,resolution` | 已解析查询、当前时间、历史边界、图表步长及源帧分辨率 |
| `covered,clientSeconds,currentSeconds,total,recent` | 目标覆盖、终端覆盖、当前速率分母、区间字节与最近帧字节。total 和 recent 含 down、up。仅在 currentSeconds 为正且对应计量有效时计算 recent / currentSeconds |
| `series,rows` | 曲线点为 `[起点,终点,下行字节,上行字节,覆盖秒]`。行含 `key,name,role,down,up,recent`，可含 `ip,ipv6,mac,seen,present` |
| `router,wan,lan,saved,diskBytes,diskLimit,days` | 运行与存储状态，另可含 `deviceError,storeError,relays,ignoredRelays,hardwareOffload,limited` |

[流量计量](contracts/traffic.md) 的两种读取都要求绝对时间 `{from,to}`，起点正，最多 93 天，结束不晚于当前时间加一天。

- `traffic.services` 返回 `{services}`。每项含 `key,name,ip,proto,port,external,down,up,seconds,hairpinDown,hairpinUp,hairpinSeconds`。分别依据 seconds 和 hairpinSeconds 判断 WAN 入站与 LAN 回流覆盖。
- `traffic.diagnostics` 返回 `defaultLAN,telemetry,hardwareOffload,meters,history,difference,issues`。telemetry 含 `wans,lans,softwareOffload,ipv6,rules,partial` 和可选 issues。meters 按计量键给出 `{down,up,seconds}`。difference 和最多 96 桶 history 仅在共同覆盖期计算 WAN 减终端减本机的有符号差值，不能据此断定流量归属。

`traffic` 配置的 `revision` 缺省为 0。编辑时提交当前值加 1，冲突收到 `config_conflict` 后重新读取。`wans,lans` 各最多 8 个逻辑网络名，空配置继承启动参数和旧 relay。`excludeInterfaces` 最多 16 个实际接口，`excludeCIDRs` 最多 32 个网段，`localCIDRs` 按 LAN 名映射附加网段，合计最多 32 个。`counterLimits` 按实际接口配置 `{bits,maxMbps}`，最多 32 项，位宽 32/64，单方向上限 1–1000000 整数 Mbps。`lanTotal,autoServices` 默认关闭。`services` 最多 32 项 `{name,ip,proto,port,external}`，proto 为 tcp/udp，后端和外部端口均为 1–65535。

### 设备

[设备档案](contracts/devices.md) 最多保留 512 个原始档案。`keys` 为不重复的主键数组，批量 1–64 项。写入整体校验，成功返回 `{}`。

| 方法 | 参数 | 结果或行为 |
| --- | --- | --- |
| `devices.list` | `{}` | `{devices,full}`。设备含 `key,name,group,state,members,first,last,archived,profile,vendor,fresh,online,continuous,known,addresses`。state 为 online、offline、unknown，online、continuous、known 为秒数 |
| `devices.detail` | `{key,from,to,zone}`。允许成员键，起点正，最多 93 天，to ≤ 253402300799，zone 必填且最多 64 字节 | `device,connections,periods,series,serviceEvidence`。device 可含 timeline。连接来源不可用时 connections 为 null。series 为最多 96 个双向合计平均 B/s 或 null。serviceEvidence 只提示地址相交的服务候选 |
| `devices.update`（写） | `{keys,profile}` | 仅修改给出的档案字段 |
| `devices.merge`（写） | `{keys}` | 第一项为主档案，合并后最多 8 个原始成员 |
| `devices.split`（写） | `{keys}` | 解散所选逻辑组，恢复原档案 |

`profile` 可含 `name,group,note,kind,icon,tags,pinned,archived`。名称、组名、备注分别最多 64、32、160 字节。标签最多 8 个，每个最多 24 字节。kind 和 icon 可为空或使用 smartphone、tablet、monitor、laptop、router、tv、server、cctv、speaker、box、watch、printer、lightbulb、gamepad-2。

`periods` 含 `selected,today,week,month,history,current`，各含 `down,up,seconds`。selected 可带 `peak,peakAt,rank,sharePct,frameDown,frameUp,measuredDown,measuredUp`。peak 为双向合计最高帧均速，frame 为方向帧均速峰值，measured 为单 MAC 已保存的方向实测峰值。两方向峰值不能直接相加。

### 长周期分析

[analytics.report](contracts/analytics.md) 只读，参数对象最多 4096 字节。必填 `from,to,zone`，`0 < from < to ≤ 4133980800`，跨度最多 366 天加 2 小时。zone 最长 80 字节，不能用 Local。可选 `compare:{from,to}` 使用相同范围限制，`keys` 最多 6 个不同的逻辑设备或接口键，`step` 为 0–86400 秒，0 自动，`billDay` 为 1–31，默认 1，短月取月末。

返回 `now,zone,current,previous?,step,lines,events,calendar,heat,billing,devices,groups,interfaces,fallback`。

- current 和 previous 为 WAN 摘要，含 `from,to,covered,resolution,bytes,average,peak,measured,p95,windows,utilPct`。字节与速率分别按 down、up、total 统计。p95 至少需要 20 个完整、Unix 对齐的 900 秒窗口。measured 无索引时为 null。
- lines 每条含 `key,name,points,peak,measured,merged?`，点格式同历史 series，最多 240 点。无记录或已并入主设备的选择可能被省略。calendar 按当地日期，heat 从周一零点起共 168 格，每格含 down、up、covered。
- billing 给出当前账期 `from,to,covered,bytes,estimate`，至少覆盖一天且覆盖率达到 80% 才估算。排行项含 `key,name,bytes,covered,live,sharePct`。fallback 指示目录回退。超限或缺少历史服务可返回 `analytics_limit`、`analytics_unavailable`。

### 网络质量和测速

[质量契约](contracts/quality.md) 区分被动 WAN 状态、主动探测和独立授权的测速。

- `quality.summary` 读取 `{from?,to?,zone?}`，省略 to 取当前时间，省略 from 或传 0 取 to 前 24 小时，默认 UTC。起点正，最多 93 天，to ≤ 253402300799，zone 最长 80 字节。返回 `days,changes,speeds,running,wan,probes,issues`。wan 为 up、down 或空串。days 项为 `date,covered,offline,longest,count,onlinePct`，间隙超过 300 秒不连续计时。changes 含 `at,name,kind,address`，为接口观测，不能据此推断 NAT 外地址。
- probes 为实时结果，含 `id,kind,path,state,ipv6,at,samples,rtt,jitter,lossPct,dns,connect,response`。每目标最近 20 次，未达到判定次数时 state 为空。issues 是诊断字符串数组。变化最多保留 512 次，测速最多 64 次。speeds 项含 `at,ok,down,up,idle,loaded,downBytes,upBytes`，速率用 Mbps，后两项为 HTTP 载荷字节。
- `quality.speed`（写）接收 `{}`，返回 `{running:true}` 表示启动。至少间隔 300 秒，禁用或忙时返回 `speed_disabled` 或 `speed_busy`。查看后续 summary 和 `speed.complete`。每方向最多 4 MiB，整次最多 30 秒，产生的流量计入 WAN。

`quality` 配置默认关闭主动操作。`enabled` 开启后需要 1–8 个 `targets`。`interval` 为 10–3600 秒（默认 60），`timeout` 为 1–8 秒（默认 4），`fail,recover` 各 1–10 次（默认 3、2）。目标含唯一 `id`（1–24 位字母数字、短横线或下划线）、`kind,url`。icmp 填 IP，tcp 和 dns 填 IP 与端口，dns 另填 `domain`，http 填 HTTP(S) 地址，可设 `proxy.url`。同一 HTTP 目标更换代理且保留 URL 时须重填 URL，并在目标 `secret` 中传入相同明文 URL 作一次性确认，校验后移除。

`speed.enabled` 独立控制测速。启用时需同时配置 `speed.download.url` 和 `speed.upload.url`，分别支持 GET/HEAD 和 POST。`speed.minutes` 为 0 时仅手动，60–10080 时定时运行。

### 告警和通知

[告警契约](contracts/alerts.md) 定义规则评估、跨日静默、冷却、恢复和六种渠道。

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `alerts.status` | `{}` | `active,states,failed,dropped,sent`。states 按规则 ID 索引，含 `active,ack,mute,since,hits,last,seen`，可含 `sampleEnd,opened` |
| `alerts.history` | `{key?}`，按原目标键精确过滤 | `{alerts}`，最新在前，最多 256 条。每项含 `at,id,key,level,kind,message,suppressed`，可含 `dropped,eventId` |
| `alerts.ack`（写） | `{id}`，确认当前活动告警 | `{ok:true}` |
| `alerts.mute`（写） | `{id,seconds}`，0–604800，0 解除 | `{ok:true}` |
| `alerts.test`（写） | `{kind}`，仅已启用的渠道，绕过静默 | `{ok:true}` 表示入队，队列满返回 `queue_full` |

`alerts` 配置含 `zone`（默认 Local）、`quiet`（空或 `HH:MM-HH:MM`，可跨午夜）、`rules` 和 `channels`。默认无规则和通知。

- 最多 32 条规则，每项 `id,name,enabled,level,target,any,count,duration,cooldown,conditions`。id 唯一，1–32 位字母数字、短横线或下划线。level 同事件级别。target 取 wan、设备键或组键。any 默认为 false。连续次数 1–720，持续 0–86400 秒，冷却 0–604800 秒。
- 每条 1–6 个 `{metric,threshold,direction?,window?}`，按大于等于正阈值匹配。支持上表 quality 和 system 信号、offline、device.new、wan.ip、rate、bytes、deviation。布尔与事件阈值为 1。纯全局条件用 wan，offline 指定设备，事件单独成规则并使用 wan、count 1、duration 0。
- 后三个流量指标要求 direction 取 down、up 或 total，分别以 B/s、B、百分比设阈值。bytes 另选 day、week、month、24h 或 30d。deviation 比较连续两小时均速，要求各覆盖至少 90% 且基线为正。含历史条件的规则每分钟评估，其余按样本或事件评估。未知中断连续命中，保留活动告警。
- 最多 6 个渠道，`kind` 唯一，`enabled` 默认关闭。webhook 填完整 HTTPS `url`，bark、gotify 填 HTTPS 根 `url` 和 `token`，ha 填完整 HTTPS 服务 `url` 和 `token`，telegram 填 `token,chat`，smtp 填 `smtps://主机:端口` 形式的 `url` 及 `from,to,password`。仅成功入队的触发通知启动冷却。静默与冷却不补发，历史可能仍有记录。

### 存储和备份

[存储契约](contracts/storage.md) 和 [设置说明](contracts/settings.md) 列出保留策略及挂载要求。`storage.status` 读取 `{}`，返回 `path,bytes,limit,earliest,estimatedDays,writtenBytes,lastSave,problem,busy,jobId,jobs,lastOp,lastResult,lastAt,backups,nextBackup`。容量用字节，预计保留天数可为 null。backups 项含 `name,ref,kind,bytes,at`。配置另用 `config.get` 读取。

| 写方法 | 参数 | 作用 |
| --- | --- | --- |
| `storage.backup` | `{}` | 创建历史备份 |
| `storage.restore` | `{name,ref,confirm:"restore"}` | 从指定备份恢复历史 |
| `storage.delete` | `{name,ref,confirm:"delete"}` | 删除指定备份 |
| `storage.maintain` | `{confirm:"maintain"}` | 执行维护、压缩与清理 |

name 使用服务端返回的标识，最长 100 字节，不能传文件路径。恢复和删除必须回传 name 与 ref，切换目录、文件替换或清单变化时重新读取并确认。四种写操作返回 `{accepted:true,jobId}` 仅表示入队。轮询 storage.status，核对 jobs 中同一 jobId 的 op、at 与 result（running、ok、failed）。保留最近 8 条管理任务，任务缺失时无法确认结果。时钟未稳定或已有任务时可返回 `clock_unstable`、`busy`。历史备份不包含模块配置和凭据。

`storage` 配置含 `days`（1–36500 天）、`limitMiB`（1–4096）、`backupHours`（0–8760，0 关闭定时备份）、`backupCount`（1–32）、`backupDir,backupMount`。备份目录留空跟随历史，否则应位于 `/mnt/`、`/tmp/`、`/etc/` 或 `/usr/lib/` 下并以 `/wrtflow` 结尾。外置卷应核实挂载点，嵌套目录可指定实际 `backupMount`。历史目录由 UCI `main.history` 维护。实际覆盖还受配额、内存和降采样影响。

### 外部集成

[集成契约](contracts/integrations.md) 给出 MQTT 主题、Home Assistant 发现格式及 Nikki 统计边界。没有独立业务写方法。

- `integrations.summary` 读取 `{}`，返回 `status,outputs,dropped,pending,cleaned,cleanupPartial,localRunning,nikki`。status 按输出记录最近一次 `{at,ok}`，outputs 按 webhook、influxEvents 给出 `queued,failed,dropped`。pending 是发现主题数。localRunning 为本机 procd 实例状态或 null，与控制器独立。
- nikki 为空或含 `at,active,rows,partial,issue?,unknown?`。每行含 `kind,name,down,up,active,delay?`。仅汇总活跃连接存续期字节，路径、节点、嵌套组可能重叠。unknown 为真时连接总数未知。认证、HTTP、解析超限和数据异常分别可见 auth、http、limit、invalid，不能一概判作服务中断。
- `integrations.metrics` 读取 `{}`，返回 Prometheus 文本字符串，关闭时返回 `disabled`。LuCI `/metrics` 解包为纯文本。流量指标为最近有效区间字节与速率 gauge。

`integrations` 配置的所有开关默认关闭。

| 字段 | 取值与边界 |
| --- | --- |
| `prometheus,entities,metrics` | 布尔开关。entities 为 1–32 个不重复的 wan、接口或终端键，默认仅 wan。metrics 非空且不重复，可选 traffic、quality、devices、alerts、system、nikki，默认全选。选择同样作用于 MQTT 和 InfluxDB 指标 |
| `nikki,influx,webhook` | 各含 `enabled,url,token`。分别使用控制器根地址、含 org 与 bucket 的 InfluxDB v2 写入地址、Webhook 完整 POST 地址。分别使用 Bearer、Token、Bearer 认证。优先使用 HTTPS |
| `mqtt` | `enabled,url,username,password,id,discovery,cleanup`。mqtt 或 mqtts 地址须含端口。id 默认 wrtflow，1–32 位字母数字、短横线或下划线，同一代理上应唯一 |

事件输出独立于指标选择，仅含 `id,at,kind,level`。每个目的端独立排队 32 项，尽力投递，不重放。关闭 discovery 仍会发送普通指标。迁移或关闭 MQTT 前，保留原地址、ID 和启用状态，设置 `cleanup=true` 并保存。等待 cleaned 为真。若 cleanupPartial 为真，只能确认已知范围已清理，仍需核查原代理。随后取消 cleanup 并关闭或迁移。直接禁用会停止通信。

## 客户端兼容建议

固定发送协议版本 1，遇到 `unsupported_version` 时停止写入。保留旧客户端对裸 Result 的解析，新调用优先使用版本化方法。返回对象允许增加字段，按实际覆盖和功能可用性处理缺省值。安装和依赖见[离线制包契约](contracts/package.md)，前端挂载与刷新见[外壳契约](contracts/shell.md)。
