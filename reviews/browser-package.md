# 浏览器与安装包审查

## 升级、恢复与权限

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| 高 | `tests/router-lifecycle.py` · `exercise` | 升级前主动停止旧服务，安装钩子即使未接管运行中的服务也能通过 | 旧服务运行时直接升级，核对旧进程退出、单实例和原时间窗 | `5b3caaf`，隔离客机在线换包及重启通过 |
| 高 | `tests/router-lifecycle.py` · `verify_range`、`exercise` | 回滚只检查存在覆盖字段，旧版读回空历史仍通过 | 要求旧时间窗覆盖大于零且字节一致，核验旧文件摘要和回滚后新增采样 | `5b3caaf`，回装旧版后原区间与新增采样均通过 |
| 高 | `MIGRATION.md` · 第 38–60、203–214 行 | UCI 读取失败时误用默认目录，另一套恢复凭证使两次启动均读回错误的 777 字节 | 读取异常立即停止，缺省路径须与停机快照一致才可发布恢复日志 | `eb4be0e`，12 类异常均被拒绝，两种合法路径连续加载通过 |
| 高 | `web/features/settings.js` · `selection`、`run` | 另一会话换目录或替换同名备份，旧确认框仍可用于恢复或删除 | 绑定确认时的名称与文件引用，目录变化后锁定操作直至新清单返回 | `4b2e3d0`、`a55375f`，双页面模拟旧引用被拒绝 |
| 中 | `web/features/settings.js` · `currentResult`、`checkJob` | 删除失败后文件消失，或同秒另有任务完成，页面误报成功 | 按任务编号和操作匹配终态，缺失结果显示未确认 | `4b2e3d0`，设置页同秒失败及交错任务回归 |
| 中 | `tests/router-lifecycle.py` · `running`、`stopped`、`main` | 串联命令掩盖自启失败，优化模式还会跳过断言 | 单独检查自启、进程和套接字，拒绝关闭断言的解释器 | `dab7f26` 第 204–226、512 行，原退出码误通过用例 |
| 中 | `tests/router-lifecycle.py` · `effective`、`roles` | 只读配置文件及管理员结果，无法发现运行值未生效或低权限角色越权 | 比对进程参数、存储配置和重启值，拆分只读、配置编辑、管理权限 | `5b3caaf`，三角色、挂载切换及配置持久化通过 |
| 中 | `MIGRATION.md` · 第 292 行 | 降级沿用 3650 天或 129 MiB，旧版拒绝启动 | 恢复旧版配套配置，核对 1–90 天和 1–128 MiB，缩减前保全副本 | `eb4be0e`，原版参数校验拒绝两个越界值 |
| 中 | `MIGRATION.md` · 第 293、310 行 | 旧版在外接盘缺失时自动创建历史目录，挂载后底层记录被遮蔽 | 降级后默认禁用自启，每次先确认实际卷身份 | `eb4be0e`，原版加载器缺目录复现，文档已补保护步骤 |
| 中 | `KNOWN_LIMITATIONS.md` · 第 93 行，`daemon/runtime_storage.go` · `installWithPolicy` | 恢复说明承诺保留全部新样本，重叠段实际取备份值，实体满载时终端覆盖为零 | 说明仅合入提交后晚于备份末端的尾段，受容量、保留期和预算限制 | `03def9d`，正常、重叠、满载三例终端下载分别为 500、15、0 字节 |
| 低 | `MIGRATION.md` · 第 284 行 | 按旧说明提交恢复或删除请求，遗漏确认字段被拒 | 列明恢复、删除、维护各自的确认值 | `eb4be0e`，对照 `daemon/runtime_storage.go` 第 226、239 行 |
| 低 | `ARCHITECTURE.md` · 第 72、112 行 | 省略版本可覆盖新配置，修改启动值也不能覆盖已保存的存储设置 | 说明版本保护的兼容例外和私有配置优先级 | `03def9d`，旧版本被拒，无版本可写，重启仍采用 30 天、8 MiB |

