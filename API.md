# WRTFlow 2 接口指南

本文依据本版本的 [公共契约](CONTRACTS.md)、[LuCI 控制器](package/root/usr/share/ucode/luci/controller/admin/wrtflow.uc) 和 [守护进程网关](daemon/api.go)。产品版本为 2，调用协议仍为 **1**。守护进程只监听本机 Unix 套接字。浏览器通过已登录的 LuCI 访问。

**默认不外发。** 本文的读取示例不会开启探测、测速、通知、控制器轮询或指标推送。写操作请先确认目标与影响。设备地址、组名、事件、历史和存储路径仍可能包含私人信息，前端隐私模式仅控制显示。

快速跳转到[权限与传输](#传输和权限)、[版本与配置](#配置与脱敏)、[事件流](#系统与事件)、[历史](#历史和计量)、[设备](#设备)、[分析](#长周期分析)、[质量](#网络质量和测速)、[告警](#告警和通知)、[备份](#存储和备份)、[集成](#外部集成)和[错误处理](#错误处理与复现)。

## 快速读取

在已登录的 LuCI 页面中打开浏览器控制台执行。使用自定义 LuCI 挂载点时相应调整 `base`。示例只请求当前站点。

```js
const base = '/cgi-bin/luci/admin/status/wrtflow'
async function wrt(path, form) {
  const res = await fetch(base + path, {
    credentials: 'same-origin',
    mode: 'same-origin',
    redirect: 'manual',
    cache: 'no-store',
    ...(form ? { method: 'POST', body: new URLSearchParams(form) } : {})
  })
  if (res.type === 'opaqueredirect' || res.status === 401) throw Error('请重新登录')
  if (!res.headers.get('content-type')?.includes('application/json'))
    throw Error('请检查 LuCI 登录状态和路径')
  const reply = await res.json()
  if (!res.ok || reply.error || reply.version !== 1)
    throw Error(reply.error || String(res.status))
  if (!Object.hasOwn(reply, 'data')) throw Error('响应缺少 data')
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

下文 JavaScript 示例复用这两个函数。后续示例按顺序复用前面定义的变量。写入示例仅定义函数，调用时才执行。管理操作前请确认当前会话有权修改目标，且用户已核对变更内容。不要记录完整会话、配置、事件或请求体。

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

请求、成功和失败分别如下，每行是独立消息。示例版本串仅说明格式，调用时使用实际响应中的值。

```jsonl
{"version":1,"method":"config.get","args":{"module":"system"}}
{"version":1,"data":{"revision":"0123456789abcdef0123456789abcdef","config":{"profile":"standard","interval":5,"saveMinutes":15,"downMbps":0,"upMbps":0}}}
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

- [rpcd 插件](package/root/usr/libexec/rpcd/wrtflow) 支持直接传 `version,method,args`，直接模式版本缺省或 0 时补 1。也可传 `{"request":"完整协议 JSON 字符串"}`，非空 request 优先，返回的 `response` 为字符串，可避开 ubus 对大整数的转换。只读调用若有非空 `next`，在原会话用 `read` 仅传 `{"cursor":"上次的 next"}` 续取，依次拼接所有 response 后解析一次。分块过期或缺失时丢弃整批，重新发起读取。原生对象响应上限为 48 KiB。字符串传输每块最多 320 KiB，整批最多 7 块、总长 2 MiB。游标单次有效，20 秒后失效，最多同时保留 3 个未完成快照。LuCI 控制器使用当前认证会话绑定分块。受信任的本机调用没有提供会话时使用单独的本机命名空间。直接模式超限可收到 `response_limit`。管理操作不使用分块续取。插件外层输入上限 148480 字节，内层仍限 72 KiB。使用远程 rpcd 时由会话 ACL 授权。浏览器 CSRF 令牌只用于 LuCI 管理表单。
- 本机直连依赖私有目录及套接字权限。每次连接发送一帧 UTF-8 JSON，以 LF 结束，读取一帧后关闭。请求最多 72 KiB，响应最多 2 MiB，均另加换行。服务端读、写连接期限分别为 5、14 秒。读取并发按 lite、standard、advanced 分别为 2、4、8，管理最多 2 个连接，写操作串行，竞争可返回 `busy`。
- [CLI](daemon/main.go) 的 `query FROM TO TARGET` 和 data.sock 上带非空 target 的旧裸 Query 继续返回原始键的裸 Result。CLI 本地传输失败可能输出 `{"error":"unavailable"}` 并以 1 退出。进程退出成功也应检查业务错误。向管理员入口发送凭据时通过受保护的标准输入传递。

## 时间、单位与身份

- 时间戳为 Unix 秒，查询范围 `[from,to)`。日历计算使用 IANA 时区，例如 `Asia/Shanghai`。一般查询用正整数绝对时间，负起点和结束值 0 的特殊含义适用于 `history.query`、`history.dashboard` 及其对应的 /data 入口。夏令时切换日可能不足或超过 24 小时。
- 看板的本周、本月从浏览器当地周一或每月 1 日零点算到当前时刻。滚动 7 天、30 天分别倒推 604800、2592000 秒。自定区间精确到秒，跳时中不存在的当地时间不可提交。编辑回拨时段时，若新时刻仍可使用原端点的时区偏移，保留该偏移。日期顺序、12/24 小时制和十进制或二进制字节单位只影响显示。比特速率始终用十进制，输入及导出时间格式不随偏好改变。
- `down/up` 是下行和上行。流量以 B 计，速率以 B/s 计，测速吞吐和配置带宽用 Mbps，延迟用 ms，`Pct` 是百分数。`covered`、`seconds` 等覆盖时长以秒计。保留 64 位整数精度时需使用支持大整数的 JSON 解析器。
- 未知值可能为 null、字段缺失、空状态或零覆盖。覆盖为 0 时忽略相应计数。终端采集完整时，已知设备的稀疏缺项可表示空闲。采集失败、时钟跳变、无有效基线和归档缺口均不可补零。区间裁剪按整数前缀差分摊，均速按实际覆盖时间计算。
- `wan` 是去重后的出口总量，`i:<ifname>` 是接口，`devices` 为终端合计，`d:aa:bb:cc:dd:ee:ff` 为小写 MAC 键，`g:<组名>` 用于分组。`router`、`ipv4`、`ipv6`、`lan`、`s:<id>`、`hairpin:<id>` 分别是本机、终端分族、可选内网、服务与回流视角。`unattributed` 仅用于独立测量。各视角及代理统计不得与 WAN 重复相加。
- 逻辑设备以主 MAC 为键，`members` 含主键与原始成员。合并和拆分改变当前映射，不重写历史。服务端返回的显示名称和地址均按外部文本处理。

## 方法索引

| 模块 | 只读入口 | 管理入口 |
| --- | --- | --- |
| 配置 | `config.get` | `config.set` |
| 系统与事件 | `system.status`、`system.summary`、`events.list` | — |
| 历史与计量 | `history.query`、`history.dashboard`、`traffic.services`、`traffic.diagnostics` | — |
| 设备 | `devices.list`、`devices.detail` | `devices.update`、`devices.merge`、`devices.split` |
| 分析 | `analytics.report` | — |
| 质量 | `quality.summary` | `quality.speed` |
| 告警 | `alerts.status`、`alerts.history` | `alerts.ack`、`alerts.mute`、`alerts.test` |
| 存储 | `storage.status` | `storage.backup`、`storage.restore`、`storage.delete`、`storage.maintain` |
| 集成 | `integrations.summary`、`integrations.metrics` | `integrations.confirmCleanup` |

以下各节列出 `args` 和成功时的 `data`。`?` 表示可选。除标明“写”的方法外，均走只读入口。配置统一使用 `config.get` 和 `config.set`。

### 配置与脱敏

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `config.get` | `{module}` | `{config,revision}`，当前模块的脱敏配置 |
| `config.set`（写） | `{module,config,revision}` | `{config,revision}`，校验、规范化和脱敏后的完整配置 |

支持 `system`、`storage`、`traffic`、`devices`、`quality`、`alerts`、`integrations`。`devices` 配置只有 `{}`。历史、分析、事件没有配置入口。先读取，修改后提交完整单模块对象，缺省字段可能恢复默认值。每模块配置及规范化结果上限 64 KiB，集成模块另限 32 KiB。配置写失败可能返回 `config_write_failed`。

#### 并发修改

平台 `revision` 是不透明字符串，与 `config` 同级。实际配置变化及守护进程重启都会换版，普通采样不换版。用打开编辑器时取得的版本提交，成功后同时替换本地配置及版本。收到 `config_changed` 时保留草稿，重读后比对，确认合并结果再提交。切勿把新版本直接套在旧表单上重试。

| 请求 | 版本来源和校验 |
| --- | --- |
| `config.set` | 所有模块都建议传原版本。非空旧版本被拒绝。为兼容旧脚本，部分写入允许省略版本，无法防止并发覆盖。quality、alerts、integrations 写回保留掩码或开启 MQTT 清理必须带版本 |
| `quality.speed`、`alerts.ack`、`alerts.mute`、`alerts.test`、`integrations.confirmCleanup` | 必须提供对应模块版本。管理锁内先校验再执行，缺失、空值或不匹配均返回 `config_changed` |
| 全部 `storage.*` 写请求 | 可兼容省略版本的旧调用。提供时必须匹配，建议始终使用查看清单时的版本。恢复和删除另验文件引用 |
| `devices.update`、`devices.merge`、`devices.split` | 使用每个主档案的 `expected` 映射。设备模块的配置版本不能替代档案版本 |
| `traffic` 配置 | 同时提交平台字符串版本和 `config.revision` 数字版本。后者有独立的递增规则 |

`quality.summary`、`alerts.status`、`alerts.history`、`integrations.summary`、`storage.status` 在 data 中返回模块 revision。单次读取跨越配置变更会返回 `config_changed`。`integrations.metrics` 成功时保留字符串响应。如果导出期间撤销了设备选择或关闭 Prometheus，该次请求也会返回 `config_changed`。多个响应分别成功也要比较版本。状态与当前表单版本不一致时暂停操作，尤其不能用旧地址、旧规则或旧清单触发外部动作。模块版本只保护配置，活动告警、任务和观测仍会独立变化。

```js
// 保存前保留原对象和原版本，编辑副本只修改需要的字段。
const original = await read('config.get', { module: 'system' })
async function saveInterval(seconds) {
  return manage('config.set', {
    module: 'system',
    revision: original.revision,
    config: { ...original.config, interval: seconds }
  })
}

// configConflict 是示例中的客户端判断函数。线上协议返回下列两个错误码。
function configConflict(error) {
  return error.message === 'config_changed' || error.message === 'config_conflict'
}
```

示例中的 original 仅代表一次编辑。再次保存前请改用上一次成功返回的对象或重新读取。

页面扩展通过 [web/api.js](web/api.js) 调用 `ctx.config(module)` 和 `ctx.save(module, config, revision)`，返回值直接是脱敏配置。用 `ctx.revision(module, original)` 读取原对象版本。保存时优先采用显式版本，其次是传入对象的版本，最后才是页面最近取得的该模块版本。复制或重组对象时显式传原版本。受保护的 `ctx.write` 在参数缺少 revision 时可补入已缓存的版本。独立脚本需自行传递。

配置字段有明确类型。省略字段沿用模块定义的缺省规则，不能用 `null` 将标量或嵌套对象复位，不能将 `null` 作为版本或数组元素。服务端原样返回的空集合若为 `null`，可在该字段仍为空时回传。需要清空列表请显式传 `[]`。字段名按接口文档大小写填写。

#### 凭据保留

[配置处理](daemon/runtime_config.go) 将非空 `url`、`token`、`secret`、`username`、`password`、`apiKey` 等私密字段替换为字符串 `********`。原样回传表示保留，空字符串表示清除，启用状态下仍须满足必填项。字段名使用规范大小写。数组按 `id` 与 `kind` 的组合匹配旧项。更换地址不能沿用旧接收端的用户名、令牌或密码，缺少可保留值返回 `missing_secret`。不要把掩码作为新凭据提交。

### 系统与事件

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `system.status` | `{}` | `version,started,now,timeSync,clockStable,last,status,profile,budgets,historyUsage,interval,saveMinutes,issues,signals,modules`。status 含下文历史状态字段，budgets 按档位给出 `heapMiB,readings,frames,readers` |
| `system.summary` | `{zone?}`，默认 UTC，最长 80 字节 | `today,month,online,downMbps,upMbps,interval,saveMinutes,signals,events,issues,activeAlerts`。两个 WAN 周期为 `{down,up,covered}` 或 null。online 不含归档设备，online 与 activeAlerts 可为 null。事件最多最近 32 条 |
| `events.list` | `{after?,wait?}`，默认均为 0。after 为无符号序号，wait 为 0–3 整秒 | `{events,last,reset}`。游标等于当前序号时才等待，全局同时最多一个等待者 |

[系统配置](contracts/system.md) 的 `profile` 取 lite、standard（默认）、advanced。`interval` 为 1–15 秒，默认 5。`saveMinutes` 为 1–1440 分钟，默认 15。`downMbps/upMbps` 各为 0–1000000，0 表示未设置。`issues` 中系统诊断项含 `level,code,message,advice`。

`system.status` 顶层的 `timeSync` 只报告内核校时状态，取 `synchronized`、`unsynchronized` 或 `unknown`。判断相邻样本能否安全计算增量仍看 `clockStable`。服务启动产生 `system.start`，只有确认系统启动身份变化才记录 `system.reboot`，不能按服务启动次数统计路由器重启。两个系统方法都返回实际生效的采样和归档间隔。

`historyUsage` 返回当前内存中保留的读数和常规帧数 `readings,frames`、生效上限 `readingLimit,frameLimit` 以及尚未持久化的保护帧数 `reservedFrames`。后者按已提交的存储进度计算，已保存但仍驻留内存的保护帧不计入。采样间隔 `interval` 使用秒，归档间隔 `saveMinutes` 使用分钟。

事件序号不保证相邻，不能用时间戳推算。`system.status.last` 是最新采样结束秒，只有 `events.list.last` 用作事件游标。事件为 `{id,at,kind,key,message,level}`，级别为 info、warning、critical。事件窗口最多 256 条，按序号递增。首次读取用 `after=0`，以后传上次的 `last`。游标超前、非零游标不晚于本次启动基线，或游标后已有事件被淘汰时，`reset=true` 并返回当前可用窗口。清除旧游标和去重缓存，重新读取领域状态，再采用新窗口的 last，不能只取旧值和新值的最大值。

`/events` 使用相同游标，接受最多 16 位十进制数字。每次等待最多 3 秒，写入 `retry: 1500` 和本批消息后结束。普通消息的 `id` 为事件序号，`data` 为事件 JSON。跨重启游标失效时支持自动重设，服务端先发送 `event: reset`、`id: 0`、`data: {}`。原生 EventSource 会重连，客户端仍须处理 reset。空批次不证明没有状态变化。下游忙或读取失败也可能只收到 retry。需要明确错误时调用 `events.list`，避免同时开启多个长轮询。事件流入口是 `/events`，没有独立的 `stream` 方法。

```js
const stream = new EventSource(base + '/events?after=0')
stream.onmessage = e => console.log(e.lastEventId, JSON.parse(e.data).kind)
stream.addEventListener('reset', async () => {
  // 清除旧游标和本地事件缓存，按需重读领域数据。
  try {
    const current = await read('system.status')
    console.log(current.last, current.clockStable)
  } catch {
    stream.close()
  }
})
// 离开页面时执行 stream.close()
```

| 来源 | 事件 kind | signals 键 |
| --- | --- | --- |
| 系统与计量 | `system.start`、`system.reboot`、`system.gap`、`system.storage`、`system.migration`、`system.config` | `system.storagePct`、`system.storeFailed`、`system.collectorFailed`、`traffic.failed`、`traffic.partial`、`state.failed`、`backup.failed`、`runtime.eventDrops` |
| 设备 | `device.new`、`device.online`、`device.offline` | 在线数见 system.summary |
| 质量 | `wan.down`、`wan.up`、`wan.redial`、`wan.ip`、`quality.publicIPChanged`、`quality.change`、`speed.complete` | `quality.wanDown`、`quality.redials`、`quality.pppoeRedials`、`quality.ipv6Down`、`quality.dnsDown`、`quality.rtt`、`quality.jitter`、`quality.lossPct` |
| 告警与控制器 | `alert.open`、`alert.recover`、`nikki.down`、`nikki.up` | `alerts.active`、`alerts.failed`、`alerts.dropped`、`nikki.down`、`nikki.active` |

信号是实时数值，布尔量用 0/1，缺键表示未知。重连和重拨次数的口径见[网络质量和测速](#网络质量和测速)。事件通知异步分派，缓冲 128 项，突发额外容纳 2048 项。eventDrops 反映分派丢弃，独立于告警或集成的投递计数。

### 历史和计量

`history.query` 和 `history.dashboard` 均接收 `{from,to,target}`。`to=0` 取最新帧终点，空历史取当前时间。负 from 相对解析后的 to 倒推。要求 `1 ≤ from < to ≤ now + 86400`，跨度最多 93 天，target 最长 64 字节。除 wan、devices 外目标须可解析为实体。失败可返回 `invalid_time` 或 `unknown_target`。

`history.query` 保留原始键。它兼容旧查询，按完整聚合帧分摊字节与覆盖。核对设备历史请用 `history.dashboard`。即使只选一个未合并的 MAC，若物理首次证据严格落在聚合帧内部，设备视图也只向首次出现后的区间分配字节。明细、分析、告警和诊断终端汇总沿用此切法。诊断的终端覆盖秒数衡量采集链路，可早于首台设备出现。`history.dashboard` 按当前成员关系合并曲线和行，成员键也能查所属逻辑设备。`/data` 使用后者，默认最近 600 秒 WAN，from 最多 11 个字符，to 最多 10 位数字，target 仅允许 wan、devices 或以 `i:`、`d:` 开头且后续仅含英文字母、数字、点、下划线、冒号、短横线的键。

[Result](daemon/history.go) 是一个扁平对象。

| 字段 | 含义 |
| --- | --- |
| `from,to,target,now,first,last,step,resolution` | 已解析查询、当前时间、历史边界、图表步长及源帧分辨率 |
| `covered,clientSeconds,currentSeconds,total,recent` | 目标覆盖、终端覆盖、当前速率分母、区间字节与最近帧字节。total 和 recent 含 down、up。仅在 currentSeconds 为正且对应计量有效时计算 recent / currentSeconds |
| `series,rows` | 曲线点为 `[起点,终点,下行字节,上行字节,覆盖秒]`。行含 `key,name,role,down,up,recent,currentSeconds`，速率用本行的 currentSeconds 作分母，零表示未知，可含 `ip,ipv6,mac,seen,present`。设备行的可选 `icon` 取当前主档案的本地图标名 |
| `events` | 仅 history.dashboard 和 /data 可返回。取最近 256 条事件中落在已解析区间且不晚于当前时间的记录，格式同 events.list |
| `router,wan,lan,saved,diskBytes,diskLimit,days` | 运行与存储状态，另可含 `deviceError,storeError,relays,ignoredRelays,hardwareOffload,limited` |

主图在总览、设备和接口页共用同一时段的事件。空数组表示窗口内无匹配事件，只有旧响应缺少该字段时才可回退到已有的总览最近事件。不要把事件窗口当作完整历史。隐私模式隐藏标记，流量 JSON 和 SVG 导出不附带事件详情。

[流量计量](contracts/traffic.md) 的两种读取都要求绝对时间 `{from,to}`，起点正，最多 93 天，结束不晚于当前时间加一天。

- `traffic.services` 返回 `{services}`。每项含 `key,name,ip,proto,port,external,down,up,seconds,hairpinDown,hairpinUp,hairpinSeconds`。分别依据 seconds 和 hairpinSeconds 判断 WAN 入站与 LAN 回流覆盖。
- `traffic.diagnostics` 返回 `{defaultLAN,telemetry,hardwareOffload,meters,history,difference,commonWAN,issues,pppoe?}`。telemetry 含 `wans,lans,softwareOffload,ipv6,rules,partial` 和可选 issues。meters 按计量键给出 `{down,up,seconds}`。difference 和最多 96 桶 history 仅在共同覆盖期计算 WAN 减终端减本机的有符号差值，不能据此断定流量归属。difference 与 history 元素均为 `{from,to,seconds,down,up}`。issues 为诊断项数组，局部异常不代表所有计量均缺测。

`commonWAN` 为 `{down,up,seconds}`，只累计 WAN、终端和本机同时有读数的区间。方向差异率为该方向的有符号差额除以同方向的 commonWAN 字节数，再乘 100。合计用两个方向的差额之和除以对应字节之和。字段缺失、共同覆盖为零、秒数与 difference 不符或分母为零时显示未知。没有独立未归属计数时，不能用差额填充。当前 WAN IPv6 地址、所选时段终端 IPv6 计量和主动连通性各自独立。

#### PPPoE 双层对照与计量选择

r3 的 `telemetry.wans[]` 中，`name` 是逻辑网络名，`device` 仍是三层接口。仅当协议为 pppoe 且 netifd 的 device 和 l3_device 均合法并且不同，才用 `carrier` 标出承载接口。可选 `counterDevice` 表示当前选定的计量接口。实际增量和历史覆盖还要检查时间范围和有效秒数。

`traffic.diagnostics.pppoe` 是可选数组。旧响应缺少它时不做双层对照。每项对应当前选中的逻辑外网。

| 字段 | 含义 |
| --- | --- |
| `name,logical,carrier` | 逻辑网络名、PPP 三层接口名、承载接口名 |
| `source` | `logical`、`carrier` 或 `unavailable`，表示当前 WAN 计量来源 |
| `session,underlay` | 分别为两层的 `{down,up,seconds}`。仅取查询范围内两个原始接口列都有读数的相同区间，按相同边界裁剪，秒数相等。零秒表示未知 |

对照按当前映射查历史，不能证明整个时段的拓扑或会话未变。任一方向的两层字节绝对差同时达到 128 KiB 和该方向较大读数的 15% 时，返回一条 `pppoe_gap` 提示。封装、共享承载和流量卸载均可能造成差异，不能据此确定原因或归因到代理。双层对照不改变原有 difference 的计算。

查询时若某层的历史实体角色为 LAN，接口列的上下行方向已经转换，返回 `pppoe_direction`。受影响的对照行两侧覆盖都为 0，表示无法比较。其他线路独立判断。显式绑定承载后，接口重建当轮可能仍有 `carrier` 映射，`counterDevice` 暂时缺省，`source` 为 `unavailable`。默认逻辑计量即使没有有效增量，也可能返回 `counterDevice` 和 `source=logical`。明确的下层索引失配时，直到恢复一致才允许建立新的计量基线。

#### 计量配置

`traffic` 配置的 `revision` 缺省为 0。编辑时提交当前值加 1，冲突收到 `config_conflict` 后重新读取。`wans,lans` 各最多 8 个逻辑网络名，名称为 1–32 位英文字母、数字或下划线，两组内及组间均不得重复。空配置继承启动参数和旧 relay。`excludeInterfaces` 最多 16 个实际接口，`excludeCIDRs` 最多 32 个网段，`localCIDRs` 按 LAN 名映射附加网段，合计最多 32 个。`counterLimits` 按实际接口配置 `{bits,maxMbps}`，最多 32 项，位宽 32/64，单方向上限 1–1000000 整数 Mbps。`lanTotal,autoServices` 默认关闭。`services` 最多 32 项 `{name,ip,proto,port,external}`，proto 为 tcp/udp，后端和外部端口均为 1–65535。

`pppoeCarriers` 是可选映射，默认为空，保存后空映射省略。键必须是 `wans` 中显式选择的逻辑网络名，值是该网络独占的承载接口名。最多 8 项，承载接口名须匹配 `^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,14}$`，不能用 lo 或重复选择同一承载。仅在确认独占关系后提交映射。例如，若已选择逻辑网络 `dsl`，且确认其独占承载为 `eth2.30`，可在完整配置中设置 `"pppoeCarriers":{"dsl":"eth2.30"}`。恢复默认时仅将 `pppoeCarriers` 设为 `{}`，保留其余计量配置并递增配置版本。

默认按逻辑接口计量，发现上下层重叠时可排除底层并提示 `wan_overlap`。显式改选承载后重新建立基线，只影响后续 WAN 汇总，不回算旧历史。每条路径只选一层，接口列在 WAN 汇总中最多计一次。网络变化、接口重建、绑定不符、非 PPPoE、共用承载或上下层重叠导致任一在线线路的显式绑定失效时，整个 WAN 汇总在该区间留空并提示 `pppoe_conflict`，不会自动换层。各有效接口的原始列仍独立保存。已确认离线的线路仍按原多 WAN 规则处理。

选择计量层不改变质量探测、服务、本机收发和终端过滤的三层边界。旧中继规则只匹配解析出的 LAN 接口，配置规则本身不能证明有流量。透明代理、路由器反代和中继可能观测到同一业务的不同连接，不能把终端和本机相加作为 WAN 总量。

```js
async function saveMetering(originalTraffic, editedConfig) {
  return manage('config.set', {
    module: 'traffic',
    revision: originalTraffic.revision,
    config: { ...editedConfig, revision: (originalTraffic.config.revision ?? 0) + 1 }
  })
}
```

### 设备

[设备档案](contracts/devices.md) 最多保留 512 个原始档案。`keys` 为不重复的主键数组，批量 1–64 项。写入整体校验，成功返回 `{}`。

| 方法 | 参数 | 结果或行为 |
| --- | --- | --- |
| `devices.list` | `{limit?,offset?}` | `{devices,full}`，分页时另含 `total,catalog`。设备含 `key,revision,name,group,state,members,first,last,lastOnline?,archived,profile,vendor,fresh,online,continuous,known,addresses`。state 为 online、offline、unknown，online、continuous、known 为秒数 |
| `devices.detail` | `{key,from,to,zone}`。允许成员键，起点正，最多 93 天，to ≤ 253402300799，zone 必填且最多 64 字节 | `device,connections,periods,series,serviceEvidence`。device 可含 timeline（`{at,state}` 数组）。connections 是摘要字符串数组，来源不可用时为 null。series 为最多 96 个双向合计平均 B/s 或 null。serviceEvidence 按服务键给出地址与服务帧相交的最新观测秒，仅作候选依据 |
| `devices.update`（写） | `{keys,profile,expected?}` | 仅修改提供的非空字段集合，字段值不能为 null |
| `devices.merge`（写） | `{keys,expected?}` | 至少两项，第一项为主档案，合并后最多 8 个原始成员 |
| `devices.split`（写） | `{keys,expected?}` | 解散所选逻辑组，恢复原档案 |

`full` 表示原始档案达到 512 份。归档和合并不释放原始名额。`lastOnline` 是列表和详情中最后一次确认在线的 Unix 秒，零或省略表示未知。`last` 仅代表最后发现，不能代替在线证据。`fresh` 指首次发现后一天内。仅在 known 大于零时以 online / known 计算在线率。unknown 不计为空闲或离线。

`addresses` 按物理成员和地址族记录。列表每个成员分别取最近的 IPv4、IPv6，详情每成员最多保留 8 条。每项含 `key,ip,at`，at 为最近观测秒，可含起始观测 `since`、中间观测秒数组 `samples` 和共存标记 `shared`。同一地址离开后再次出现可有多条记录，不能按 IP 去重，也不能用起止时间推断期间一直在线。

详情中的 `connections` 最多展示 12 条。仅当连接跟踪数据不超过 45 秒且能关联至少一个成员时，才返回观测总数 `connectionCount`、明细是否截断 `connectionsTruncated` 和采集或成员关联是否不完整 `connectionsIncomplete`。不完整时总数仅代表已观测部分。数组为 null 或总数缺失时不能按零连接处理。

传 limit 或 offset 任一项即分页，按逻辑主键升序排列。limit 为 1–128，默认 128，offset 为 0–512，默认 0。total 是逻辑档案数。catalog 用于检查跨页的档案及成员关系是否一致，普通采样不会锁定各页的实时状态。省略两项读取全表，极端长文本可能触发 `response_limit`。

`expected` 是从勾选或开始编辑时保留的主键到 revision 的映射。键集合须与 keys 完全相同，值须为非空字符串。格式错误返回 `invalid_arguments`，版本不符或主键已被合并返回 `device_changed`，整批拒绝。手动修改资料或成员关系会更新版本。旧脚本省略 expected 时保留无条件写入行为。冲突后保留原草稿，重新核对主键、成员和已编辑字段，不能把从设备草稿直接转移至新主设备。

```js
async function inventory() {
  for (let attempt = 0; attempt < 2; attempt++) {
    const rows = []
    let first
    for (;;) {
      const page = await read('devices.list', { offset: rows.length, limit: 128 })
      first ??= page
      if (first.catalog !== page.catalog || first.total !== page.total) break
      rows.push(...page.devices)
      if (rows.length === page.total) return rows
      if (!page.devices.length || rows.length > page.total) break
    }
  }
  throw Error('档案目录持续变化，请稍后重新读取')
}
async function saveNote(device, note) {
  return manage('devices.update', {
    keys: [device.key], expected: { [device.key]: device.revision }, profile: { note }
  })
}
```

`profile` 可含 `name,group,note,kind,icon,tags,pinned,archived`。名称、组名、备注分别最多 64、32、160 字节。标签最多 8 个，非空且不重复，每个最多 24 字节。文本按 UTF-8 原文字节计算，不允许首尾空白、单独的星号、控制字符及 Unicode 格式字符。标签用字符串数组，`["A,B","C，D"]` 是两个标签。kind 和 icon 可为空或使用 smartphone、tablet、monitor、laptop、router、tv、server、cctv、speaker、box、watch、printer、lightbulb、gamepad-2。

`periods` 含 `selected,today,week,month,history,current`，各含 `down,up,seconds`。selected 可带 `peak,peakAt,rank,sharePct,frameDown,frameUp,measuredDown,measuredUp`。peak 为双向合计最高帧均速，frame 为方向帧均速峰值，measured 为单 MAC 已保存的方向实测峰值。方向峰值对象含 `rate,at,seconds?`。两方向峰值不能直接相加。当前速率用 current 中对应字节数除以 `rateSeconds`，缺少该字段时显示未知。seconds 仅表示覆盖。today、week、month 取所选时区当前日、周一和月初以来的累计，history 为保留期。首次发现前缺少本机计数证据的时段无覆盖。

### 长周期分析

[analytics.report](contracts/analytics.md) 只读，参数对象最多 4096 字节。必填 `from,to,zone`，`0 < from < to ≤ 4133980800`，跨度最多 366 天加 2 小时。zone 最长 80 字节，不能用 Local。可选 `compare:{from,to}` 使用相同范围限制，`keys` 最多 6 个不同的逻辑设备或接口键，`step` 为 0–86400 秒，0 自动，`billDay` 为 1–31，默认 1，短月取月末。

返回 `now,zone,current,previous?,step,lines,events,calendar,heat,billing,devices,groups,interfaces,fallback`。

- current 和 previous 为 WAN 摘要，含 `from,to,covered,resolution,bytes,average,peak,measured,p95,windows,utilPct`。字节与速率分别按 down、up、total 统计。p95 至少需要 20 个完整、Unix 对齐的 900 秒窗口。measured 无索引时为 null。
- lines 每条含 `key,name,points,peak,measured,merged?`，点格式同历史 series，最多 240 点。无记录或已并入主设备的选择可能被省略。events 仅取事件窗口中落在本期的记录。
- calendar 以所选时区的 `YYYY-MM-DD` 为键，heat 从周一零点起共 168 格，按星期与小时累计。两者每格均含 down、up、covered。日期缺失或覆盖为零表示未知，不能补成零流量。
- billing 给出当前账期 `from,to,covered,bytes,estimate`，至少覆盖一天且覆盖率达到 80% 才估算。排行项含 `key,name,bytes,covered,live,sharePct`。fallback 指示目录回退。超限或缺少历史服务可返回 `analytics_limit`、`analytics_unavailable`。
- `groups[].deviceIndexes` 是同一响应的 devices 数组下标，从 0 开始。展开后按设备键进入详情，不把组名写进 URL。目录未知、下标重复或越界时不要拼接其他请求的设备。旧响应缺少下标时仍可展示分组排行，成员明细不可用。
- 实测峰值 measured 按方向返回 `down,downAt,up,upAt`，缺失方向省略。多 MAC 仅返回同帧聚合峰值。p95 剔除源帧超过 900 秒或覆盖不完整的窗口。live 仅在最近 30 秒内的有效样本完整落入本期时可用。重复小时合并，跳过的小时无覆盖。

```js
const { from, to } = report
const zone = 'Asia/Shanghai'
const analysis = await read('analytics.report', {
  from, to, zone, compare: { from: from - 86400, to: to - 86400 }, billDay: 1
})
const services = await read('traffic.services', { from, to })
```

示例沿用已解析的历史区间，固定平移 24 小时。看板的前一天、前一周和前一月同期按当地日历移动端点，再提交明确的 compare 区间。短月取月末，整日区间的排他终点取下一日边界。夏令时切换时两期秒数可以不同。日历平移无法得到有效区间时，看板会提示改用与本期等长的区间。此提示与响应中的目录回退字段 `fallback` 无关。热力图可单独调用同一方法，传 `keys: []` 并省略 compare，以该次响应的 current 确认显示范围。

### 网络质量和测速

[质量契约](contracts/quality.md) 区分被动 WAN 状态、主动探测和独立授权的测速。

- `quality.summary` 读取 `{from?,to?,zone?}`，省略 to 取当前时间，省略 from 或传 0 取 to 前 24 小时，默认 UTC。起点正，最多 93 天，to ≤ 253402300799，zone 最长 80 字节。返回 `revision,days,changes,publicChanges,speeds,running,lastSpeed,wan,probes,issues,probeHistory,probeEvents,probeOldest`。wan 为 up、down 或空串。days 项为 `date,covered,offline,longest,count,onlinePct`，间隙超过 300 秒不连续计时。changes 含 `at,name,kind,address`，可含 `redialType`。其中 `wan.ip` 仅表示接口地址变化，不能据此推断 NAT 外地址。
- `wan.redial` 记录接口重连。`redialType` 为 `pppoe` 表示已确认 PPPoE 重拨，`other` 表示普通重连，省略时分类未知。承载恢复可能先记录普通重连，再按新的会话运行时长更新分类。不要把同一条记录重复计数。
- `quality.redials` 统计最近一小时 `(now−3600,now]` 的接口重连，`quality.pppoeRedials` 只统计其中已确认的 PPPoE 重拨。多出口同秒分别计数。两个数值来自系统接口的 `signals`，独立于查询区间及 changes 的留存上限。缺键表示未知，零只表示窗口内没有相应记录，不能证明缺测时段没有重拨。
- probes 为实时结果，含 `id,kind,path,state,family,ipv6,at,samples,rtt,jitter,lossPct,dns,connect,response`，可含 `series,publicFamily`。`family` 取 `ipv4`、`ipv6` 或 `unknown`，只认目标中显式指定的地址族。域名不能按 ipv6 为 false 推断成 IPv4。每目标最近 20 次，未达到判定次数时 state 为空。issues 是诊断字符串数组。变化最多保留 512 次，测速最多 64 次。speeds 项含 `at,ok,down,up,idle,loaded,downBytes,upBytes`，速率用 Mbps，后两项为 HTTP 载荷字节。
- `probeOldest` 是最早保留的探测秒，无记录时为 0。最多保留最近 2048 次单目标观测。`probeHistory` 在所选区间划分最多 96 个时段，再按目标、协议、路径和序列分组，每项含 `from,to,id,kind,path,samples,rtt,jitter,lossPct`。无观测的时段省略。rtt 取成功观测均值，jitter 取同桶连续成功观测的 RTT 绝对差均值，缺测为 null。
- `probeEvents` 项含 `at,id,kind,path,state,event,issues`。event 为 down、recovered 或 observed，后者表示区间起点已有异常或诊断证据变化。issues 只提供诊断线索。实时探测超过两个探测间隔会失效，direct 仅表示没有显式配置代理。显式 IPv6 目标才提供 IPv6 证据。
- probes、probeHistory 和 probeEvents 按 `id,kind,path,series` 区分。series 是保留历史内的序列号，端点或代理变化可使其改变。旧记录省略时不要与新序列合并，也不要只按显示 ID 合并。
- `quality.speed`（写）接收 `{revision}`，返回 `{running:true}` 表示启动。至少间隔 300 秒，禁用或忙时返回 `speed_disabled` 或 `speed_busy`。查看后续 summary 和 `speed.complete`。每方向最多 4 MiB，整次最多 30 秒，产生的流量计入 WAN。`lastSpeed` 为最近启动秒，0 表示无记录。不能用 running 为 false 单独判定成功。下载不足 64 KiB 或上传未完整发送 4 MiB 时对应速率为空。idle 和 loaded 为 HEAD 估计的空载与传输期间响应时间，缺测为 null。上传载荷计数不能证明对端收到全部内容。

`quality` 配置默认关闭主动操作。`enabled` 开启后需要 1–8 个 `targets`。`interval` 为 10–3600 秒（默认 60），`timeout` 为 1–8 秒（默认 4），`fail,recover` 各 1–10 次（默认 3、2）。目标含唯一 `id`（1–24 位字母数字、短横线或下划线）、`kind,url`。icmp 填 IP，tcp 和 dns 填 IP 与端口，dns 另填 `domain`，http 填 HTTP(S) 地址，可设 `proxy.url` 指定 HTTP 正向代理，代理地址不能带路径或查询串。禁止在地址中嵌入用户名、密码或片段。kind 为 http 的探测不跟随重定向，GET 要求 2xx 且响应体最多 64 KiB。DNS 探测查询 A 记录。同一 HTTP 目标更换代理且保留 URL 时须重填 URL，并在目标 `secret` 中传入相同明文 URL 作一次性确认，校验后移除。

#### 公网地址观测

`kind="publicip"` 是可选的主动探测。管理员须自行指定 `url`，使用小写 `https://` 开头的 HTTPS 地址，最多 1024 字节，不填 domain、proxy.url 或 secret。启用后目标服务可看到请求来源。客户端发送 GET，声明接受 text/plain，不跟随重定向。只接受 HTTP 200、媒体类型为 text/plain、无 Content-Encoding、正文最多 64 字节的响应。去掉首尾空白后必须是单个有效公网 IP，私网、保留地址、JSON 或无法解析的响应均不能确认公网地址。

实时 `publicFamily` 表示响应中的地址族，取 ipv4、ipv6 或 unknown，与请求目标的 family 分开。每个目标序列分别为两个地址族建立基线。首次成功、双栈间切换或失败本身不触发变化事件。只有同族有效地址与上次不同才产生 `quality.publicIPChanged`，事件 key 为目标 ID。重启后重新建立基线。

`publicChanges` 返回查询区间内最多最近 128 个标记，格式为 `{at,id,series,kind}`。kind 为 `baseline4`、`baseline6`、`changed4` 或 `changed6`。标记和变化事件不包含实测公网地址。旧响应缺失该字段时不能从 wan.ip 补推。

#### 测速配置

`speed.enabled` 独立控制测速。启用时需同时配置 `speed.download.url` 和 `speed.upload.url`，分别支持 GET/HEAD 和 POST。`speed.minutes` 为 0 时仅手动，60–10080 时定时运行。

```js
const quality = await read('quality.summary', { from, to, zone })
async function startSpeed(checked) {
  if (checked.running || !checked.revision) throw Error('请重新核对测速状态')
  return manage('quality.speed', { revision: checked.revision })
}
```

调用 startSpeed 前核对已保存的目标与费用。启动后可每两秒读取一次 `quality.summary`，例如最多 18 次。历史区间必须覆盖启动时刻才能查到对应记录，未确认完成时不要重复启动。

### 告警和通知

[告警契约](contracts/alerts.md) 定义规则评估、跨日静默、冷却、恢复和六种渠道。

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `alerts.status` | `{}` | `revision,active,states,failed,dropped,sent,channels?`。states 按规则 ID 索引，含 `active,ack,mute,since,hits,last,seen`，可含 `sampleEnd,opened,incidentRef,baselines` |
| `alerts.history` | `{key?}`，按原目标键精确过滤 | `{alerts,revision}`，最新在前，最多 256 条。每项含 `at,id,key,level,kind,message,suppressed`，可含 `dropped,eventId` |
| `alerts.ack`（写） | `{id,revision,incidentRef}`，只确认本次活动告警 | `{ok:true}` |
| `alerts.mute`（写） | `{id,seconds,revision}`，seconds 必填，0–604800，0 解除 | `{ok:true}` |
| `alerts.test`（写） | `{kind,revision}`，仅已启用的渠道，绕过静默 | `{ok:true}` 表示入队，队列满返回 `queue_full` |

`active` 为活动规则数，states 中的 mute 是静默截止秒。channels 按渠道 kind 给出 `{sent,failed,dropped}`。历史 kind 为 open 或 recover。确认时还要提交 `states[id].incidentRef`，它在同一规则下次触发时更换。缺少引用返回 `invalid_arguments`，活动已结束或合法引用过期返回 `incident_changed`。eventId 仅关联源事件。设备规则按当前逻辑设备全部成员计量，历史保留原键。查询合并前的告警需分别查询成员键。当前分组告警另查 `g:组名`，不据此推断历史归属。

```js
const [rules, activity, recent] = await Promise.all([
  read('config.get', { module: 'alerts' }), read('alerts.status'), read('alerts.history')
])
if ([activity, recent].some(x => x.revision !== rules.revision)) throw Error('config_changed')
async function acknowledge(id) {
  const current = activity.states[id]
  if (!current?.active || !current.incidentRef) throw Error('incident_changed')
  return manage('alerts.ack', { id, incidentRef: current.incidentRef, revision: activity.revision })
}
async function muteRule(id, seconds) {
  if (!Object.hasOwn(activity.states, id)) throw Error('请先启用该规则并重读状态')
  return manage('alerts.mute', { id, seconds, revision: rules.revision })
}
```

`alerts` 配置含 `maskDevices`（默认 false）、`zone`（默认 Local）、`quiet`、`rules` 和 `channels`。默认无规则和通知。免打扰时段 `quiet` 使用 `HH:MM-HH:MM`，起止不能相同，可跨午夜，例如 `22:00-06:00`。空字符串关闭免打扰。单条规则只有启用后才能静默，尚未触发也可静默。开启 maskDevices 后通知与 `alert.open`、`alert.recover` 事件隐藏设备 MAC，本地历史、原始发现事件、规则名和组名仍可能包含身份信息。

- 最多 32 条规则，每项 `id,name,enabled,level,target,any,count,duration,cooldown,conditions`。name 非空且最多 96 字节。id 唯一，1–32 位字母数字、短横线或下划线。level 同事件级别。target 取 wan、设备键或组键。any 默认为 false。连续次数 1–720，持续 0–86400 秒，冷却 0–604800 秒。
- 每条 1–6 个 `{metric,threshold,direction?,window?}`，按大于等于正阈值匹配，阈值最多 10¹⁸，百分比信号最多 100。支持 `quality.wanDown`、`quality.ipv6Down`、`quality.dnsDown`、`quality.lossPct`、`quality.redials`、`quality.pppoeRedials`、`quality.rtt`、`quality.jitter`、`system.storeFailed`、`system.collectorFailed`、`system.storagePct`、offline、device.new、wan.ip、`quality.publicIPChanged`、rate、bytes、deviation。布尔与事件阈值为 1。纯全局条件用 wan，offline 指定设备，事件单独成规则并使用 wan、count 1、duration 0。
- 公网地址变化使用 `quality.publicIPChanged` 单事件规则，接口地址变化仍选 `wan.ip`。只监测 PPPoE 重拨选 `quality.pppoeRedials`，阈值为最近一小时次数，无需传 direction 或 window。
- rate、bytes、deviation 要求 direction 取 down、up 或 total，分别以 B/s、B、百分比设阈值。bytes 另选 day、week、month、24h 或 30d。deviation 比较连续两小时均速，要求各覆盖至少 90% 且基线为正。含历史条件的规则每分钟评估，其余按样本或事件评估。未知中断连续命中，保留活动告警。
- `alerts.status.states[id].baselines` 按 deviation 条件顺序给出最近评估，含 `direction,currentSeconds,previousSeconds`，可含 `currentRate,previousRate,changePct,reason`。两段分别为评估时刻之前的最近一小时和再前一小时。按各自覆盖秒数计算 B/s，增幅为两段均速之差除以前一段均速再乘 100。任一段不足 3240 秒、前一段均速为零或目标不可用时，reason 分别为 `coverage`、`zero_base`、`target`。缺 changePct 时不显示零增幅。该数组不随告警历史持久化。
- 最多 6 个渠道，`kind` 唯一，`enabled` 默认关闭。webhook 填完整 HTTPS `url`，bark、gotify 填 HTTPS 根 `url` 和 `token`，ha 填完整 HTTPS 服务 `url` 和 `token`，telegram 填 `token,chat`，smtp 填 `smtps://主机:端口` 形式的 `url` 及 `from,to,password`。仅成功入队的触发通知启动冷却。入口和各渠道分别最多排队 64 项。只有成功发出触发通知的渠道才发送对应恢复通知。更换启用渠道、凭据、地址或脱敏策略可能取消待发消息。静默与冷却不补发，历史可能仍有记录。

以下是可放进 rules 数组的单条规则。默认关闭。启用后连续三个有效样本的 WAN 下载速率达到 1 MiB/s 即满足触发条件。保存时保留其余规则和渠道。

```json
{"id":"wan_down_rate","name":"下载速率","enabled":false,"level":"warning","target":"wan","any":false,"count":3,"duration":0,"cooldown":600,"conditions":[{"metric":"rate","direction":"down","threshold":1048576}]}
```

### 存储和备份

[存储契约](contracts/storage.md) 和 [设置说明](contracts/settings.md) 列出保留策略及挂载要求。`storage.status` 读取 `{}`，返回 `revision,path,bytes,limit,earliest,memoryEarliest,estimatedDays,writtenBytes,lastSave,problem,busy,jobId,jobs,lastOp,lastResult,lastAt,backups,nextBackup`。容量用字节，预计保留天数可为 null。backups 项含 `name,ref,kind,bytes,at`。配置另用 `config.get` 读取。

- `earliest` 为磁盘清理后仍保留的最早历史，`memoryEarliest` 为当前内存可查询的最早历史。两者可能不同。迁移期间还可返回 `legacyBytes,legacyChanged`，迁移保护机制见[历史存储契约](contracts/storage.md)。
- `problem` 描述历史存储问题。可选 `stateProblem` 指模块状态写入问题。`backupProblem` 可为 manual、scheduled、both 或 inventory，分别表示手动备份、定时备份、两者或清单异常。`backup.failed` 会影响 `system.storeFailed`。可选 `lastBackupSuccess,lastBackupFailure` 为本次运行中当前目标最近成功和失败的 Unix 秒，缺失不表示从未备份。

| 写方法 | 参数 | 作用 |
| --- | --- | --- |
| `storage.backup` | `{revision}` | 创建历史备份 |
| `storage.restore` | `{revision,name,ref,confirm:"restore"}` | 先创建回滚备份，再恢复指定历史，按预算合入提交后收到、且晚于备份末端的样本 |
| `storage.delete` | `{revision,name,ref,confirm:"delete"}` | 删除指定备份 |
| `storage.maintain` | `{revision,confirm:"maintain"}` | 执行维护、压缩与清理 |

表中按推荐的版本保护方式调用。name 使用服务器返回的完整标识，包含 local、manual 或 scheduled 前缀及斜杠，最长 100 字节，不能传文件路径。ref 是该清单条目的 32 字符引用，不能用任务号、时间戳或模块版本代替。恢复和删除必须回传 name 与 ref，切换目录、文件替换或清单变化时重新读取并确认。四种写操作返回 `{accepted:true,jobId}` 仅表示入队。轮询 storage.status，核对 jobs 中同一 jobId 的 op、at 与 result（running、ok、failed）。保留最近 8 条管理任务，任务缺失时无法确认结果。时钟未稳定或已有任务时可返回 `clock_unstable`、`busy`。历史备份不包含模块配置和凭据。

```js
const disk = await read('storage.status')
function backupArgs(checked, entry, action) {
  if (!['restore', 'delete'].includes(action) || !checked.revision ||
      !entry?.ref || !checked.backups.some(x => x.name === entry.name && x.ref === entry.ref))
    throw Error('请重新核对备份')
  return { revision: checked.revision, name: entry.name, ref: entry.ref, confirm: action }
}
// 用户确认后才将参数交给对应的 storage.restore 或 storage.delete。
async function checkJob(jobId) {
  const status = await read('storage.status')
  return status.jobs?.find(job => job.jobId === jobId)?.result ?? 'unknown'
}
```

`backup_changed` 表示引用已无法匹配，须重新列出并确认备份。若文件在入队后被替换，任务仍可能以 failed 结束。checkJob 中的 unknown 是客户端标记。遇到任务结果不明时保留原任务号，避免重新发起恢复或删除。

`storage` 配置含 `days`（1–36500 天）、`limitMiB`（1–4096）、`backupHours`（0–8760，0 关闭定时备份）、`backupCount`（1–32）、`backupDir,backupMount`。备份目录留空跟随历史，否则应位于 `/mnt/`、`/tmp/`、`/etc/` 或 `/usr/lib/` 下并以 `/wrtflow` 结尾。外置卷应核实挂载点，嵌套目录可指定实际 `backupMount`。历史目录由 UCI `main.history` 维护。实际覆盖还受配额、内存和降采样影响。

### 外部集成

[集成契约](contracts/integrations.md) 给出 MQTT 主题、Home Assistant 发现格式及 Nikki 统计边界。清理模式由配置启用，人工核查有独立写方法。

- `integrations.summary` 读取 `{}`，返回 `revision,status,outputs,dropped,pending,cleaned,cleanupPartial,reviewRef,offlineReview,archived,archiveLimit,archiveBlocked,scopeKnown,scopeTopics,localRunning,nikki`。status 按输出记录最近一次 `{at,ok}`，outputs 按 webhook、influxEvents 给出 `queued,failed,dropped`。pending 是发现主题数。localRunning 为本机 procd 实例状态或 null，与控制器独立。
- nikki 为空或含 `at,active,rows,partial,issue?,unknown?`。每行含 `kind,name,down,up,active,delay?`。仅汇总活跃连接存续期字节，路径、节点、嵌套组可能重叠。unknown 为真时连接总数未知。认证、HTTP、解析超限和数据异常分别可见 auth、http、limit、invalid，不能一概判作服务中断。
- `integrations.metrics` 读取 `{}`，返回 Prometheus 文本字符串，关闭时返回 `disabled`。LuCI `/metrics` 解包为纯文本。流量指标为最近有效区间字节与速率 gauge。

`integrations` 配置的所有开关默认关闭。

| 字段 | 取值与边界 |
| --- | --- |
| `prometheus,entities,metrics` | prometheus 为布尔开关。entities 为 1–32 个不重复的 wan、接口或终端键，默认仅 wan。metrics 非空且不重复，可选 traffic、quality、devices、alerts、system、nikki，默认全选。选择同样作用于 MQTT 和 InfluxDB 指标 |
| `nikki,influx,webhook` | 各含 `enabled,url,token`。分别使用控制器根地址、含 org 与 bucket 的 InfluxDB v2 写入地址、Webhook 完整 POST 地址。分别使用 Bearer、Token、Bearer 认证。优先使用 HTTPS |
| `mqtt` | `enabled,url,username,password,id,discovery,cleanup`。mqtt 或 mqtts 地址最多 2048 字节，须含端口，不带登录信息、查询串或非根路径。id 默认 wrtflow，1–32 位字母数字、短横线或下划线，同一代理上应唯一 |

`mqtt.username` 与 url、password 一样，非空时在 config.get 和 config.set 的返回中均为 `********`。用户名最多 128 字节，密码最多 512 字节，均不得包含 NUL、回车或换行。有密码时必须有用户名。保留原代理时按原样回传掩码和模块版本。更换代理时重新填写用户名和密码，无需认证则同时清空。不要从响应掩码推断两个代理使用相同账号。

事件输出独立于指标选择，仅含 `id,at,kind,level`。每个目的端独立排队 32 项，尽力投递，不重放。关闭 discovery 仍会发送普通指标。

#### MQTT 清理与核查

看板每次保存清理配置前都要求重新确认删除该独占设备 ID 的保留数据，修改表单后须再次勾选。此勾选不写入配置，也不替代后续的人工核查接口。

1. 先读取 `config.get` 的 integrations 配置和 `integrations.summary`，核对版本、代理及设备 ID。保持原地址、ID、用户名和密码，保留启用状态，单独设置 `mqtt.cleanup=true` 并用原版本保存。cleanup 要求 MQTT 启用。更改目标或认证信息必须先单独保存并重新核对，不能同时开始清理。
2. 用保存后的版本核对 summary。`pending` 只计发现主题，不能用它判断是否清理完毕。`scopeKnown` 表示清单匹配当前范围，`scopeTopics` 是已记录的主题数。等待 `cleaned=true` 表示已完成已知范围清理。直接禁用不会连接旧代理执行清理。
3. 若 `cleanupPartial=true`，历史范围仍待核查。非空 `reviewRef` 表示当前可以提交人工核查结果。管理员须先在原代理核对并处理遗留的保留消息，再执行 `integrations.confirmCleanup`（写），参数为 `{revision,ref,confirm:"verified"}`，ref 取本次 summary 的 reviewRef。成功返回 `{ok:true}`。确认仅更新核查状态，不向代理发送删除消息。引用过期或条件不满足返回 `invalid_arguments`。核查结束后取消 cleanup 并关闭或迁移。
4. `archived` 是已归档的范围数，`archiveLimit` 为 16，不含当前范围。`archiveBlocked=true` 时已暂停连接。需要离线核查时，关闭 MQTT，保存准确的原地址和设备 ID，等待旧工作线程退出。仅当已匹配的待核查范围没有已记录主题且 `offlineReview=true` 时，才可按同样方式人工核查确认。确认归档项只释放该项。

```js
async function confirmReviewedScope(editor, checked) {
  if (!editor.revision || editor.revision !== checked.revision ||
      !checked.reviewRef || !(checked.cleaned || checked.offlineReview))
    throw Error('请重新核对清理范围')
  return manage('integrations.confirmCleanup', {
    revision: editor.revision, ref: checked.reviewRef, confirm: 'verified'
  })
}
```

## 错误处理与复现

| 情况 | 客户端处理 |
| --- | --- |
| `unsupported_version`、`unknown_method`、`invalid_arguments`、`forbidden` | 核对协议、读写入口、字段类型和授权。方法放错入口也可能返回 unknown_method 或 invalid_arguments |
| `config_changed`、`config_conflict`、`device_changed`、`incident_changed`、`backup_changed` | 保留草稿和确认时的原对象，分别重读模块、计量配置、设备目录或备份清单。重新核对后才提交 |
| `missing_secret` | 核对目标及掩码来源，需要时重新输入。不要把凭据、会话令牌或完整请求写入日志 |
| `busy`、`timeout`、`unavailable`、`operation_failed`、断连 | 读取可退避重试。写入可能已执行，先核对状态、任务和历史，传输层不得自动重放 |
| `config_write_failed`、`config_sync_uncertain` | 前者表示平台未发布新配置。后者表示新配置已生效但目录同步失败，重读并在重启后核对 |
| `state_not_saved` | 业务操作在内存已生效，快照保存失败。重读对应状态并提示重启风险，设备操作还需刷新历史排行。不要重复发送通知、启动测速或重做合并 |
| `response_limit`、`analytics_limit` | 分页、缩短区间或减少分析对象。不要接收半份报告 |
| `speed_disabled`、`speed_busy`、`queue_full`、`clock_unstable` | 分别检查测速启用状态、冷却与运行状态、通知队列或系统校时。解除原因后重新确认操作 |

下列只读请求可用前文的 read 复现参数和时间错误。请核对错误码，不输出完整响应。

```js
for (const [method, args, expected] of [
  ['devices.list', { limit: 129 }, 'invalid_arguments'],
  ['events.list', { wait: 4 }, 'invalid_arguments'],
  ['history.dashboard', { from: 2, to: 1, target: 'wan' }, 'invalid_time']
]) {
  try {
    await read(method, args)
    throw Error('请求意外成功')
  } catch (error) {
    if (error.message !== expected) throw error
  }
}
```

在隔离测试数据上，用两个会话读取同一份设备档案。先用第一份版本保存新备注，再用第二份旧版本提交不同备注，应收到 `device_changed`。重读详情确认只保留第一次修改。若第二次保存前只有普通采样，档案版本应保持不变。配置测试可在两个会话打开 system 配置，先修改采样周期，再以旧版本保存，预期 `config_changed`。测试结束后使用最新版本恢复原配置。

## 客户端兼容建议

降级前先制作完整私有备份。回退到不支持 `pppoeCarriers` 的版本前，清空该映射并保存。回退到 r1 前还要移除旧版无法识别的探测类型和告警规则，或恢复与原包配套的配置。设备和质量的扩展证据与各自主档绑定，扩展缺失、损坏或主档变更后不匹配时，以可读主档为准。缺失的最后在线时间、公网观测或重拨分类按未知处理。详见[回退指南](MIGRATION.md)。

固定发送协议版本 1，遇到 `unsupported_version` 时停止写入。保留旧客户端对裸 Result 的解析，新调用优先使用版本化方法。返回对象允许增加字段，按实际覆盖和功能可用性处理缺省值。安装和依赖见[离线制包契约](contracts/package.md)，前端挂载与刷新见[外壳契约](contracts/shell.md)。
