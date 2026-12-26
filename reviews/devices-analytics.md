# 设备与分析审查

## 设备身份与在线状态

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| Critical | `daemon/main.go` 服务入口 | 直接调用旧服务分发器，设备与分析模块请求均无法到达处理器 | 接通版本化读写网关，保留旧查询 | `6742ce0`，`TestFullServiceSocketAndRestart` |
| High | `daemon/device_presence.go` 成员时钟 | 合并后仅从设备持续活动，拆分时主设备继承了从设备的在线时长 | 各物理成员单独累计，合并时计算在线区间并集 | `TestDeviceSplitClocks`、`TestDeviceAlternatingMembers` |
| High | `daemon/device_presence.go` 采样累计 | 两个五秒帧中间缺十秒，第二次累计了十五秒 | 只累计有效采样覆盖，缺口中断连续在线 | `TestDeviceMissingFrames` |
| High | `web/features/devices.js` 列表加载 | 宿主未提供 updateDevices 时，成功的空列表被显示成读取失败 | 可选回调缺失时仍正常渲染列表 | `1373595`，原最小宿主复验通过 |
| High | `web/features/devices.js` 详情编辑器 | 可写详情开启隐私后仍显示备注及关联信息 | 同步卸载敏感内容，提交前复查权限 | `a7fdfb3`、`a25add6`，复测备注控件为零 |
| High | `daemon/dashboard.go` 目标解析 | 仅有租约或主键无原始计数的合并设备进入详情时返回未知目标 | 从目录和成员解析逻辑设备，无流量显示空态 | `59ed502`，主键和成员键复测均为 99 B |
| High | `daemon/dashboard.go` 逻辑汇总 | 合并 10 B 和 90 B 两台设备，主视图仍按单个成员统计 | 排行、摘要和详情按成员去重汇总，保留原始查询 | `59ed502`，重新查询合计 100 B |
| High | `daemon/alert_metrics.go` 成员解析 | 对从设备设置规则再合并，原规则静默失效 | 从成员键解析逻辑归属，分组去重 | `7d5c6d3`，主键、成员和组均为 100 B、5 秒 |
| Medium | `daemon/device.go` 地址匹配 | 邻居和连接跟踪分别使用压缩与展开的 IPv6 地址，连接证据丢失 | 解析为规范地址后匹配 | `TestDeviceExpanded` |
| Medium | `daemon/device_presence.go` 地址时效 | 缓存邻居未更新，四十秒后再次采样却刷新观测时间 | 沿用最后有效证据时间 | `TestDeviceHintTimes` |
| Medium | `daemon/device_presence.go` 活动更新 | 无效采样携带非零值，下一帧空闲仍显示活动 | 拒绝无效活动证据，发现信息独立处理 | `TestDeviceInvalidEvidence` |
| Medium | `daemon/device_presence.go` 时钟回拨及读取 | 回拨后采样冻结，未活动成员保留未来地址和在线状态，总览与详情不一致 | 重建采样基准，读取时排除未来证据，保留累计时长 | `85330fe`、`499bbe8`、`04cb9b3`、`a9d71ea` |
| Medium | `daemon/device_history.go` 今日起点 | 午夜跳时的当地日期把前一天流量算入今日 | 使用当天首个有效时刻 | `85330fe`，当地日期边界回归 |
| Medium | `web/features/devices.js` 服务关联 | 服务记录有匹配地址，直接比较服务键和设备键却查不到 | 以有效观测证据关联服务，归属不明时保持未知 | `f1e784f`、`TestDeviceServiceEvidence` |
| Medium | `web/features/devices.js` 关联告警 | 合并设备属于触发告警的组，详情仅显示直接告警 | 纳入当前分组并标明来源 | `f1e784f`，组目标复测通过 |