## 浏览器状态与导出

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| 高 | `web/app.js` · `refreshDisplay`，`web/host.js` · `dispose` | 延迟读取后切换隐私，旧身份仍可见且编辑请求能发出 | 同步卸载、清空敏感内容并撤销写权限，关闭隐私后重新授权 | `a25add6`，`rangeAndPrivacy` 及跨标签回归 |
| 高 | `web/host.js` · `update`，`web/app.js` · `range` | 第二个时段阻塞时第三个请求无法发出，分析页也受 93 天限制 | 新查询抢占旧读取，迟到结果失效并保留输入。分析支持 366 天加 2 小时，离页按原结束时间裁至 93 天 | `008741e`，忽略取消信号及长区间切页用例 |
| 高 | `web/app.js` · `ctx.invalidateHistory`、`load` | 暂停或自选区间合并后排行保留两行，写后立即暂停还会取消必要重读 | 写后按原区间重读，完成前锁定导出，保留筛选和暂停 | `ffad49b`、`338e1f1`，真实合并拆分 8→7→8，曲线累计不变 |
| 高 | `web/app.js` · `canExport`、`route`、`save` | 切换时段后暂停或更新偏好可下载旧报告，浏览器返回后旧对话框仍能保存 | 导航时清除快照，读取期间禁用导出，保存时重新校验页面和区间 | `b660e6f`，`pendingHistory` 及历史返回回归 |
| 高 | `web/app.js` · `beginDeviceWrite`、`verifyDeviceWrite` | 隐私切换中止合并回调，提交前提前核对，写入成功后仍导出 8 台 | 撤销旧界面权限，等待在途写入，回执丢失时只读核对，禁止重放 | `9157087`，`lateCommit` 延迟提交后恢复为 7 台，仅写一次 |
| 高 | `web/app.js` · `changed`、`historyCurrent`，`web/features/analytics.js` · `currentHistory` | 另一暂停标签和分析页仍导出旧设备，批量操作只核对首台会漏掉第二台 | 跨页通知失效，分页核对全部目标，确认前撤下报表并锁定导出 | `00c4625`、`9f705da`，三标签及 130 台跨页用例，确认后 JSON、CSV 均为 7 台 |
| 中 | `web/app.js` · `completeStorage`、`syncWrites` | 写入中途存储配额耗尽，待处理标记残留，两标签永久禁用导出 | 独立清理标记，广播和存储通知互补。两者均不可用时仅保护当前标签 | `9f705da`，`tests/shell-history.mjs` 的配额、禁用存储和丢广播用例 |
| 中 | `web/app.js` · `ctx`、`route` | 采样落后 3 秒时主图与详情边界不同，暂停导航仍前移 | 优先使用主历史返回的边界，暂停后列表、详情和返回共用冻结区间 | `ffad49b`、`b9e8a71`，`historyChanges`、`pausedNavigation` |
| 中 | `web/app.js` · `readAnalytics`，`web/host.js` · `setPaused` | 暂停后迟到轮询改变报告截止时间，主动切换时段又可能被取消 | 冻结最后展示的报告，区分主动请求与周期刷新 | `b660e6f`、`9157087`，`pauseReport`、`explicitPause` |
| 中 | `web/features/devices.js` · `save`、`syncEditor` | 提交后清空备注，另一会话抢先保存，拒绝或丢失回执后空草稿被覆盖 | 独立记录提交后的编辑，保留草稿并提示冲突，明确确认后才覆盖 | `04cb9b3`、`a9d71ea`，10 台和 512 台双页面复验，取消不写入 |
| 低 | `daemon/system.go` · 第 239–249 行，`daemon/dashboard.go` · `dashboard` | 时钟回拨后设备页状态未知，总览和主图仍使用未来在线证据 | 总览返回未知，主图清除未来状态，保留历史累计 | `a9d71ea`，512 台固定区间在线数依次为 512、未知、未知、512 |

