# WRTFlow 2 接口指南

本文对应当前版本的[公共契约](CONTRACTS.md)、[LuCI 控制器](package/root/usr/share/ucode/luci/controller/admin/wrtflow.uc)和[守护进程网关](daemon/api.go)。虽然产品已升级到 2.x，调用协议版本仍保持为 **1**。守护进程只监听本机 Unix 套接字，浏览器则通过已登录的 LuCI 会话中转访问。

**默认不外发数据。** 本文所有只读示例都不会触发网络探测、测速、通知推送、控制器轮询或指标上报；写操作生效前，请先确认目标和影响范围。需要注意，设备地址、组名、事件、历史和存储路径中仍可能包含隐私信息，前端的隐私模式只控制页面展示，不改变接口返回内容。

快速跳转：[权限与传输](#传输和权限) · [版本与配置](#配置与脱敏) · [事件流](#系统与事件) · [历史](#历史和计量) · [设备](#设备) · [分析](#长周期分析) · [质量](#网络质量和测速) · [告警](#告警和通知) · [备份](#存储和备份) · [集成](#外部集成) · [错误处理](#错误处理与复现)

## 快速读取

在已登录的 LuCI 页面中打开浏览器控制台即可运行下面代码；如果你的 LuCI 挂在自定义路径下，把 `base` 改成对应前缀就行。所有请求只发往当前同源站点。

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

需要写操作时可以使用下面的 `manage` 辅助函数。光定义函数不会发起任何写请求；每次调用都会现取当前会话的令牌，注意不要把令牌写进 URL、日志或命令行参数里。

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

后文的 JavaScript 示例都会直接复用 `read`、`manage` 以及前面声明的变量。写操作示例只定义函数，手动调用才会执行。发起管理请求前请确认当前会话有对应写权限且变更已核对无误，同时避免在日志里打印完整会话、配置、事件或请求体。

## 传输和权限

### LuCI

下表中的路径都相对于 `/cgi-bin/luci/admin/status/wrtflow`，权限由[菜单](package/root/usr/share/luci/menu.d/luci-app-wrtflow.json)和[ACL](package/root/usr/share/rpcd/acl.d/luci-app-wrtflow.json)控制。只读请求需要 `luci-app-wrtflow` 的 read 权限（包含 ubus `wrtflow.read`）；管理写请求需要 `luci-app-wrtflow-manage` 的 write 权限（包含 ubus `wrtflow.manage`），交互式管理端还需读取会话信息。`luci-app-wrtflow-config` 单独控制 UCI `wrtflow` 配置，与业务管理权限相互独立。

| 路径 | 请求 | 成功响应 |
| --- | --- | --- |
| `/session` | GET，沿用 LuCI 登录 Cookie | 版本 1 的 `data={writable,token}`；只读会话中 `token` 为 `null` |
| `/api` | GET 传 `method` 和可选 `args`（URL 编码的 JSON 对象，默认 `{}`），或 POST 表单传 `request` | 只读结果。GET 由控制器自动补 `version: 1`，`method` 最长 56 字节，`args` 最长 4096 字节 |
| `/manage` | 仅支持 POST 表单，必须同时传 `request` 和 `token` | 管理结果。校验登录会话、写 ACL 及匹配当前会话的 CSRF 令牌 |
| `/events` | GET，可带 `after` 参数，优先读取 `Last-Event-ID` 请求头 | `text/event-stream`，按下文游标规则续读和重连 |
| `/data` | GET，可带 `from=-600&to=0&target=wan` | `history.dashboard` 的裸 Result，成功响应不含外层版本封装 |
| `/metrics` | GET，无参数，需显式开启 `integrations.prometheus` | `text/plain; version=0.0.4; charset=utf-8`。未开启或取不到指标文本时返回 HTTP 503，仍需 LuCI 读权限 |

POST 请求使用 `application/x-www-form-urlencoded`，把完整的单行 JSON 字符串放进 `request` 字段（上限 73728 字节），不要直接发送裸 JSON 请求体。控制器会优先直连 Unix 套接字，如果系统缺少 ucode socket 扩展，则自动回落到 rpcd 桥接。连接失败时控制器不会自动重放写请求，所有 LuCI 响应都会标记 `private, no-store`。

### 协议 1

下面分别是请求、成功响应和错误响应的格式，每行一条独立消息。示例里的版本号仅作占位演示，实际调用请使用接口返回的真实值。

```jsonl
{"version":1,"method":"config.get","args":{"module":"system"}}
{"version":1,"data":{"revision":"0123456789abcdef0123456789abcdef","config":{"profile":"standard","interval":5,"saveMinutes":15,"downMbps":0,"upMbps":0}}}
{"version":1,"error":"invalid_arguments"}
```

- `method` 格式为 `模块.操作`：模块名 1–24 个小写英文字母，操作名以小写字母开头、总长 1–32 个字符（可含大小写字母、数字和下划线）。`args` 省略时默认 `{}`，显式传入必须是 JSON 对象。请按文档里的字段名传参，不要附带未定义字段；写请求会拒绝包含重复键的 JSON。
- 读写权限完全由接入入口决定，请求体本身不能提权。即使 HTTP 状态码是 200，客户端也要检查响应中的 `error` 字段。控制器层面的参数错误、无权限和连接失败通常分别对应 400 `invalid_arguments`、403 `forbidden` 和 503 `unavailable`；`/data` 的入口参数校验失败会返回 400 `{"error":"invalid_query"}`，而下游错误仍可能保留外层版本封装。登录态失效时还可能直接返回 LuCI 登录页 HTML。
- 常见网关错误码包括 `unsupported_version`、`unknown_method`、`invalid_arguments`、`forbidden`、`busy`、`timeout`、`response_limit` 和 `operation_failed`。读请求遇到 `busy` 可以退避重试，遇到 `response_limit` 则应缩小查询范围；写请求超时或断连后必须先读回状态核对，切勿直接重发。`state_not_saved` 表示改动已在内存生效但快照落盘失败，`config_sync_uncertain` 表示新配置已生效但目录同步失败，这两种情况都不能当作“未执行”处理。

### ubus、Unix 套接字和 CLI

在运行 WRTFlow 的 OpenWrt 本机上，使用有权限的账号可以执行以下只读命令：

```sh
ubus call wrtflow read '{"version":1,"method":"system.status","args":{}}'
printf '%s\n' '{"version":1,"method":"quality.summary","args":{}}' | /usr/sbin/wrtflow api
/usr/sbin/wrtflow query -600 0 wan
```

| 入口 | 读 | 写 |
| --- | --- | --- |
| ubus 对象 `wrtflow` | `read` | `manage` |
| CLI（标准输入传协议 JSON，标准输出读响应） | `wrtflow api` | `wrtflow manage` |
| Unix 流套接字 | `/var/run/wrtflow/data.sock` | `/var/run/wrtflow/manage.sock` |

- [rpcd 插件](package/root/usr/libexec/rpcd/wrtflow) 支持两种传参方式：一是直接传 `version,method,args`（`version` 缺省或为 0 时自动补 1）；二是传 `{"request":"完整协议 JSON 字符串"}`，非空 `request` 优先。后者把结果封装在字符串字段 `response` 中返回，可以绕开 ubus 对 64 位大整数的精度转换。只读调用若返回非空 `next`，就在同一会话继续调用 `read` 且只传 `{"cursor":"上次的 next"}` 拉取下一块，按序把所有 `response` 拼接完再整体解析 JSON；一旦某个分块过期或缺失，应丢弃整批数据重新查询。原生对象响应上限 48 KiB，字符串分块每块上限 320 KiB、单批最多 7 块（总长 2 MiB）。游标单次有效、20 秒过期，同时最多保留 3 个未完成快照。LuCI 控制器会把分块绑定到当前登录会话，受信任的本机调用若未传会话则落入独立的本机命名空间。直接模式超限时返回 `response_limit`，管理操作不支持分块续取。插件外层输入上限 148480 字节，内层协议请求仍限 72 KiB。远程调用 rpcd 受会话 ACL 约束，而浏览器 CSRF 令牌只用于 LuCI 管理表单。
- 本机直连套接字靠私有目录和文件权限控权。每次连接发送一帧以 LF 结尾的 UTF-8 JSON，读完一帧响应后关闭连接；请求上限 72 KiB、响应上限 2 MiB（均另加换行符）。服务端对读、写连接的超时限制分别为 5 秒和 14 秒。读并发按 `lite` / `standard` / `advanced` 档位分别限制为 2 / 4 / 8；管理入口最多 2 个连接且写操作串行执行，发生竞争时返回 `busy`。
- [CLI](daemon/main.go) 的 `query FROM TO TARGET` 以及 `data.sock` 上带非空 `target` 的旧版裸 Query 会继续返回使用原始键的裸 Result。CLI 本地通信失败时可能输出 `{"error":"unavailable"}` 并以状态码 1 退出，但即便进程返回 0，调用方也应检查响应里的业务错误。向管理入口发送凭据时，请通过受保护的标准输入传递。

## 时间、单位与身份

- 所有时间戳均为 Unix 秒，时间区间统一左闭右开 `[from,to)`。日历切分使用 IANA 时区名（如 `Asia/Shanghai`）。普通查询都传正整数绝对时间；只有 `history.query`、`history.dashboard` 和对应的 `/data` 接口支持负 `from` 和 `to=0` 的相对写法。遇到夏令时切换日，单日时长可能不足或超过 24 小时。
- 看板里的“本周”“本月”分别从浏览器当地周一零点或每月 1 日零点算到当前时刻；滚动 7 天和 30 天则直接倒推 604800 秒和 2592000 秒。自定义区间精确到秒：夏令时跳时中不存在的当地时间无法提交；编辑回拨重叠时段时，如果新时刻仍兼容原端点的时区偏移，会沿用该偏移。日期格式、12/24 小时制以及十进制/二进制字节单位只影响界面显示，比特速率一律采用十进制，接口输入和导出的时间格式也不受显示偏好影响。
- `down/up` 分别表示下行和上行。流量单位为 B，速率单位为 B/s，测速吞吐和配置带宽用 Mbps，延迟用 ms，`Pct` 表示百分数，`covered`、`seconds` 等覆盖时长以秒计。如果需要完整保留 64 位整数精度，请选用支持大整数的 JSON 解析器。
- 未知值可能表现为 `null`、字段省略、空字符串状态或覆盖秒数为 0；只要覆盖为 0，就应忽略对应计数。当终端采集完整覆盖时，已知设备的稀疏缺项可以视为空闲；但采集失败、时钟跳变、缺少有效基线或归档缺口都不能补零。聚合帧被查询区间裁剪时按整数前缀差分摊，平均速率始终除以实际覆盖秒数。
- 视角键约定：`wan` 为去重后的出口总量，`i:<ifname>` 为单接口，`devices` 为终端合计，`d:aa:bb:cc:dd:ee:ff` 为小写 MAC 物理键，`g:<组名>` 为设备分组；`router`、`ipv4`、`ipv6`、`lan`、`s:<id>`、`hairpin:<id>` 分别代表本机、终端协议族、可选内网、服务与回流视角，`unattributed` 仅用于独立测量。不同视角和代理统计可能观测到同一批流量，不能直接与 WAN 累加。
- 逻辑设备以主 MAC 为键，`members` 包含主键和所有原始成员。合并与拆分只改变当前映射关系，不会重写历史归档。服务端返回的设备名称和地址字段都应按外部不可信文本处理。

## 方法索引

| 模块 | 只读入口 | 管理入口 |
| --- | --- | --- |
| 配置 | `config.get` | `config.set` |
| 系统与事件 | `system.status`、`system.summary`、`events.list` | — |
| 历史与计量 | `history.query`、`history.dashboard`、`traffic.services`、`traffic.diagnostics` | — |
| 设备 | `devices.list`、`devices.detail` | `devices.update`、`devices.merge`、`devices.split` |
| 分析 | `analytics.report` | — |
| 质量 | `quality.summary`、`quality.speedStatus` | `quality.speedInstall`、`quality.speedServers`、`quality.speedRun`、`quality.speedCancel` |
| 告警 | `alerts.status`、`alerts.history` | `alerts.ack`、`alerts.mute`、`alerts.test` |
| 存储 | `storage.status` | `storage.backup`、`storage.restore`、`storage.delete`、`storage.maintain` |
| 集成 | `integrations.summary`、`integrations.metrics` | `integrations.confirmCleanup` |

下面各节依次列出各方法的 `args` 和成功响应中的 `data`（`?` 表示可选）。除注明“（写）”的方法外均走只读入口；配置读写统一使用 `config.get` 和 `config.set`。

### 配置与脱敏

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `config.get` | `{module}` | `{config,revision}`，当前模块的脱敏配置 |
| `config.set`（写） | `{module,config,revision}` | `{config,revision}`，校验、规范化并脱敏后的完整配置 |

支持的模块有 `system`、`storage`、`traffic`、`devices`、`quality`、`alerts` 和 `integrations`（其中 `devices` 配置恒为 `{}`）。历史、分析和事件模块没有配置入口。修改配置应先读出完整对象，改完后再整体提交，遗漏字段可能会被重置为默认值。单个模块的配置及其规范化结果上限为 64 KiB，其中 `integrations` 额外限制在 32 KiB 以内；写盘失败时返回 `config_write_failed`。

#### 并发修改

平台级 `revision` 是一个与 `config` 同级的不透明字符串：只要配置有实际变更或守护进程重启，版本号就会刷新，普通后台采样不会触发换版。提交修改时请带上打开编辑界面时拿到的旧版本，保存成功后同步更新本地的配置和版本号。如果收到 `config_changed`，应保留用户草稿、重新拉取最新配置做比对合并后再提交，千万不要直接套用新版本号把旧表单强行盖上去。

| 请求 | 版本来源和校验 |
| --- | --- |
| `config.set` | 所有模块都建议传入原版本，提交非空旧版本会被直接拒绝。为兼容旧脚本，部分写入仍允许省略版本，但这样无法防止并发覆盖；不过 `quality`、`alerts`、`integrations` 在回传掩码凭据或开启 MQTT 清理时必须带版本 |
| `quality.speedInstall`、`quality.speedServers`、`quality.speedRun`、`quality.speedCancel`、`alerts.ack`、`alerts.mute`、`alerts.test`、`integrations.confirmCleanup` | 必须传对应模块的 `revision`。服务端在管理锁内先验版本再执行，缺失、空值或不匹配都会返回 `config_changed` |
| 全部 `storage.*` 写请求 | 为兼容旧脚本允许省略版本，但只要传了就必须匹配，建议始终带上查看备份清单时的版本；恢复和删除还会额外校验文件引用 `ref` |
| `devices.update`、`devices.merge`、`devices.split` | 使用每个主档案对应的 `expected` 映射，设备模块的配置版本不能用来替代档案版本 |
| `traffic` 配置 | 需要同时提交平台字符串版本和 `config.revision` 数字版本，后者按自身规则独立递增 |

`quality.summary`、`alerts.status`、`alerts.history`、`integrations.summary` 和 `storage.status` 都会在 `data` 里附带对应模块的 `revision`；如果单次读取刚好跨过配置变更，会直接返回 `config_changed`。`integrations.metrics` 成功时仍返回纯文本字符串，但如果导出途中撤销了设备选择或关闭了 Prometheus，同样会返回 `config_changed`。即便多个并发接口都返回成功，客户端也应核对它们的 `revision` 是否一致：只要状态版本和当前表单对不上，就应暂停后续动作，避免基于旧地址、旧规则或旧清单触发外部副作用。需要注意，模块版本只保护配置本身，活动告警、后台任务和实时观测仍会独立演进。

```js
// 保存前留好原对象和原版本，基于副本只改需要变动的字段。
const original = await read('config.get', { module: 'system' })
async function saveInterval(seconds) {
  return manage('config.set', {
    module: 'system',
    revision: original.revision,
    config: { ...original.config, interval: seconds }
  })
}

// 示例里的客户端冲突判定，服务端实际返回以下两个错误码。
function configConflict(error) {
  return error.message === 'config_changed' || error.message === 'config_conflict'
}
```

这里的 `original` 只对应一次编辑保存；如果要连续保存多次，下一次必须改用上次保存返回的新对象或重新读取。

前端扩展通过 [web/api.js](web/api.js) 调用 `ctx.config(module)` 和 `ctx.save(module, config, revision)`，返回值就是脱敏后的配置对象；可以用 `ctx.revision(module, original)` 取出对象对应的版本。保存时版本号的优先级为：显式传入的版本 > 传入对象附带的版本 > 页面最近缓存的该模块版本，所以复制或重组对象时请显式带上原版本。受保护的 `ctx.write` 会在参数缺少 `revision` 时自动补入缓存版本，而独立脚本则需要自己传入。

所有配置字段都有严格类型约束：省略字段会按模块缺省规则处理，但不能传 `null` 来重置标量或嵌套对象，也不能把 `null` 当作版本号或数组元素。如果服务端返回的空集合原本就是 `null`，在它仍为空时可以原样回传；想主动清空列表请显式传 `[]`。所有字段名区分大小写，按本文档原样填写即可。

#### 凭据保留

[配置处理](daemon/runtime_config.go) 会把非空的 `url`、`token`、`secret`、`username`、`password`、`apiKey` 等敏感字段脱敏为 `********`。提交更新时，原样回传 `********` 表示保留现有凭据，传空字符串 `""` 表示清除（启用状态下仍要满足必填要求），字段名须使用规范大小写。对象数组按 `id` 与 `kind` 的组合匹配旧项。如果更换了目标地址，不能继续沿用旧接收端的用户名、令牌或密码，缺少可保留值时会返回 `missing_secret`；也不要把掩码字符串当成新凭据提交。

### 系统与事件

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `system.status` | `{}` | `version,started,now,timeSync,clockStable,last,status,profile,budgets,historyUsage,interval,saveMinutes,issues,signals,modules`。`status` 包含下文的历史状态字段，`budgets` 按当前档位给出 `heapMiB,readings,frames,readers` |
| `system.summary` | `{zone?}`，默认 UTC，最长 80 字节 | `today,month,online,downMbps,upMbps,interval,saveMinutes,signals,events,issues,activeAlerts`。两个 WAN 周期为 `{down,up,covered}` 或 `null`；`online` 不计归档设备，且 `online` 与 `activeAlerts` 可能为 `null`；`events` 最多返回最近 32 条 |
| `events.list` | `{after?,wait?}`，默认均为 0。`after` 为无符号序号，`wait` 为 0–3 整秒 | `{events,last,reset}`。只有游标追平当前最新序号时才会阻塞等待，全局同时只允许一个等待者 |

[系统配置](contracts/system.md) 中，`profile` 可选 `lite`、`standard`（默认）或 `advanced`；`interval` 为 1–15 秒（默认 5）；`saveMinutes` 为 1–1440 分钟（默认 15）；`downMbps/upMbps` 均为 0–1000000（0 表示未设限）。`issues` 里的每条系统诊断包含 `level,code,message,advice`。

`system.status` 顶层的 `timeSync` 只反映内核校时状态，取值为 `synchronized`、`unsynchronized` 或 `unknown`；判断相邻两个样本能不能安全算差分，仍要看 `clockStable`。服务每次启动会发 `system.start`，只有确认系统启动身份发生变化才会记 `system.reboot`，不要把服务重启次数当成路由器重启次数。两个系统接口返回的都是当前实际生效的采样周期和归档周期。

`historyUsage` 报告内存中的历史占用情况：当前保留的读数与常规帧数 `readings,frames`、生效上限 `readingLimit,frameLimit`，以及尚未落盘的保护帧数 `reservedFrames`。后者按已提交的存储进度统计，已经落盘但还留在内存里的保护帧不计入其中。注意 `interval` 单位是秒，`saveMinutes` 单位是分钟。

事件序号单调递增但不保证连续，不能拿时间戳去反推。`system.status.last` 是最新采样的结束时间秒，而事件续读游标只看 `events.list.last`。每条事件结构为 `{id,at,kind,key,message,level}`，`level` 为 `info`、`warning` 或 `critical`。内存事件窗口最多保留 256 条并按序号升序排列：首次拉取传 `after=0`，后续传上次拿到的 `last`。当游标超前、非零游标不晚于本次启动基线，或者游标之后已有事件被淘汰时，服务端会返回 `reset=true` 并附带当前完整可用窗口——此时应清掉旧游标和本地去重缓存、重读相关领域状态，再改用新窗口的 `last`，不要简单取新旧游标的最大值。

`/events` 沿用同一套游标规则（最多接受 16 位十进制数字）。单次请求最多阻塞等待 3 秒，写出 `retry: 1500` 和本批事件后结束连接。普通消息的 `id` 是事件序号、`data` 是事件 JSON；如果跨重启导致游标失效，服务端会先推一条 `event: reset`、`id: 0`、`data: {}` 通知客户端自动重设。虽然原生 `EventSource` 会自动重连，业务代码仍须监听 `reset` 事件做状态重建。另外，空批次并不意味着系统状态没变，下游繁忙或读取失败时也可能只收到 `retry`。需要拿到明确错误码时请直接调 `events.list`，同时避免并行挂起多个长轮询。事件流入口固定为 `/events`，没有独立的 `stream` RPC 方法。

```js
const stream = new EventSource(base + '/events?after=0')
stream.onmessage = e => console.log(e.lastEventId, JSON.parse(e.data).kind)
stream.addEventListener('reset', async () => {
  // 清空旧游标和本地事件缓存，按需重新拉取状态。
  try {
    const current = await read('system.status')
    console.log(current.last, current.clockStable)
  } catch {
    stream.close()
  }
})
// 页面卸载时记得调用 stream.close()
```

| 来源 | 事件 kind | signals 键 |
| --- | --- | --- |
| 系统与计量 | `system.start`、`system.reboot`、`system.gap`、`system.storage`、`system.migration`、`system.config` | `system.storagePct`、`system.storeFailed`、`system.collectorFailed`、`traffic.failed`、`traffic.partial`、`state.failed`、`backup.failed`、`runtime.eventDrops` |
| 设备 | `device.new`、`device.online`、`device.offline` | 在线数见 `system.summary` |
| 质量 | `wan.down`、`wan.up`、`wan.redial`、`wan.ip`、`quality.publicIPChanged`、`quality.change`、`speed.complete` | `quality.wanDown`、`quality.redials`、`quality.pppoeRedials`、`quality.ipv6Down`、`quality.dnsDown`、`quality.rtt`、`quality.jitter`、`quality.lossPct` |
| 告警与控制器 | `alert.open`、`alert.recover`、`nikki.down`、`nikki.up` | `alerts.active`、`alerts.failed`、`alerts.dropped`、`nikki.down`、`nikki.active` |

`signals` 是一组实时数值，布尔量以 0/1 表示，缺键即表示未知；重连和重拨次数的统计口径见[网络质量和测速](#网络质量和测速)。事件通知采用异步分派，缓冲容量 128 项，突发场景额外容纳 2048 项；`eventDrops` 统计的是分派阶段的丢弃数，与告警或外部集成的投递计数互相独立。

### 历史和计量

`history.query` 和 `history.dashboard` 都接收 `{from,to,target}`：`to=0` 表示取最新帧终点（历史为空时取当前时间），负 `from` 表示相对解析后的 `to` 往前倒推。解析后必须满足 `1 ≤ from < to ≤ now + 86400`，时间跨度最长 93 天，`target` 最长 64 字节。除 `wan` 和 `devices` 外，目标键必须能解析到实际实体，否则可能返回 `invalid_time` 或 `unknown_target`。

两者的区别在于归属和切分口径：`history.query` 保留原始物理键以兼容旧调用，直接按整帧分摊字节和覆盖；核对设备历史建议统一用 `history.dashboard`。即便只选了一个未合并的单 MAC，只要该设备的物理首次出现时间严格落在某个聚合帧内部，设备视图也只把字节分给首次出现之后的子区间（设备明细、分析、告警和诊断终端汇总都采用同一规则；诊断里的终端覆盖秒数衡量的是整条采集链路，因此可以早于首台设备出现）。`history.dashboard` 还会按当前的合并关系汇总曲线和列表行，传成员键也能查到所属逻辑设备。`/data` 走的是 `history.dashboard`，默认查最近 600 秒的 `wan`，其中 `from` 最多 11 个字符、`to` 最多 10 位数字，`target` 只允许 `wan`、`devices` 或以 `i:`、`d:` 开头且后续只含英文字母、数字、点、下划线、冒号和短横线的键。

[Result](daemon/history.go) 是一个扁平 JSON 对象：

| 字段 | 含义 |
| --- | --- |
| `from,to,target,now,first,last,step,resolution` | 已解析的时间范围、当前时间、历史首尾边界、图表步长和源帧分辨率 |
| `covered,clientSeconds,currentSeconds,total,recent` | 目标覆盖秒数、终端覆盖秒数、当前速率分母、区间总字节与最近帧字节。`total` 和 `recent` 均含 `down`、`up`；仅当 `currentSeconds > 0` 且对应计量有效时，才按 `recent / currentSeconds` 计算实时速率 |
| `series,rows` | 曲线点格式为 `[起点,终点,下行字节,上行字节,覆盖秒]`。行对象含 `key,name,role,down,up,recent,currentSeconds`（算速率时用本行的 `currentSeconds` 作分母，0 表示未知），还可含 `ip,ipv6,mac,seen,present`；设备行的可选 `icon` 取当前主档案的本地图标名 |
| `events` | 仅 `history.dashboard` 和 `/data` 返回。从最近 256 条事件里筛出落在已解析区间且不晚于当前时间的记录，结构同 `events.list` |
| `router,wan,lan,saved,diskBytes,diskLimit,days` | 运行和存储概览，还可能附带 `deviceError,storeError,relays,ignoredRelays,hardwareOffload,limited` |

总览、设备和接口页的主图共用当前查询时段里的 `events`：空数组说明窗口内确实没有匹配事件，只有对接缺少该字段的旧响应时，才回退到总览的最近事件。不要把这个 256 条的事件窗口当成全量历史；隐私模式下界面隐藏事件标记，导出的流量 JSON 和 SVG 也不会带事件详情。

[流量计量](contracts/traffic.md) 的两个接口都要求传入正整数绝对时间 `{from,to}`，跨度不超过 93 天且 `to` 不晚于当前时间加一天：

- `traffic.services` 返回 `{services}`，每项包含 `key,name,ip,proto,port,external,down,up,seconds,hairpinDown,hairpinUp,hairpinSeconds`，分别根据 `seconds` 和 `hairpinSeconds` 判断 WAN 入站与 LAN 回流的覆盖情况。
- `traffic.diagnostics` 返回 `{defaultLAN,telemetry,hardwareOffload,meters,history,difference,commonWAN,issues,pppoe?,reconciliation?}`。其中 `telemetry` 含 `wans,lans,softwareOffload,ipv6,rules,partial` 和可选 `issues`；`meters` 按计量键给出 `{down,up,seconds}`；`difference` 和最多 96 桶的 `history`（元素格式均为 `{from,to,seconds,down,up}`）只在共同覆盖时段里计算 `WAN - 终端 - 本机` 的有符号差值，不能拿这个差值直接断定流量归属。`issues` 是诊断项数组，局部告警并不代表所有计量都缺测。

`commonWAN` 为 `{down,up,seconds}`，只累计 WAN、终端和本机三方同时有读数的区间。单方向差异率公式为 `该方向有符号差额 / 同方向 commonWAN 字节数 × 100`，合计差异率则用双向差额之和除以对应字节之和。如果字段缺失、共同覆盖秒数为 0、秒数与 `difference` 对不上或分母为 0，界面应显示未知；没有独立未归属计数时，不要拿差额去硬填。当前 WAN 的 IPv6 地址、所选时段的终端 IPv6 流量和主动连通性探测三者互相独立。

#### 同期外网差异

从软件包 `2.0.1-r2` 起，v1 的 `traffic.diagnostics` 可以返回 `reconciliation`。请求参数、认证、旧字段和签名都保持不变。未取得共同覆盖时省略整个对象。除秒数与历史外，下表各项均为 `{down,up}`，单位为字节。

| 字段 | 含义 |
| --- | --- |
| `seconds` | 原始与 IP 层计量同时有效的秒数 |
| `rawWAN`、`rawDevices`、`router` | 在上述共同采样内的原始 WAN、终端和本机 WAN |
| `reference` | 在专用以太网承载上按会话识别的 IPv4 和 IPv6 流量，扣除链路头及 PPPoE 封装 |
| `clients` | 终端收发的 IP 字节，扣除已测得的链路头及填充 |
| `local` | LAN 侧由本机承接的终端请求和对应回复 |
| `rawDifference` | 每个方向的有符号原始差额，等于 `rawWAN − rawDevices − router` |
| `difference` | 每个方向的有符号 IP 层差额，等于 `reference − clients + local − router` |
| `history` | IP 层差额数组。每项为 `{from,to,seconds,down,up}`，边界与顶层 `history` 一致，覆盖独立，`seconds=0` 为缺测 |

合计时先把两个方向的差额相加，再除以两个方向的分母之和并乘 100%。两种分母分别取 `rawWAN` 和 `reference`，分母为零时显示未知。顶层 `difference` 和 `commonWAN` 可覆盖更多时段。跨升级、重拨或采集缺口时，请使用同一个 `reconciliation` 对象中的两组数做同期比较。

#### PPPoE 双层对照与计量选择

在 r3 的 `telemetry.wans[]` 中，`name` 是逻辑网络名，`device` 依然是三层接口；只有协议为 `pppoe` 且 netifd 的 `device` 与 `l3_device` 都合法且互不相同时，才会用 `carrier` 标出底层承载接口。可选字段 `counterDevice` 表示当前选定的计量接口；实际有没有有效增量和历史覆盖，仍要结合时间范围和有效秒数判断。

`traffic.diagnostics.pppoe` 是可选数组（对接缺少该字段的旧响应时不展示双层对照），每项对应一条当前选中的逻辑外网：

| 字段 | 含义 |
| --- | --- |
| `name,logical,carrier` | 逻辑网络名、PPP 三层接口名、承载接口名 |
| `source` | `logical`、`carrier` 或 `unavailable`，表示当前 WAN 计量来源 |
| `session,underlay` | 两层各自的 `{down,up,seconds}`。只取查询区间内两个原始接口列同时有读数的重叠时段并按相同边界裁剪，两边秒数相等；0 秒表示未知 |

双层对照是按当前映射去查历史列，无法保证整个时段内的拓扑或拨号会话都没变过。任一方向的两层字节绝对差同时达到 128 KiB 且占较大读数的 15% 以上时，会返回一条 `pppoe_gap` 提示；封装开销、共享承载和硬件卸载都会导致差值，不能单凭这条提示定因或归咎于代理，它也不会影响原有 `difference` 的计算。

如果查询时发现某一层的历史实体角色是 LAN（意味着接口列的上下行方向已翻转），系统会返回 `pppoe_direction`，并把受影响对照行的两侧覆盖置为 0（无法比较），其余线路独立判断。显式绑定承载后，接口重建当轮可能仍能看到 `carrier` 映射，但 `counterDevice` 会暂时缺省、`source` 变为 `unavailable`；而默认逻辑计量即使暂时没有有效增量，也可能继续返回 `counterDevice` 和 `source=logical`。遇到明确的下层接口索引失配时，必须等恢复一致后才会重新建立计量基线。

#### 计量配置

`traffic` 配置里的 `revision` 缺省为 0，每次保存需提交当前值加 1；遇到 `config_conflict` 时应重新读取再合并。`wans` 和 `lans` 各最多填 8 个逻辑网络名（1–32 位英文字母、数字或下划线，组内和组间都不能重复），留空时继承启动参数和旧 relay 配置。`excludeInterfaces` 最多 16 个实际接口，`excludeCIDRs` 最多 32 个网段，`localCIDRs` 按 LAN 名映射附加网段（合计最多 32 个）。`counterLimits` 按实际接口设置 `{bits,maxMbps}`（最多 32 项，位宽 32/64，单方向上限 1–1000000 整数 Mbps）。`lanTotal` 和 `autoServices` 默认关闭。`services` 最多 32 项 `{name,ip,proto,port,external}`，`proto` 为 `tcp` 或 `udp`，后端与外部端口均为 1–65535。

`pppoeCarriers` 是可选映射，默认为空（保存后空映射会省略）。键必须是 `wans` 里显式选中的逻辑网络名，值是该网络独占的承载接口名，最多 8 项；接口名须匹配 `^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,14}$`，不能填 `lo` 或把同一个承载绑给多条线路。请务必确认独占关系后再提交——例如逻辑网络 `dsl` 独占承载 `eth2.30`，在完整配置里加入 `"pppoeCarriers":{"dsl":"eth2.30"}` 即可；想恢复默认计量时，把 `pppoeCarriers` 改成 `{}`、保留其他字段并递增配置版本即可。

默认按逻辑接口计量，发现上下层重叠时会排除底层并提示 `wan_overlap`。手动切换到承载计量后会重新建立基线，只作用于后续 WAN 汇总，不回算旧历史。每条外网路径只计一层，同一个接口列在 WAN 汇总中最多计一次。如果因为网络变动、接口重建、绑定不符、非 PPPoE、承载共用或上下层重叠，导致任一条在线线路的显式绑定失效，该区间的整个 WAN 汇总会直接留空并提示 `pppoe_conflict`，不会偷偷回退到逻辑层；各有效接口的原始列仍照常保存，已确认离线的线路仍按原多 WAN 规则处理。

切换计量层不会改变质量探测、服务统计、本机收发和终端过滤的三层边界。旧版中继规则只匹配解析出来的 LAN 接口，有规则不代表有流量；透明代理、路由器反代和中继可能分别观测到同一业务的不同连接段，不能把终端流量和本机流量加起来充当 WAN 总量。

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

[设备档案](contracts/devices.md)最多保存 512 个原始档案。批量写接口里的 `keys` 为去重后的主键数组（1–64 项），服务端做整体校验，成功统一返回 `{}`。

| 方法 | 参数 | 结果或行为 |
| --- | --- | --- |
| `devices.list` | `{limit?,offset?}` | `{devices,full}`，分页时额外返回 `total,catalog`。每台设备含 `key,revision,name,group,state,members,first,last,lastOnline?,archived,profile,vendor,fresh,online,continuous,known,addresses`。`state` 为 `online`、`offline` 或 `unknown`，`online`、`continuous`、`known` 均为秒数 |
| `devices.detail` | `{key,from,to,zone}`。允许传成员键；起点为正，跨度最多 93 天，`to ≤ 253402300799`，`zone` 必填且最长 64 字节 | `device,connections,periods,series,serviceEvidence`。`device` 可含 `timeline`（`{at,state}` 数组）；`connections` 为摘要字符串数组，数据源不可用时为 `null`；`series` 为最多 96 个双向合计均速（B/s）或 `null`；`serviceEvidence` 按服务键记录设备地址与服务帧相交的最新观测秒，仅作候选参考 |
| `devices.update`（写） | `{keys,profile,expected?}` | 只更新传入的非空字段，字段值不能为 `null` |
| `devices.merge`（写） | `{keys,expected?}` | 至少传两项，第一项为主档案，合并后总成员数不能超过 8 个原始成员 |
| `devices.split`（写） | `{keys,expected?}` | 解散选中的逻辑设备组，恢复为各自原始档案 |

`full` 为真说明原始档案已达 512 份上限——归档和合并都不会释放原始名额。`lastOnline` 是最后一次确认在线的 Unix 秒（0 或省略表示未知），而 `last` 仅代表最后一次被发现，不能当作在线证据。`fresh` 表示首次发现距今不足一天。在线率只在 `known > 0` 时按 `online / known` 计算，`unknown` 状态既不算空闲也不算离线。

`addresses` 按物理成员和地址族分组记录：列表接口里每个成员只保留最近的 IPv4 和 IPv6 各一条，详情接口每个成员最多保留 8 条。每条含 `key,ip,at`（`at` 为最近观测秒），还可带起始观测 `since`、中间观测秒数组 `samples` 和共存标记 `shared`。同一个 IP 离开后再次出现会产生新记录，因此不要按 IP 去重，也不能仅凭起止时间推断设备在这期间一直在线。

详情中的 `connections` 最多展示 12 条。只有当连接跟踪数据距今不超过 45 秒且至少关联到一个成员时，响应才会附带观测总数 `connectionCount`、是否截断 `connectionsTruncated` 以及采集或关联是否不完整 `connectionsIncomplete`。如果标记为不完整，总数只代表已观测到的部分；如果数组为 `null` 或缺少总数，不能当成“0 个连接”。

传入 `limit` 或 `offset` 任一参数即启用分页，结果按逻辑主键升序返回：`limit` 范围 1–128（默认 128），`offset` 范围 0–512（默认 0），`total` 为逻辑档案总数。翻页时用 `catalog` 校验档案及成员关系有没有发生变化（普通采样不会锁住各页的实时在线状态）。两项都省略则一次拉全表，但如果备注或名称很长，极端情况下可能触发 `response_limit`。

`expected` 是从勾选或打开编辑表单时记下的“主键 → `revision`”映射：键集合必须与 `keys` 完全一致，值必须是非空字符串。格式不对返回 `invalid_arguments`，版本冲突或主键已被合并返回 `device_changed` 并整批拒绝。手动修改资料或调整合并关系都会刷新档案版本；为兼容旧脚本，省略 `expected` 时允许无条件写入。发生冲突后请保留草稿，重新核对主键、成员和改动内容后再提交，切勿把从设备的草稿直接套到合并后的新主设备上。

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

`profile` 支持 `name,group,note,kind,icon,tags,pinned,archived`。名称、组名和备注的长度上限分别为 64、32 和 160 字节；`tags` 最多 8 个不重复非空字符串，单个最长 24 字节，所有长度均按 UTF-8 原始字节数计算，且不允许首尾空白、单独的星号、控制字符或 Unicode 格式字符。`tags` 直接传字符串数组（例如 `["A,B","C，D"]` 就是两个标签）。`kind` 和 `icon` 可留空，或取 `smartphone`、`tablet`、`monitor`、`laptop`、`router`、`tv`、`server`、`cctv`、`speaker`、`box`、`watch`、`printer`、`lightbulb`、`gamepad-2`。

`periods` 包含 `selected,today,week,month,history,current` 六个周期对象，均含 `down,up,seconds`。`selected` 还可附带 `peak,peakAt,rank,sharePct,frameDown,frameUp,measuredDown,measuredUp`：其中 `peak` 是双向合计的最高帧均速，`frame` 是单方向帧均速峰值，`measured` 是单 MAC 落盘的实测方向峰值；方向峰值对象格式为 `{rate,at,seconds?}`，上下行两个峰值发生时刻未必一致，不能直接相加。计算当前速率时用 `current` 的字节数除以 `rateSeconds`（缺少该字段则显示未知），`seconds` 只代表覆盖时长。`today`、`week`、`month` 分别按所选时区的当日、周一和月初累计，`history` 为保留期总计；首次发现之前没有本机计数证据的时段不计覆盖。

### 长周期分析

[analytics.report](contracts/analytics.md) 为只读接口，参数对象上限 4096 字节。必填 `from,to,zone`，需满足 `0 < from < to ≤ 4133980800`，跨度最多 366 天加 2 小时；`zone` 最长 80 字节且不能传 `Local`。可选参数包括：`compare:{from,to}`（同范围约束）、`keys`（最多 6 个去重后的逻辑设备或接口键）、`step`（0–86400 秒，0 表示自动）以及 `billDay`（1–31，默认 1，小月自动取月末）。

响应返回 `now,zone,current,previous?,step,lines,events,calendar,heat,billing,devices,groups,interfaces,fallback`：

- `current` 和 `previous` 为 WAN 周期摘要，含 `from,to,covered,resolution,bytes,average,peak,measured,p95,windows,utilPct`，流量与速率分 `down`、`up`、`total` 三项。计算 `p95` 至少需要 20 个完整且按 Unix 时间对齐的 900 秒窗口；缺少峰值索引时 `measured` 为 `null`。
- `lines` 中每条曲线含 `key,name,points,peak,measured,merged?`，`points` 格式同历史 `series`、最多 240 个点；没有记录或已并入主设备的对象可能会被省略。`events` 只包含内存事件窗口里落在本期的记录。
- `calendar` 以所选时区的 `YYYY-MM-DD` 为键，`heat` 按周一零点起划分 168 格（星期 × 小时），每格含 `down,up,covered`。日期缺失或覆盖秒数为 0 代表未知，不能补成 0 流量。
- `billing` 返回当前账期的 `from,to,covered,bytes,estimate`，只有至少覆盖满 1 天且覆盖率达到 80% 才会给出预估值 `estimate`。排行项含 `key,name,bytes,covered,live,sharePct`；`fallback` 标记是否发生目录回退。触发计算限制或缺少历史服务时返回 `analytics_limit` 或 `analytics_unavailable`。
- `groups[].deviceIndexes` 是同一响应中 `devices` 数组的 0 基下标，展开分组后直接按设备键跳转详情，不要把组名拼进 URL。遇到目录未知、下标重复或越界时，切勿拿别的请求的设备列表去硬拼；兼容旧响应缺少下标时，仅展示分组排行即可，不展开成员明细。
- 实测峰值 `measured` 按方向给出 `down,downAt,up,upAt`（缺测方向省略）；合并后的多 MAC 逻辑设备只返回同帧聚合峰值。`p95` 会剔除源帧粒度超过 900 秒或覆盖不完整的窗口。`live` 速率仅在最近 30 秒内的有效样本完整落入本期时返回。夏令时重复小时的数据会合并，跳过的小时则无覆盖。

```js
const { from, to } = report
const zone = 'Asia/Shanghai'
const analysis = await read('analytics.report', {
  from, to, zone, compare: { from: from - 86400, to: to - 86400 }, billDay: 1
})
const services = await read('traffic.services', { from, to })
```

上面的示例沿用前面查出的历史区间并简单左移 24 小时。看板里的“前一天 / 前一周 / 前一月”对比则会按当地日历平移端点后再传明确的 `compare` 区间（小月取月末，整日区间的排他终点取次日零点，跨夏令时两期秒数可以不同）。如果日历平移算不出有效区间，看板会提示改用等长区间——注意这个提示和响应里的目录回退字段 `fallback` 没关系。拉取热力图时可以单独调 `analytics.report`，传 `keys: []` 且省略 `compare`，并以响应里的 `current` 确认实际展示区间。

### 网络质量和测速

[质量契约](contracts/quality.md)把被动 WAN 状态监测、主动网络探测和独立授权的测速分成三条清晰边界：

- `quality.summary` 接收 `{from?,to?,zone?}`：省略 `to` 默认当前时间，省略 `from` 或传 0 默认往前推 24 小时，`zone` 默认 UTC（最长 80 字节）。要求起点为正、跨度最多 93 天且 `to ≤ 253402300799`。返回 `revision,days,changes,publicChanges,speeds,running,lastSpeed,speedtest,wan,probes,issues,probeHistory,probeEvents,probeOldest`。其中 `wan` 为 `up`、`down` 或空串；`days` 每项为 `date,covered,offline,longest,count,onlinePct`（采样间隙超过 300 秒就不连续计时）；`changes` 每项含 `at,name,kind,address` 及可选 `redialType`。注意 `wan.ip` 只反映路由器接口地址变化，不能拿来当 NAT 后的公网 IP。
- `wan.redial` 记录接口重连，其中 `redialType` 为 `pppoe` 表示已确认的 PPPoE 重拨，`other` 表示普通重连，省略代表分类未知。承载恢复时可能先记一条普通重连，等拿到新会话运行时长后再补标为 `pppoe`，客户端注意不要把同一条记录算重。
- 系统 `signals` 里的 `quality.redials` 统计最近 1 小时 `(now−3600,now]` 的接口重连次数，`quality.pppoeRedials` 只统计其中已确认的 PPPoE 重拨次数（多出口同一秒发生分别计数）。这两个实时信号独立于查询区间和 `changes` 留存上限：缺键表示未知，为 0 只代表窗口内没记录到，不能证明缺测时段一定没重拨。
- `probes` 为各探测目标的实时结果，含 `id,kind,path,state,family,ipv6,at,samples,rtt,jitter,lossPct,dns,connect,response` 及可选 `series,publicFamily`。`family` 取 `ipv4`、`ipv6` 或 `unknown`，只认目标里显式指定的地址族（域名不能因为 `ipv6=false` 就反推成 IPv4）。每个目标统计最近 20 次样本，还没攒够判定次数时 `state` 为空；`issues` 为诊断提示数组。状态变化最多留 512 条。
- `probeOldest` 是当前保留的最早探测时间秒（无记录为 0），系统最多保留最近 2048 次单目标观测。`probeHistory` 会把查询区间切成最多 96 个时段，再按目标、协议、路径和序列分组返回 `from,to,id,kind,path,samples,rtt,jitter,lossPct`（无观测时段省略）；`rtt` 取成功样本均值，`jitter` 取同桶相邻成功样本的 RTT 绝对差均值，缺测为 `null`。
- `probeEvents` 每项含 `at,id,kind,path,state,event,issues`，`event` 为 `down`、`recovered` 或 `observed`（表示区间开头已有异常或诊断线索变化），`issues` 仅作排障参考。实时探测超过两个周期没更新就会过期；`direct` 只代表未显式配代理；只有显式指定 IPv6 目标才算 IPv6 连通证据。
- `probes`、`probeHistory` 和 `probeEvents` 都按 `(id, kind, path, series)` 唯一区分。`series` 是保留历史里的序列号，只要改了目标端点或代理设置就可能递增——不要把省略了 `series` 的旧记录和新序列混在一起，也不要只按显示 `id` 合并。
- `speedtest` 是当前[测速任务](#ookla-测速任务)的状态。`running` 仅表示正在测速，`lastSpeed` 是最近一次测速启动的 Unix 秒，0 代表无记录。`speeds` 按启动时间筛选所选区间内的记录，系统总共保留最近 64 次。

`quality` 模块默认关闭所有主动探测。打开 `enabled` 后须配置 1–8 个 `targets`：`interval` 为 10–3600 秒（默认 60），`timeout` 为 1–8 秒（默认 4），`fail` 与 `recover` 阈值各为 1–10 次（默认 3 和 2）。每个目标包含唯一 `id`（1–24 位字母、数字、短横线或下划线）、`kind` 和 `url`：`icmp` 填 IP，`tcp` 和 `dns` 填 IP 加端口（`dns` 另填待查询的 `domain`，查 A 记录），`http` 填 HTTP(S) 地址，可选 `proxy.url` 指定 HTTP 正向代理（代理地址不能带路径或查询串）。所有地址都禁止内嵌用户名、密码或 `#fragment`。`http` 探测不跟随重定向，GET 响应要求 2xx 且正文不超过 64 KiB。如果想给同一个 HTTP 目标换代理同时保留原脱敏 URL，必须重新填入明文 URL，并在目标的 `secret` 字段里传入同样的明文 URL 做一次性确认（服务端校验后会自动移除该字段）。

#### 公网地址观测

`kind="publicip"` 是一种可选的主动探测，由管理员自行填写 `url`：必须以小写 `https://` 开头、最长 1024 字节，且不能填 `domain`、`proxy.url` 或 `secret`。启用后目标服务器会看到路由器的出口请求。客户端发送 `Accept: text/plain` 的 GET 请求且不跟重定向，只接受 HTTP 200、`text/plain`、无 `Content-Encoding` 且正文不超过 64 字节的响应；去掉首尾空白后必须是单个合法公网 IP，私网地址、保留地址、JSON 或无法解析的文本都不会被采信。

实时结果里的 `publicFamily` 表示响应返回的地址族（`ipv4`、`ipv6` 或 `unknown`），与请求目标的 `family` 分开统计。每个目标序列会为 IPv4 和 IPv6 各自建基线：首次成功、双栈间切换或探测失败本身都不会触发变化事件，只有同族有效公网 IP 与上次不同时，才会产生 `quality.publicIPChanged`（事件 `key` 为目标 ID）。守护进程重启后会重新建立基线。

`publicChanges` 返回查询区间内最近最多 128 条变化标记，结构为 `{at,id,series,kind}`，`kind` 为 `baseline4`、`baseline6`、`changed4` 或 `changed6`。为了隐私安全，标记和变化事件都不包含实测公网 IP；对接缺少该字段的旧响应时，也不要从 `wan.ip` 反推补齐。

#### Ookla 测速任务

只使用 Ookla 官方 Speedtest CLI。安装、查节点与测速需要管理权限及用户明确同意。请先向用户展示官方许可、使用条款、隐私政策、GDPR 数据处理及大流量提示，得到同意后再提交 `accept:true`。只读查询不会触发安装、节点请求或测速。四种写请求均需使用 `quality.summary` 或 `config.get` 取得的质量模块版本。

| 方法 | 参数 | 成功响应与限制 |
| --- | --- | --- |
| `quality.speedStatus` | `{}` | 直接返回与 `quality.summary.speedtest` 同结构的状态对象 |
| `quality.speedInstall`（写） | `{revision,accept:true}` | `{id}`，安装最长 90 秒 |
| `quality.speedServers`（写） | `{revision,accept:true,wan}` | `{id}`，查询最长 30 秒 |
| `quality.speedRun`（写） | `{revision,accept:true,wan,serverId}` | `{id}`，测速最长 120 秒 |
| `quality.speedCancel`（写） | `{revision,id}` | `{id}`，仅取消匹配的任务 |

`wan` 传空串使用系统路由，指定出口时传 `wans` 中的名称。`serverId` 为 0 时由 CLI 选点，也可传 1–2147483647 的节点 ID。任务串行执行，安装和节点查询各自至少间隔 10 秒，两次测速启动至少间隔 300 秒。写入返回 `id` 仅表明请求已受理。请按任务编号跟踪状态，避免把别的会话启动的任务当成本次结果。

| 状态字段 | 读法 |
| --- | --- |
| `arch,state` | 架构与 CLI 状态。`ready` 可用，`missing` 未安装，`invalid` 文件校验未通过，`unsupported` 当前平台暂不支持 |
| `id,job,error,cooldown` | 任务编号，阶段 `install`、`servers` 或 `run`，错误及建议，测速冷却剩余秒数。`job` 为空表示无在途任务 |
| `nextRun,scheduled,scheduleError` | 下次计划运行的 Unix 秒（0 表示已关闭或一次性计划已到期）、当前任务是否由计划发起、上次跳过原因 |
| `wans,wan,serverId` | 可选出口名称数组、本次出口与节点 ID |
| `serversWan,servers` | 列表对应的出口和最多 32 个节点。每项含 `id,name,location,country`。切换出口后请重新查询 |
| `samples` | 最近最多 240 个进度点。`phase` 取 `ping`、`download` 或 `upload`，`progress` 为阶段进度 0–1。速率见 `down,up`，延迟见 `idle,downLoaded,upLoaded` |
| `result` | 本次测速结果或 `null`。任务结束后核对 `error` 和非空结果的 `ok`，避免把任务结束误判为测速成功 |

`result` 与 `speeds` 的记录含 `at,source,ok,down,up,idle,loaded,downBytes,upBytes`。`source` 为 `legacy`（升级前历史）或 `ookla`。`scheduled` 为真表示定时测速。可选字段含 `wan,server,serverId,downLoaded,upLoaded,jitter,loss`。上下行速率以 Mbps 计，字节数以 B 计，`loss` 以百分数计。空载延迟 `idle`、下载与上传负载延迟 `downLoaded,upLoaded` 及抖动 `jitter` 均以 ms 计。Ookla 的 `loaded` 取已报告的下载与上传负载延迟中较大的一项。缺失指标留空，不推算旧记录中没有的数值。

测速成功或失败会记录历史并发布 `speed.complete`，消息分别为 `complete` 或 `incomplete`。取消后不新增历史和完成事件，已启动的测速仍计入冷却。安装与获取节点的结果请直接查任务状态。要通过已有通知渠道上报结果，请配置[单事件规则](#测速结果上报)。

```js
const quality = await read('quality.summary')
async function runOokla(checked, accepted, wan = '', serverId = 0) {
  if (accepted !== true || !checked.revision || checked.speedtest.state !== 'ready' ||
      checked.speedtest.job || checked.speedtest.cooldown > 0) throw Error('请重新核对授权与测速状态')
  return manage('quality.speedRun', { revision: checked.revision, accept: accepted, wan, serverId })
}
```

启动后可每秒查询一次 `quality.speedStatus`。任务结束、编号变更或页面退出时停止轮询。连接中断时先查任务和历史，再决定下一步。不要自动重发写入。

#### 定时测速

使用 `config.get` 读取 `quality` 模块的完整配置和 `revision`，保留探测设置，修改 `config.schedule` 后通过 `config.set` 提交完整配置和原版本。**关闭计划时省略 `schedule`，不要传 `null`。** 只改探测时请保留已读取的计划。计划需要独立授权，保存时不会自动安装 CLI，也不会恢复升级前的旧计划。

`schedule` 支持以下两种格式。仅在用户授权后提交 `accept:true`。`zone` 为 IANA 时区，页面使用浏览器时区。`wan` 和 `serverId` 与手动测速相同。

- **仅一次** 使用 `{accept:true,at,zone,wan,serverId}`。`at` 为未来的 Unix 秒，页面精确到分钟，不传 `time` 或 `everyHours`。计划到期后 `nextRun` 为 0。
- **定期** 使用 `{accept:true,time,everyHours,zone,wan,serverId}`，不传 `at`。`time` 为 24 小时制 `HH:mm`，`everyHours` 可取 1、2、3、4、6、8、12 或 24。填 24 表示每天执行一次。

例如，以下计划每天按上海时间在 `03:00`、`09:00`、`15:00` 和 `21:00` 执行。

```json
{"accept":true,"time":"03:00","everyHours":6,"zone":"Asia/Shanghai","wan":"","serverId":0}
```

手动与定时测速共用一个任务和冷却限制。任务忙、冷却中、CLI 不可用或指定出口不可用时跳过本次，不自动切换出口或补跑。通过 `quality.speedStatus` 或 `quality.summary` 中的 `speedtest` 查看下次运行时间与跳过原因。关闭计划不影响手动测速。

### 告警和通知

[告警契约](contracts/alerts.md)定义了规则评估、跨日静默、冷却、恢复和六种通知渠道。

| 方法 | 参数 | 返回 |
| --- | --- | --- |
| `alerts.status` | `{}` | `revision,active,states,failed,dropped,sent,channels?`。`states` 按规则 ID 索引，含 `active,ack,mute,since,hits,last,seen`，还可含 `sampleEnd,opened,incidentRef,baselines` |
| `alerts.history` | `{key?}`，按原目标键精确过滤 | `{alerts,revision}`，按时间倒序、最多 256 条。每项含 `at,id,key,level,kind,message,suppressed`，还可含 `dropped,eventId` |
| `alerts.ack`（写） | `{id,revision,incidentRef}`，仅确认本次活动告警 | `{ok:true}` |
| `alerts.mute`（写） | `{id,seconds,revision}`，`seconds` 必填（0–604800，0 表示解除静默） | `{ok:true}` |
| `alerts.test`（写） | `{kind,revision}`，仅限已启用渠道，绕过免打扰与静默 | `{ok:true}` 表示成功入队，队列满返回 `queue_full` |

`active` 是当前触发中的规则数，`states[id].mute` 是静默截止的 Unix 秒，`channels` 按渠道 `kind` 汇总 `{sent,failed,dropped}`，历史记录的 `kind` 为 `open` 或 `recover`。确认告警时必须传 `states[id].incidentRef`——同一条规则下次重新触发会生成新引用，缺少引用返 `invalid_arguments`，告警已恢复或引用过期返 `incident_changed`。`eventId` 仅用来关联源事件。针对设备的规则按当前逻辑设备的全体成员汇总计量，但告警历史保留触发当时的原始键；查设备合并前的历史告警需要分别查成员键，查当前分组告警则查 `g:组名`（不要据此反推历史归属）。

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

`alerts` 配置包含 `maskDevices`（默认 `false`）、`zone`（默认 `Local`）、`quiet`、`rules` 和 `channels`，默认不带任何规则和渠道。免打扰时段 `quiet` 格式为 `HH:MM-HH:MM`（起止不能相同，支持跨午夜如 `22:00-06:00`，留空关闭）。单条规则必须先启用才能静默，启用后即使还没触发也可以预先静默。打开 `maskDevices` 会在通知正文以及 `alert.open`/`alert.recover` 事件里隐藏设备 MAC，但本地历史、原始发现事件、规则名和组名里仍可能带有身份信息。

- 最多 32 条规则，结构为 `{id,name,enabled,level,target,any,count,duration,cooldown,conditions}`。`name` 非空且最长 96 字节，`id` 唯一（1–32 位字母、数字、短横线或下划线），`level` 同事件级别，`target` 取 `wan`、设备键或组键，`any` 默认 `false`。`count`（连续命中次数）1–720，`duration`（持续秒数）0–86400，`cooldown`（冷却秒数）0–604800。
- 每条规则含 1–6 个 `{metric,threshold,direction?,window?}` 条件，统一按“大于等于正阈值”触发（阈值上限 10¹⁸，百分比信号上限 100）。支持的指标：`quality.wanDown`、`quality.ipv6Down`、`quality.dnsDown`、`quality.lossPct`、`quality.redials`、`quality.pppoeRedials`、`quality.rtt`、`quality.jitter`、`system.storeFailed`、`system.collectorFailed`、`system.storagePct`、`offline`、`device.new`、`wan.ip`、`quality.publicIPChanged`、`speed.complete`、`rate`、`bytes`、`deviation`。布尔和事件类指标阈值填 1；纯全局条件配 `wan`，`offline` 指定具体设备，事件类条件须单独成规则并固定设 `target="wan"`、`count=1`、`duration=0`。
- 监测公网 IP 变化选 `quality.publicIPChanged` 单事件规则，监测接口 IP 变化仍选 `wan.ip`；只监测 PPPoE 重拨选 `quality.pppoeRedials`（阈值为最近 1 小时次数，不需要传 `direction` 或 `window`）。
- `rate`、`bytes` 和 `deviation` 必须传 `direction`（`down`、`up` 或 `total`），阈值单位分别为 B/s、B 和百分比。`bytes` 还须传 `window`（`day`、`week`、`month`、`24h` 或 `30d`）。`deviation` 对比连续两个小时的均速，要求两个窗口覆盖率均不低于 90% 且基线为正。带历史条件的规则每分钟评估一次，其余按采样或事件触发；数据未知会打断连续命中，但不会清除已经激活的告警。
- `alerts.status.states[id].baselines` 按规则里 `deviation` 条件的顺序返回最近一次评估详情，含 `direction,currentSeconds,previousSeconds` 以及可选 `currentRate,previousRate,changePct,reason`。两段时间分别是评估时刻前最近 1 小时和再前 1 小时，各自按实际覆盖秒数算均速（B/s），增幅公式为 `(currentRate - previousRate) / previousRate × 100`。若任一段覆盖不足 3240 秒、前一段均速为 0 或目标不可用，`reason` 分别返回 `coverage`、`zero_base`、`target`；缺少 `changePct` 时不要显示成 0%。该数组仅驻留内存，不随告警历史持久化。
- 最多配置 6 个通知渠道（`kind` 唯一，`enabled` 默认关闭）：`webhook` 填完整 HTTPS `url`；`bark`、`gotify` 填 HTTPS 根 `url` 和 `token`；`ha` 填完整 HTTPS 服务 `url` 和 `token`；`telegram` 填 `token` 和 `chat`；`smtp` 填 `smtps://主机:端口` 格式的 `url` 以及 `from,to,password`。只有成功入队的触发通知才会启动冷却；入口和每个渠道各自最多排队 64 条，且只有成功发过触发通知的渠道才会发对应的恢复通知。修改已启用渠道的凭据、地址或脱敏策略可能会取消队列里待发的消息。静默和冷却期间被拦截的通知不会补发，但告警历史里仍可能留有记录。

下面是一条可直接放进 `rules` 数组的规则示例（默认关闭，启用后 WAN 下载速率连续 3 个有效样本达到 1 MiB/s 即触发）；保存时请保留已有的其他规则和渠道：

```json
{"id":"wan_down_rate","name":"下载速率","enabled":false,"level":"warning","target":"wan","any":false,"count":3,"duration":0,"cooldown":600,"conditions":[{"metric":"rate","direction":"down","threshold":1048576}]}
```

#### 测速结果上报

`speed.complete` 为单事件规则。下例是 `alerts` 模块 `rules` 数组的一项，默认不会添加。通过 `config.set` 保存时请保留其他规则和已配置的通知渠道。

```json
{"id":"speed_report","name":"测速结果上报","enabled":true,"level":"info","target":"wan","any":false,"count":1,"duration":0,"cooldown":0,"conditions":[{"metric":"speed.complete","threshold":1}]}
```

手动和定时测速成功或失败都触发，取消或跳过不触发。原始事件的 `message` 保持为 `complete` 或 `incomplete`。成功通知包含下载和上传速率、空载延迟及有值的抖动和丢包率。结果摘要不含 IP、节点或结果链接。`cooldown:0` 允许每次上报，投递仍受已启用渠道、静默和免打扰限制。

### 存储和备份

保留策略与外置挂载规范见[存储契约](contracts/storage.md)和[设置说明](contracts/settings.md)。`storage.status` 传 `{}`，返回 `revision,path,bytes,limit,earliest,memoryEarliest,estimatedDays,writtenBytes,lastSave,problem,busy,jobId,jobs,lastOp,lastResult,lastAt,backups,nextBackup`。容量统一用字节，`estimatedDays` 可能为 `null`，`backups` 每项含 `name,ref,kind,bytes,at`。存储配置本身仍通过 `config.get` 读取。

- `earliest` 是磁盘清理后仍保留的最早历史起点，`memoryEarliest` 是当前内存里能查到的最早起点，两者不必一致。升级迁移期间响应还会附带 `legacyBytes,legacyChanged`，迁移保护机制见[历史存储契约](contracts/storage.md)。
- `problem` 报告历史存储异常；可选 `stateProblem` 表示模块状态落盘异常；`backupProblem` 取 `manual`、`scheduled`、`both` 或 `inventory`，分别对应手动备份、定时备份、两者或备份清单异常。`backup.failed` 会联动影响 `system.storeFailed`。可选 `lastBackupSuccess` 和 `lastBackupFailure` 是本次运行期间当前备份目标最近成功/失败的 Unix 秒，缺失并不代表历史从未备份过。

| 写方法 | 参数 | 作用 |
| --- | --- | --- |
| `storage.backup` | `{revision}` | 创建一份历史备份 |
| `storage.restore` | `{revision,name,ref,confirm:"restore"}` | 先自动打一份回滚备份，再恢复指定历史，并在预算内合入提交后收到、且晚于备份末端的样本 |
| `storage.delete` | `{revision,name,ref,confirm:"delete"}` | 删除指定备份 |
| `storage.maintain` | `{revision,confirm:"maintain"}` | 手动触发分段维护、压缩和清理 |

上表给出的是推荐的版本保护调用方式。`name` 必须原样使用服务端返回的完整标识（含 `local/`、`manual/` 或 `scheduled/` 前缀，最长 100 字节，不能自己拼文件路径）；`ref` 是该清单条目的 32 字符引用，不能用任务号、时间戳或模块版本顶替。恢复和删除必须同时传 `name` 和 `ref`，如果切换过目录、替换过文件或清单有变动，须重新拉取清单确认。这四个写方法返回 `{accepted:true,jobId}` 只代表任务已入队，客户端需轮询 `storage.status`，在 `jobs`（最多保留最近 8 条）里按同一个 `jobId` 核对 `op`、`at` 和 `result`（`running`、`ok`、`failed`）；如果 `jobId` 已被挤出队列，就无法确认最终结果。时钟不稳定或已有任务在跑时分别返回 `clock_unstable` 和 `busy`。注意：历史备份不含模块配置和凭据。

```js
const disk = await read('storage.status')
function backupArgs(checked, entry, action) {
  if (!['restore', 'delete'].includes(action) || !checked.revision ||
      !entry?.ref || !checked.backups.some(x => x.name === entry.name && x.ref === entry.ref))
    throw Error('请重新核对备份')
  return { revision: checked.revision, name: entry.name, ref: entry.ref, confirm: action }
}
// 经用户确认后，再把返回值交给 storage.restore 或 storage.delete。
async function checkJob(jobId) {
  const status = await read('storage.status')
  return status.jobs?.find(job => job.jobId === jobId)?.result ?? 'unknown'
}
```

如果收到 `backup_changed`，说明引用已经失效，须重新列出清单并确认；即便任务入队时校验通过，若文件在执行前被外部替换，任务最终仍可能以 `failed` 结束。上面 `checkJob` 里的 `'unknown'` 只是客户端自定义标记，遇到结果不明时请保留原 `jobId` 排查，不要贸然重发恢复或删除。

`storage` 配置包含 `days`（1–36500 天）、`limitMiB`（1–4096）、`backupHours`（0–8760，0 表示关闭定时备份）、`backupCount`（1–32）以及 `backupDir,backupMount`。`backupDir` 留空则跟随历史目录，填写时必须位于 `/mnt/`、`/tmp/`、`/etc/` 或 `/usr/lib/` 下并以 `/wrtflow` 结尾；使用外置存储时要核实挂载点，嵌套子目录可通过 `backupMount` 指定实际挂载点。历史目录路径仍由 UCI `main.history` 维护。实际可查的历史长度还受配额、内存和降采样影响。

### 外部集成

MQTT 主题规范、Home Assistant 自动发现格式及 Nikki 统计边界见[集成契约](contracts/integrations.md)。清理模式通过配置开启，人工核查则走独立写接口。

- `integrations.summary` 传 `{}`，返回 `revision,status,outputs,dropped,pending,cleaned,cleanupPartial,reviewRef,offlineReview,archived,archiveLimit,archiveBlocked,scopeKnown,scopeTopics,localRunning,nikki`。`status` 记录各输出最近一次的 `{at,ok}`，`outputs` 为 `webhook` 和 `influxEvents` 分别报告 `queued,failed,dropped`，`pending` 是待处理的发现主题数，`localRunning` 是本机 procd 实例运行状态（或 `null`），与控制器接口状态独立。
- `nikki` 为空，或含 `at,active,rows,partial,issue?,unknown?`。每行含 `kind,name,down,up,active,delay?`，只汇总当前活跃连接存续期的字节数，且路径、节点和嵌套策略组之间可能重叠。`unknown=true` 表示连接总数未知；`issue` 可能出现 `auth`、`http`、`limit`、`invalid`（分别对应认证、HTTP 请求、解析超限和数据异常），不能一概判成服务挂了。
- `integrations.metrics` 传 `{}`，返回 Prometheus 纯文本指标字符串，未启用时返回 `disabled`；LuCI 的 `/metrics` 入口会直接解包输出纯文本。流量指标以最近有效区间的字节数和速率 gauge 暴露。

`integrations` 模块默认全部关闭：

| 字段 | 取值与边界 |
| --- | --- |
| `prometheus,entities,metrics` | `prometheus` 为布尔开关；`entities` 为 1–32 个去重后的 `wan`、接口或终端键（默认仅 `wan`）；`metrics` 非空去重，可选 `traffic`、`quality`、`devices`、`alerts`、`system`、`nikki`（默认全选）。这套范围选择同样作用于 MQTT 和 InfluxDB |
| `nikki,influx,webhook` | 各含 `enabled,url,token`，分别填写控制器根地址、带 `org` 与 `bucket` 参数的 InfluxDB v2 写入地址和 Webhook 完整 POST 地址，认证方式依次为 `Bearer`、`Token`、`Bearer`，建议优先使用 HTTPS |
| `mqtt` | 含 `enabled,url,username,password,id,discovery,cleanup`。`url` 为 `mqtt://` 或 `mqtts://` 地址（最长 2048 字节，必须带端口，不能含认证信息、查询串或非根路径）；`id` 默认 `wrtflow`（1–32 位字母、数字、短横线或下划线），同一代理下保持唯一 |

与 `url`、`password` 一样，非空的 `mqtt.username` 在 `config.get` 和 `config.set` 的响应里也会脱敏成 `********`。用户名最长 128 字节、密码最长 512 字节，均不能含 NUL、回车或换行，且配置密码时必须同时提供用户名。保留原代理时原样回传掩码和模块版本即可；换用新代理时必须重填用户名和密码，不需要认证就把两个字段一起清空，不要看着响应里的掩码以为两个代理共用同一套账号。

事件推送独立于指标筛选，只发 `{id,at,kind,level}`；每个目标端各自维护 32 条容量的队列，尽力投递且不重放。关闭 `discovery` 只停发 Home Assistant 发现配置，普通指标照常发送。

#### MQTT 清理与核查

在看板里每次提交清理配置前，界面都会要求重新勾选确认删除该独占设备 ID 的保留消息，只要改过表单就要重新勾选。这个勾选只做前端防误触，不会写进配置，也不能替代后面的人工核查接口。

1. 先调 `config.get`（`module="integrations"`）和 `integrations.summary`，核对版本号、代理地址和设备 ID。保持原地址、ID、用户名、密码及启用状态不动，只把 `mqtt.cleanup` 改为 `true` 并带原版本保存（开启 `cleanup` 要求 MQTT 处于启用状态）。如果要改代理地址或凭据，必须先单独保存并核对，不能和开启清理混在同一次提交里。
2. 用保存后拿到的新版本轮询 `integrations.summary`。注意 `pending` 只统计发现主题，不能拿它判断是否清完；`scopeKnown` 表示本地清单匹配当前范围，`scopeTopics` 是已登记的主题数，要等到 `cleaned=true` 才说明已知范围已经清理完成。直接关掉 MQTT 开关不会去连旧代理做清理。
3. 如果 `cleanupPartial=true`，说明历史范围里还有可能残留的保留消息需要人工排查。当 `reviewRef` 非空时，管理员应先去原 MQTT 代理上核实并清掉遗留主题，再调 `integrations.confirmCleanup`（写），传入 `{revision,ref,confirm:"verified"}`（`ref` 取本次 `summary` 的 `reviewRef`），成功返回 `{ok:true}`。这个接口只更新本机的核查记录，不会往代理发删除指令；引用过期或条件不满足返回 `invalid_arguments`。核查完成后取消 `cleanup`，再按需关闭或迁移。
4. `archived` 是当前已归档的历史范围数（不含当前范围，上限 `archiveLimit=16`）；当 `archiveBlocked=true` 时，发布器会暂停连接。如果需要离线核查：先关闭 MQTT、保存准确的原代理地址和设备 ID，等旧工作线程退出；当匹配到的待核查范围没有已记录主题且 `offlineReview=true` 时，就可以按同样流程调用 `integrations.confirmCleanup` 完成确认。确认某条归档项只会释放该条名额。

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
| `unsupported_version`、`unknown_method`、`invalid_arguments`、`forbidden` | 检查协议版本、读写入口是否用对、字段类型和 ACL 权限。把写方法发到只读入口，也可能返回 `unknown_method` 或 `invalid_arguments` |
| `config_changed`、`config_conflict`、`device_changed`、`incident_changed`、`backup_changed` | 保留本地草稿和原版本对象，重新拉取对应的模块配置、计量配置、设备目录或备份清单，核对合并后再提交 |
| `missing_secret` | 核对目标地址与掩码来源，必要时重新输入明文凭据；不要把凭据、会话令牌或完整请求打进日志 |
| `busy`、`timeout`、`unavailable`、`operation_failed`、断连 | 读请求可以退避重试；写请求可能已经在服务端生效，必须先读回状态、任务或历史核对，传输层禁止自动重放写请求 |
| `config_write_failed`、`config_sync_uncertain` | 前者说明新配置没有发布成功；后者说明新配置已生效但目录同步失败，建议重新读取并在重启后复核 |
| `state_not_saved` | 业务变更已在内存中生效，只是状态快照落盘失败。请重新读取对应状态并提示重启可能丢状态（设备操作还要刷新历史排行），切勿重发通知、重复测速或再做一次合并 |
| `response_limit`、`analytics_limit` | 改用分页、缩短时间范围或减少分析目标数量，不要强行消费截断的半份结果 |
| `speed_busy`、`speed_cooldown` | 检查在途任务、取消编号、安装和节点查询间隔及测速冷却倒计时，确认状态后再试 |
| `speed_wan`、`speed_unavailable`、`speed_consent` | 分别核对出口列表与线路、CLI 状态、用户授权。不要自动补充同意参数 |
| `queue_full`、`clock_unstable` | 检查通知队列或系统校时，排除原因后再重新确认操作 |

在浏览器控制台里用前文的 `read` 可以直接复现参数和时间校验错误（仅核对错误码，避免打印完整响应）：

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

如果想在隔离测试环境验证并发冲突：用两个会话同时读取同一份设备档案，先用第一个版本改备注并保存，再拿第二个旧版本提交另一条备注，应收到 `device_changed`；重读详情会看到只保留了第一次改动，而如果两次保存之间只有普通后台采样，档案版本应保持不变。配置并发冲突同理：两个会话同时打开 `system` 配置，先改一次采样周期保存，再拿旧版本提交，预期收到 `config_changed`。测试完记得用最新版本把配置改回原值。

## 客户端兼容建议

降级前务必先做好完整的私有配置和数据备份。回退到不支持 `pppoeCarriers` 的版本前，先清空该映射并保存；回退到 r1 前还要删掉旧版不认识的探测类型和告警规则，或者直接恢复与旧包配套的配置。设备和质量的扩展状态文件各自绑定主档，一旦扩展缺失、损坏或主档变化导致摘要不匹配，系统会降级以主档为准，缺失的最后在线时间、公网观测或重拨分类均按未知处理，详细步骤见[回退指南](MIGRATION.md)。

客户端应固定发送协议版本 1，遇到 `unsupported_version` 时立即停止写操作。旧客户端对裸 Result 的解析仍会继续兼容，新开发建议优先对接版本化接口。服务端将来可能在响应对象里新增字段，客户端应忽略未知字段，并按实际覆盖秒数和功能开关处理缺省值。安装包与依赖说明见[离线制包契约](contracts/package.md)，前端页面挂载与刷新约定见[外壳契约](contracts/shell.md)。