## 档案编辑与持久化

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `web/features/devices.js` 编辑提交、`daemon/device.go` 写入 | 两页编辑同一档案，保存备注可能覆盖另一页的新分组或同字段修改 | 仅提交改动字段，校验版本，冲突需明确确认 | `1373595`、`654d217`，双会话及批量原子拒绝回归 |
| High | `web/features/devices.js` 草稿归属 | 另一页合并设备后，正在编辑的草稿被清空或失去原归属 | 保留草稿并阻止向新归属误提交 | `654d217`，合并期间双页编辑回归 |
| High | `web/features/devices.js` 保存回调 | 保存后继续清空备注，迟到、丢失或冲突回执导致轮询恢复旧值 | 区分提交版本与后续编辑，保留清空操作，只读核对未知结果 | `499bbe8`、`04cb9b3`、`a9d71ea`，512 台双页复验 |
| Medium | `daemon/device.go` 列表分页 | 512 台长文本档案一次返回超过网关容量 | 每页最多 128 台，跨页核对目录版本 | `654d217`、`TestDeviceGatewayPages` |
| Medium | `web/features/devices.js` 写入回执 | 状态写盘失败时合并已生效，界面未同步 | 说明重启风险，刷新档案及历史，避免重复提交 | `654d217`，状态写盘故障夹具 |
| Medium | `web/features/devices.js` 标签编辑 | 含中英文逗号和反斜杠的标签保存后被拆分 | 可逆转义分隔符与反斜杠 | `654d217`，标签往返测试 |

## 历史覆盖与字节分配

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `daemon/alert_metrics.go`、`daemon/analytics.go` 历史遍历 | 预算压缩将 940 B 移入受保护层，两模块只读到剩余 60 B | 遍历全部有效层，保护层独立计预算，覆盖保存失败及重试 | `TestAlertProtectedFrames`、`TestAnalyticsProtectedHistory`、`TestAnalyticsFullRetentionWithReserve` |
| High | `daemon/analytics.go` 查询预算 | 增强档积累 551,100 条读数后，查询最近一分钟或长账期被固定上限拒绝 | 定位本期、对比期和账期，按运行档预算限制扫描和输出 | `caa0ee3`，`TestAnalyticsAdvancedShortQuery`、`TestAnalyticsAdvancedMonth` |
| High | `daemon/history.go` retainedTail | 设备第 50 秒才出现，分钟帧截止点推进到第 30 秒已扣减设备字节 | 从物理首次证据起按原分母裁剪，重复切割保持整数前缀差 | `2db63c5`，`TestR21RetainedCounterInvariant` 在第 50 秒仍为 500/100 B，第 55 秒为 250/50 B |
| High | `daemon/sampler.go` recordTraffic、`daemon/history.go` expireFrames | 连续采样越过最后发现时间后实体被删除，第 30 秒在线仅 1,000/200 B，重载为 1,500/300 B | 保留仍受帧引用的物理起点，整帧到期释放引用 | `9d3b863`，`TestJointAligned`、`TestJointOnline` 和逐轮重启 22 个截止点通过，1,024 实体保护通过 |
| Medium | `daemon/device_history.go`、`daemon/history.go` 曲线分桶 | 两成员各 1 B，先合计再切片或重复分段导致子区间图表与查询不符 | 各物理列从原帧取整数前缀差再相加 | `TestDeviceCurvePrefixes`、`a40d202` |
| Medium | `daemon/device_history.go`、`daemon/analytics.go` 生命周期 | 设备只在末帧出现，前一有效帧也被计为空闲，覆盖从 5 秒变成 10 秒 | 排行、详情、曲线按首次证据裁剪，分组取覆盖并集 | `TestDeviceBeforeDiscovery`、`TestAnalyticsDiscoveryCoverage`、`TestAnalyticsDiscoveryUnion` |
| Medium | `daemon/dashboard.go`、`daemon/analytics.go` 目录回退 | 缺目录及计数，仅中间无效帧有发现时间，首帧仍被算作空闲 | 以可用计数或历史发现时间界定起点 | `f785a7f`、`TestAnalyticsSeenWithoutCounters`，覆盖恢复为 5 秒 |
| Medium | `daemon/dashboard.go` 首次索引、`daemon/store.go` 归档 | 第 513 台设备再次活动后，已结束空闲区间由 5 秒变为零 | 独立保留首次证据，后续活动不得改写既有覆盖 | `b957acf`、`TestF10Stable` |
| Medium | `daemon/store.go` 实体保存、`daemon/device_presence.go` seed | 仅发现无计数的设备冷启动后变成未知目标。目录初始化或首次计数又会抹去旧空闲区间 | 有界保存发现记录，目录继承较早证据，初始化后复查查询结果 | `TestF10Discovery`、`TestF10SeenThenCount`、`TestDeviceDiscoveryIdleCoverage` |
| Medium | `daemon/history.go` counterStart、`daemon/analytics.go` 成员投影 | 第 50 秒才产生 500 B，压缩后前 20 秒出现设备及流量 | 桶内按物理发现起点切片，再投影到逻辑设备 | `53d857b`、`TestPhysicalEvidenceSlices`，512 台及 64 个合并组回归 |
| Medium | `daemon/traffic.go` 诊断差额 | 聚合帧中首次发现前仍分配终端字节，掩盖分段差额 | 汇总与差额桶复用物理起点，采集覆盖独立计算 | `5bae28a`、`TestK09Coverage`，两段差额分别为 +500 B 和 −500 B |
| Medium | `daemon/device_history.go` 当前速率、`web/panels.js` 展示 | 100 B 样本实际用时 4.875 秒却按 5 秒计算，缺测时还显示零速率 | 统一单调采样时长，无有效终端覆盖时显示未知 | `a384968`、`f9482b5`，详情和主摘要均为 20.513 B/s |
| Low | `daemon/sampler.go` discoveryVictims | 1,024 个仅发现实体占满目录，新增实测设备使整帧终端覆盖失效 | 优先替换无计数引用的发现实体，保护实测列 | `78df3e5`、`TestF13Priority`、`TestF13NoMeasuredVictim` |