## 统计与界面

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| 中 | `daemon/history.go` · `queryContext` | 5 秒帧内第 3 秒首次发现且无设备计数，主图覆盖 5 秒，详情仅 2 秒 | 从首次证据开始推断空闲，保留实际计数例外 | `990c02e`，首次发现前和整帧覆盖应为 0 秒和 2 秒 |
| 中 | `daemon/traffic.go` · `devicePart` | 聚合帧第 50 秒才发现设备，前 20 秒诊断多出下载 166、上传 33 字节 | 逐物理设备裁剪并分摊，对账差值采用相同规则，采集覆盖单独计算 | `5bae28a`，`TestTrafficPhysicalRollupReload` 及独立遍历。归档重载后 1,830 个整秒子区间的图表、终端字节和差值一致 |
| 中 | `web/features/devices.js` · `replace` | 500 台窄屏详情展开档案，轮询重建节点后键盘焦点丢失 | 按稳定分区标识恢复焦点及阅读位置 | `2f8835c`，详情轮询焦点回归 |
| 中 | `web/features/devices.js` · `curve`、`bindCurve` | 合并两台设备后有 86 个有效柱形，无键盘及触屏等价读数 | 提供键盘选点、触屏操作和文字读数 | `575345c`，合并速率图交互回归 |
| 中 | `web/chart.js` · 第 313–397 行 | 拖动后长按回跳起点，锁定后刷新又移至下一样本 | 拖动取消长按计时，刷新按时间重定位 | `629a8bb`，移动长按、拖动和刷新回归 |
| 中 | `tests/platform-browser.mjs` · `visit`，`web/features/analytics.css` · 热图布局 | 局部滚动区内可达按钮被判为整页溢出，五档宽度深浅色共 10 处误报 | 窄屏热图按可导航区块重排，保留页面溢出与键盘可达性检查 | `e086c9d`，后续 304 个布局及 160 次键盘操作复核 |
| 中 | `tests/platform-browser.mjs` · `visit` | 阻塞设备清单接口，加载提示仍在时矩阵已判定就绪 | 等待真实档案、分页及详情指标渲染 | `2836012`，第 58–77 行核对详情及第二页节点 |
| 中 | `web/features/analytics.css` · 热图填色，`web/features/analytics.js` · 小时格 | 正流量只用色块表示，浅色和深色实测最低对比度分别为 1.32 和 1.53 | 增加非颜色标记，区分无采样、空闲及正流量 | `dcd2030`、`82e2baf`，同一热图快照复核，原问题属于非文本辨识 |
| 中 | `tools/browser-benchmark.mjs` · `observe`、`frame` | 单点图被判未出图，隐藏内容仍算首屏就绪 | 识别有效点形，检查实际可见性，保留超时响应证据 | `74e3a71`，单点响应和隐藏内容注入 |
| 中 | `tools/browser-benchmark.mjs` · `hasName`、`validate` | 只剩地址或卡片显示 0 而接口返回 10，仍计入重绘样本 | 核对可见名称和就绪帧在线数，与接口及夹具数量交叉检查 | `8977394`、`0de36c9`、`81160e4`，`tests/browser-benchmark.mjs` |
| 低 | `daemon/device.go` · `deviceText`，`web/features/devices.js` · `profileError` | 66 字节中文名可提交，27 字节含特殊字符的名称因转义被拒 | 前后端均按原始 UTF-8 字节计长，单独约束编码后的快照 | `3246f0c`，多字节与转义字符用例 |
| 低 | `web/overview.js` · 事件及延迟卡片，`web/style.css` · 窄屏样式 | 320 像素延迟值截断，切换暗色后按钮短暂保留旧底色 | 保留完整数值和单位，主题切换同步更新颜色 | `41a6228`，`compactOverview` 深浅色检查 |