## 暂停、跨页写入与导出

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `web/features/devices.js` 操作完成、`web/app.js` 历史刷新 | 暂停后合并或拆分成功，主排行和导出仍保留旧身份 | 写后立即使历史失效，按原区间重读并保留暂停状态 | `ffad49b`、`f9482b5`、`338e1f1`，写后立即暂停复验 |
| High | `web/app.js` syncState、导出对话框和保存 | 切换时段时另一页更新偏好会恢复旧导出。浏览器返回后旧对话框仍可下载 | 导航时撤销旧快照，打开和下载时核对页面、目标与区间 | `b660e6f`，跨标签偏好和返回导航复验 |
| High | `web/app.js` beginDeviceWrite、verifyDeviceWrite | 合并在途时另一页切换隐私，卸载中止回调。若核对早于提交，旧排行又可导出 | 外壳跟踪写入，按版本限次只读核对，未知期间阻止导出 | `9157087`，延迟提交及回执丢失复验 |
| High | `web/app.js` syncWrites、`web/features/analytics.js` 下载 | 合并待确认时进入分析或打开另一暂停标签，提交后仍能下载 8 台的旧排行 | 跨挂载和同源标签传播失效，确认后按冻结区间重读 | `00c4625`，双标签排行、下载及同区间服务均为 7 台 |
| High | `web/app.js` 区间意图、`web/features/analytics.js` freezeLateRead | 从实时切至一小时后立即暂停，标题已切换，摘要和下载仍是旧区间 | 主动查询可完成，仅冻结周期读取，切换时撤下旧报告 | `513afe1`、`9157087`，摘要、下载和详情均为 3,600 秒 |
| Medium | `web/app.js` showPeriod、readAnalytics | 最近采样落后系统时间三秒，摘要和详情左边界跨过不同帧 | 将成功读取的实际边界传给详情和关联服务 | `ffad49b`，主视图与详情区间对照 |
| Medium | `web/host.js` 读取取消、`web/features/analytics.js` switchHeat | 暂停后释放周期请求，报告截止时间前移五秒，热力图也可被迟到响应改写 | 冻结最后成功区间，丢弃迟到的成功及失败结果 | `b660e6f`、`513afe1`，暂停后热力图与焦点不变 |
| Medium | `web/app.js` changed | 批量修改丢失回执，首台版本不变而后续设备已改变，导出持续被锁 | 分页核对完整目标集合及目录版本，禁止重放写入 | `00c4625`，`tests/shell-history.mjs` 首项版本不变用例 |
| Medium | `web/app.js` completeStorage | 写入途中填满存储，成功后标记未清，另一页仍显示 8 台且无法下载 | 独立清理标记并重试完成令牌，广播与存储分别通知 | `9f705da`，关闭广播后复验仍为两页 7 台、零残留 |
| Low | `web/features/analytics.js` waitForHistory、`web/app.js` readAnalytics | 未确认时切换隐私并进入分析，导出禁用但仍展示旧排行 | 发布和缓存前核验版本，清空旧图表并保留表单 | `9f705da`，等待和无法确认时均为零行，确认后恢复 7 台 |

## 分析与页面交互

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `web/app.js` 偏好更新、`web/features/analytics.js` 身份重绘 | 开启隐私并延迟响应，真实名称、完整设备键仍可见，导出按钮状态也未同步 | 同步清除旧身份、图例和事件，按隐私状态更新导出 | `5b3caaf`、`504e684`，延迟读取与双向隐私切换测试 |
| High | `web/host.js` 更新调度、`web/features/analytics.js` refresh | 阻塞第二次区间读取，第三次切换未立即发出 | 主动切换抢占旧读取，序号拦截迟到结果 | `008741e`、`504e684`，连续三次区间切换回归 |
| High | `web/features/analytics.js` load、refresh | 实时区间每五秒前移，响应慢于轮询，连续五轮成功结果全部丢弃 | 返回实际读取任务，合并待处理轮询 | `1f071ba`，慢响应连续轮询复验 |
| Medium | `daemon/analytics.go` 叠加键筛选 | 选择设备再切至发现前，失效键导致整份报告失败 | 移除失效选择并提示，保留 WAN 和有效曲线 | `TestAnalyticsStaleOverlays` |
| Medium | `web/app.js` 自定义跨度校验 | 分析选择 100 天被旧查询的 93 天限制阻止 | 按视图限制跨度，返回旧详情重新校验 | `008741e`、`5b3caaf` |
| Medium | `daemon/analytics.go` 分位窗口 | 单个日聚合帧虚构 96 个完整十五分钟样本 | 排除粗帧和缺测窗口，样本不足不发布分位 | `13dd5f8`、`TestAnalyticsNoSyntheticWindows`，19 与 20 窗口边界 |
| Medium | `web/features/analytics.js` syncHeat | 近 30 天截止时间同日从中午改到下午一点，当日值仍为 100 B | 按完整截止时间更新窗口 | `1f071ba`，实际页面更新为 200 B |
| Medium | `web/features/analytics.js` 同期范围校验 | 合法 366 天本期平移至前月生成 367 天，整页读取失败 | 平移后校验上限，超限回退等时长并提示 | `5588a73`、`1f071ba`，跨闰年月底复验 |
| Medium | `web/features/analytics.js` 当地日期平移 | 悉尼跨月经过跳时月初，目标时刻偏移一小时。圣地亚哥午夜回拨漏掉重复小时 | 用目标年月日和原钟点构造当地边界，处理空缺及重复时刻 | `fbbaaff`、`513afe1`，悉尼恢复 02:30，回拨日覆盖 90,000 秒 |
| Medium | `web/features/analytics.js` drawHeat、switchHeat | 近 30 天滚动五秒时先清空节点，键盘焦点和选中小时丢失 | 同模式更新保留节点至新结果就绪，恢复选区和滚动位置 | `fbbaaff`，320 像素复测保留周五 19 时 |
| Medium | `web/features/analytics.css` 小时网格、`web/features/analytics.js` drawHeat | 固定排列 24 个小时按钮，五种宽度的明暗模式均有截断 | 按容器分块并在缩放时保持焦点可见 | `e086c9d`，三种区间共 72 个布局组合，最窄每行四格 |
| Low | `web/features/analytics.js` switchHeat | 仅改本期起点，取消中的年度或近 30 天读取被显示为失败且不重试 | 区分取消与失败，仅在成功后记住区间，缺数据时重读 | `fbbaaff`，两种模式取消回归 |
| Low | `daemon/analytics.go` 分组、`web/features/analytics.js` ranking | 用户组与系统默认组同名，两行无法区分 | 标记系统分类，保留用户组原名 | `TestAnalyticsGroupLabels` |
| Low | `web/features/analytics.js` ranking、`web/features/devices.js` 分页 | 排行重排或列表换页后焦点退回页面，详情折叠状态丢失 | 按对象键和动作恢复焦点，保留展开状态和滚动位置 | `1f071ba`、`2f8835c`、`654d217` |