## 传输与网络回归

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| 高 | `daemon/browser_fixture_test.go` · `TestTransportFixed`，`tests/router-transport.py` · `validate` | 预填历史覆盖首次发现证据，200、500 台夹具设备合计高于分族合计 | 保留物理首次证据，独立验证首次时间、新设备标志和曲线名称，不放宽字节容差 | `dd795b2`，正常响应由 14/16 升至 16/16，12 个变异样本均拒绝 |
| 高 | `daemon/browser_fixture_test.go` · `previewSampler` | 500 台夹具推进 5 秒后，首台下载量改变，两个分析请求均与先前仪表盘不符 | 仅传输对照冻结采样和服务时钟，普通预览继续采样 | `19441b0`，`TestTransportFixed` 同时覆盖冻结与推进两种模式 |
| 中 | `daemon/rpc_chunks.go` · `rpcOutput`、`rpcContinue` | 1,023 KiB 可传，1,024 KiB 直读成功但 LuCI 超时，随后服务对象不可用 | 只读响应限量分块并使用一次性游标，管理操作不续读、不重放 | `19512f6`、`202e230`，注入版两档客机 48 次逐字节对照通过，1、2 MiB 分别为 4、7 块 |
| 中 | `daemon/rpc_chunks.go` · `rpcPart.send` | 连续三次首包断管占满快照配额，续读断管也会遗留快照 | 写出失败立即回收对应快照 | `8ab9a61`，`TestRPCChunkFirstWriteFailure`、`TestRPCChunkRotatedWriteFailure` |
| 中 | `package/root/usr/share/ucode/luci/controller/admin/wrtflow.uc` · 分块调用 | 两次登录的八次分块调用均缺少会话标识，续读未按登录隔离 | 首包和续读均绑定当前认证上下文，拒绝跨会话续读 | `8ab9a61`，`tests/router-transport-sessions.py` 双登录隔离及原会话完整读取 |
| 中 | `tests/router-transport.py` · `validate`、`measure` | 只返回设备键、占比合计达 139.09% 或整体互换两台的流量和曲线仍通过 | 按键核对名称、覆盖、流量、曲线及占比分母，跨接口比对同一时段 | `523b7fd`、`45a06b6`，16 份正常响应通过，52 份变异响应拒绝 |
| 中 | `tests/router-transport.py` · `receive` | 续读游标格式和分块边界未严格校验，畸形响应可通过 | 校验游标格式、块数、正文与封装字节上限 | `523b7fd`、`45a06b6`，`test_ubus_cursor`、`test_ubus_byte_limits` |
| 中 | `tests/router-network.py` · `check_offload`、`verify_delta` | 卸载测试接受采样停滞、WAN 归零或上传不足 | 要求新鲜覆盖、双向最低字节和实际旁路计数 | `523b7fd`、`45a06b6`，`test_offload_requires_fresh_wan_history` |
| 中 | `tests/router-network.py` · `check_rebuild`、`check_pause` | VLAN 重建后 WAN 归零或仅暂停 20 秒仍通过 | 验证重建后各计量增量，暂停至少 21 秒，缺口不补计 | `b8265e9`，`test_rebuild_and_recovery`、`test_short_pause` |
| 中 | `tests/router-transport.py` · `start`、`check_memory` | 128 MiB 客机用 52 MiB 软预算构造 200 台夹具触发内存不足，容易误判为传输失败 | 按客机内存选择夹具预算，核对进程连续性和内存不足记录 | `contracts/router-transport.md`，改为 24 MiB 后四档通过，仅适用于合成夹具 |

## HTTP 并发对照

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| 中 | `tests/router-transport-http.py` · `probe`、模式选择 | 单端口并发时业务与静态请求各失败 4/8，随后串行全过。模拟同端口丢失时双端口仍通过 | 分列严格单端口、双端口和客机回环，保留单端口负例 | `1ec6294`、`test_forward_modes` 已区分结果。`5b60d11` 对照保留单端口严格判定，同包监听队列 1 失败 8/16，队列 16 通过 16/16 |
| 中 | `tests/router-http-client.go` · `request`，`tests/router-lifecycle.py` · `json`、`api` | 错误版本、空值、布尔值、字符串及 JSONP 误通过，客机还接受超限正文前缀 | 校验版本、媒体类型、无错误字段及非负整数，额外读取一字节判超限 | `1ec6294`，`TestHTTPControl`、`test_envelope_and_legacy`，保留合法零值和旧版响应 |
| 低 | `tests/router-http-client.go` · `request`，`tests/router-lifecycle.py` · `request`、`json` | 异常响应头或错误正文中的模拟敏感标记进入诊断 | 仅输出状态和错误类别，不回显原始传输异常、正文或会话信息 | `1ec6294`，内存管道异常响应头、宿主串行错误及 `TestHTTPDeadlinesAndPrivacy` |
| 中 | `tests/router-transport-http.py` · 第 68–75 行 | 静态正文声明 5 字节，实际 4 字节后断开，宿主 19 次对照通过，客机拒绝 | 校验实际读取长度和剩余声明长度 | `55a9bb5` 后两端拒绝截短正文，完整 4 字节响应通过 |
| 低 | `tests/router-transport-http.py` · 第 69、109 行，`tests/router-lifecycle.py` · 第 154 行 | 客机原静态时限 22 秒，宿主使用 5 秒空闲时限仍接受总耗时 5.42 秒的分段响应 | 统一整次静态 5 秒、业务 22 秒，客机外层预留 164 秒 | `1ec6294`、`55a9bb5`，两段各延迟 2.7 秒，宿主与客机分别在 5.003、5.001 秒拒绝，业务请求在 22.010 秒拒绝 |
| 低 | `tests/router-lifecycle.py` · `json` | 合法 JSON 媒体类型后附无赋值参数，宿主接受而客机拒绝 | 解析完整参数并保留合法字符集声明 | `55a9bb5` 后两端拒绝无值参数，UTF-8 及合法引号参数通过 |