## 网络质量与服务

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `daemon/quality_probe.go` ICMP 接收 | 原始 IPv4 回包含首部时长 44 字节，固定 24 字节判断拒绝有效应答 | 用 ReadFromIP 读取并校验来源及载荷 | `68b0b77`、`TestQualityReply`，源码、报文和 J21 无外网卡 Linux 客机双栈 ICMP 断开与恢复均已验证 |
| High | `daemon/quality_probe.go` 代理建连 | 代理接受 CONNECT 后静默，探测一秒返回，1.5 秒连接仍未释放 | 拨号和连接共享截止时间，取消时关闭连接 | `68b0b77`、`TestQualityConnectCancel` |
| High | `daemon/quality_speed.go` 上传窗口 | 服务端收完上传再延迟应答，传输结束后完成的延迟探测仍算满载 | 用 WroteRequest 截断传输窗口，独立判断响应状态 | `68b0b77`、`TestQualityUploadWait` |
| Medium | `daemon/quality_probe.go` DNS 答案解析 | 问题匹配但唯一地址记录属于无关名称，探测误报成功 | 核对答案名称和有效别名链 | `TestQualityUnrelatedDNS` |
| Medium | `daemon/quality_probe.go` tick、publish | 离线样本过期后摘要已未知，共享信号仍可触发告警 | 定时刷新信号，即使主动探测关闭也移除过期值 | `dab7f26` 第 392 行在开关判断前发布，原例间隔 301 秒 |
| Medium | `daemon/quality_probe.go` 连续阈值 | 配置十秒间隔，相隔九百秒的两次成功仍触发连续恢复 | 超出有效间隔后重新累计 | `TestQualityScheduleGap` |
| Medium | `daemon/quality_probe.go` analysis | 仅两个 IPv6 目标失败便同时报告整体 WAN 异常 | 整体推断要求跨地址族证据，保留单栈诊断 | `TestQualityDualStack`，源码核对双栈条件 |
| Medium | `web/features/quality.js` 探测编辑器 | 可写角色开启隐私后仍能看到内部 DNS 查询域名 | 隐私模式隐藏敏感编辑内容 | `5409fbd`、`373cccd` |
| Low | `daemon/quality.go` 地址事件 | 相同地址中间隔一帧无效采样，恢复时重复产生变化事件 | 独立保留最后有效地址，未知区间中断在线累计 | `TestQualityAddressGap` |
| Low | `web/features/quality.js` 目标删除 | 删除首项目标后，下一目标的代理输入变成必填，无法改直连 | 单独选择代理路径，仅启用时必填 | `5409fbd`，核对代理字段启用条件 |
| Low | `daemon/traffic_services.go` 协议列表解析 | 极端重复协议且尾项类型错误，累计分配约 41.5 MB | 有界复用协议解析结果，保留整条拒绝语义 | `6e25e5a`、`fd70f25`，`TestTrafficB10ProtocolBudget` |

## 配置与操作回执

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `daemon/platform.go` 配置解码、`daemon/runtime_storage.go` 校验 | 携有效版本提交显式 null，存储策略和系统采样设置恢复默认值 | 拒绝非法空值，保持内存、文件和版本不变 | `3d69f36`、`TestK09Null`，五模块回归通过 |
| Medium | `daemon/runtime_config.go` 配置同步、`web/features/diagnostics.js` 保存 | 配置文件替换后目录同步失败，设置已生效却提示保存失败 | 提示持久化未确认，重读配置和版本，避免重放 | `9cfd05d`，五个编辑器故障注入均只写一次 |
| Medium | `web/features/alerts.js` 操作回执 | 状态目录不可写，静默已生效却显示操作失败 | 说明内存状态和重启风险，刷新告警，禁止重复通知 | `b218db7`，静默和测试通知故障回归 |
| Low | `web/features/settings.js` 权限提示 | 管理员开启隐私后被误告知缺少账户权限 | 区分隐私限制与账户权限，隐藏路径并禁用写入 | `477969f`，320 像素两种角色和隐私开关四组复验 |
