# 网络质量与存储审查

按故障根因合并复审记录。修复范围核对至 `dab7f26`。未分级表示原记录没有明确评级。复验依据列引用已有回归用例、实测结果或修复提交。

## 归档写入与容量

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| P1 | `daemon/store.go` · writeShards | 自动分片同步失败后继续采样，重试少记 595 B，五分钟边界前也出现多计 | 冻结失败批次，先重放原分片再写新增样本 | `e69259c`，`TestShardSyncAtEveryBoundary` 覆盖首、中、末片 |
| P1 | `daemon/storage_dir.go` · compactDay | 日档连续两次目录同步失败时仍删除来源文件 | 确认日档及目录持久化后再删小时档和分片 | `7c85271`，`TestDailySyncProtectsShards` |
| P1 | `daemon/storage_dir.go` · reconcileDay | 时钟回拨后，分片插在小时档两帧之间，被当成重叠 | 按实际帧区间排序合并，拒绝真实冲突 | `ee80227`，冷启动和压缩后均为 175 B、25 秒 |
| P1 | `daemon/store.go` · readLive、saveNext | 当前小时损坏后保存持续失败，后续小时无法落盘 | 隔离确认损坏的文件，从内存重建并继续保存 | `16cc2f8`，`TestStorageF05Damage` |
| P1 | `daemon/store.go` · load | 超过 1024 个实体后遗漏近期设备及 WAN 峰值，缺列仍显示完整覆盖 | 优先保留近期实体，独立恢复峰值，缺列标为缺测 | `TestStorageF05CapPriority`，恢复下载 104 B、上传 20 B、峰值 21 B/s |
| P1 | `daemon/store.go` · pruneFiles | 日压缩超限导致过期和配额清理停滞 | 保留无法压缩的来源，继续安全清理 | `16cc2f8`，超限后保留原分段并继续清理 |
| High | `daemon/store.go` · saveNext | 隔离坏档后遇到空间不足，重试仅恢复 10 B | 保留待重建时间边界，成功同步后才撤销 | `6559365`，`TestF07RebuildIdleRetry`，恢复 110 B、10 秒 |
| High | `daemon/store.go` · saveNext、writeShards | 分段上限设为 8 仍写出第 9 个文件，重启超限 | 发布前核算目录和暂存名额，允许原位替换，拒绝时不推进水位 | `6559365`，`TestF07LimitStageRestart` |
| P2 | `daemon/store.go` · load、pruneFiles | 保留边界跨过非均匀聚合帧，重启前 5000 B、重启后为零 | 统一运行期与冷启动的边界裁剪和来源选择 | `TestStorageF05Age`、`TestF07Spike` |
| 未分级 | `daemon/store.go` · readArchive | 未来版本先出现新增字段，解码错误可能被当成可隔离损坏 | 独立识别版本，保留未知新版原件并拒绝加载 | `TestF07Future`、`TestF07VersionLast` |
| 未分级 | `daemon/store.go` · pruneFiles | 配额淘汰后最早可恢复时间失真，空闲保存反复解码旧档 | 缓存首个有效帧，文件或边界变化时重新核验 | `TestStorageF05Earliest`、`TestF07Cache` |

## 迁移、恢复与损坏隔离

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| 未分级 | `daemon/runtime_migration.go` · seedUpgrade | 混合版本目录迁移后维护误删旧档，待恢复日志被忽略 | 完整复制到独立目录，先在副本回放日志，保留回滚原件 | `c13d306`，维护后保留 333 B、10 秒，重启未覆盖新增样本 |
| 未分级 | `daemon/runtime_migration.go` · legacyStamp、prepareMigration | 异常回执和同大小、同修改时间的替换未被识别 | 对照私有迁移凭证和内容摘要，拒绝异常发布 | `c13d306`，`runtime_migration_safety_test.go` |
| 未分级 | `daemon/runtime_storage.go` · installWithPolicy | 卷延迟挂载后回放恢复日志，跨恢复边界的实时样本丢失 | 只合并截止点和恢复末尾之后尚未入账的部分 | `f754558`、`191060f`，`TestDelayedJournalOverlapsLiveSample` |
| 未分级 | `daemon/runtime_migration.go` · setMigrationEmpty、advanceProof | 合法过期清空后重启被拒，凭证替换后目录同步失败也影响重试 | 持久化合法清空状态，重试目录同步，异常清空继续拒绝 | `da7861e`，`TestF08EmptyCycle` |
| 未分级 | `daemon/runtime_migration.go` · prepareMigration | 零长度旧分段阻止有效恢复日志回放 | 优先处理有效恢复日志，保留旧文件并提示异常 | `da7861e`、`TestF06R8JournalResidual` |
| High | `daemon/storage_dir.go` · compactDay、reconcileDay | 日档清理中断后残留部分分片，重启无法核实来源 | 保存来源边界，互补记录合并，精确重复只计一次，篡改则拒绝 | `e192b84`，`TestF08PartialCleanup`、`TestF08PartialTamper` |
| High | `daemon/storage_backup.go` · restoreReference、recoverRestore | 各文件可单独读取的冲突备份能进入替换流程 | 暂存期间跨文件核对并试加载，日志回放前再次验证 | `TestF08ConflictRestore`、`TestF08ConflictJournal`，拒绝后仍有 777 B |
| High | `daemon/runtime_migration.go` · prepareMigration | 旧凭证无法区分合法空目录和历史被删，缺少可验证的恢复路径 | 保持拒绝自动切换，提示选择已验证备份恢复 | `TestF08LegacyEmpty`，旧凭证恢复后连续两次启动均为 777 B |
| P1 | `daemon/store.go` · pruneFiles | 普通保存、追加、维护或配额淘汰删掉旧混合日档依赖的来源，重启失败 | 验证剩余集合，先删除并同步日档再清理依赖 | `57086c2`，`TestF09QuotaSyncFailure` |
| P1 | `daemon/store.go` · load、readLive | 单个坏档阻断纯新版、首次迁移和已迁移目录的冷启动 | 仅隔离活动目录中已确认的格式损坏，保留旧版原件 | `57086c2`，`TestF09ColdDamage`、`TestF09RejectUnknown` |
| P1 | `daemon/runtime_migration.go` · validateActive | 最后一份坏档隔离后，下一次启动将空目录判为误删 | 保存可核验的隔离状态，继续拒绝无凭证清空 | `831ce5d`，`TestF11Last`、`TestF11InitialLast` |
| P1 | `daemon/store.go` · saveNext、pruneFiles | 混合档损坏导致连续保存失败，已确认备份也无法恢复 | 写入前核对来源，无法独立验证的日档和依赖一起隔离，保留异常提示 | `831ce5d`、`c67837f`，`TestF11Live`、`TestF14Restore` |
| P2 | `daemon/store.go` · pruneFiles | 配额清理中断后两次启动分别读到 15 B 和 20 B | 清理前核对依赖和计量，保证重放结果一致 | `TestF11QuotaRestart`，两次均为 20 B、5 秒 |
| 未分级 | `daemon/runtime_migration.go` · validateActive、prepareMigration | 移动坏档后清单未提交，另一日也有损坏，连续重启无法保存或恢复 | 按日续做已验证隔离，分开处理其他日期的损坏和身份异常 | `c67837f`、`7221937`，`TestF14Crash`、`TestF17ConsecutiveDays` |
| 未分级 | `daemon/storage_codec.go` · archiveVersion，`daemon/store.go` · readArchive | 版本字段前先出现异常内容，旧版原件和待处理清单被移走 | 有界扫描传递可识别的旧版证据，保留严格解码错误 | `dab7f26`，`TestF18PendingVersion`、`TestF18DamageHints` |

## 告警与隐私

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| Critical | `daemon/main.go` · serve、107–132 | 旧入口仅启动采集，命令查询返回用法，样本未送达告警模块 | 接通运行时、管理网关、系统信号和样本分发 | `6742ce0`、`TestFullServiceSocketAndRestart` |
| High | `daemon/alert_notify.go` · alertHTTP | 通知目标接收握手后静默，250 毫秒超时后再等 350 毫秒连接仍在 | 拨号与握手共用截止时间，取消时关闭连接 | `TestAlertTLSLifetime` |
| High | `daemon/alerts.go` · restore | 更换渠道或同名规则指标后重启，旧快照向新渠道发出无对应触发的恢复通知 | 仅恢复规则和渠道身份一致的状态 | `7d5c6d3`，`TestAlertRestoreIdentity` |
| High | `web/host.js` · 24、73，`web/features/alerts.js` · mount | 阻塞状态读取后开启隐私模式，配置仍可见且可发送测试通知 | 隐私变更时同步卸载旧页面并撤销写入能力 | `e07f961` 复现，`a25add6` 修复 |
| Medium | `daemon/quality.go` · sample，`daemon/alerts.go` · event | 首次观察双栈私有地址即触发公网地址变化 | 首次只建基线，后续按接口地址变化提示 | `373cccd`，初始地址只写历史，变更才分发 |
| Medium | `daemon/alerts.go` · validateAlerts | 空设备目录下给全局 WAN 离线指标指定虚构设备，仍产生设备告警 | 按指标限制目标范围 | `TestAlertScope` |
| Medium | `daemon/alerts.go` · event | 同秒双栈或多出口地址变化被合并成一条历史 | 按独立事件去重，保留每次变化 | `TestAlertDistinctEvents` |
| Medium | `daemon/platform.go` · 287–305 | 填满 128 项通知队列后新增设备事件只入历史，未分发 | 增加有界有序积压队列，超限公开丢弃计数 | `6742ce0`、`TestEventDeliveryBurst`，仍有容量上限 |
| Medium | `daemon/alert_metrics.go` · alertStart | 圣保罗午夜跳时，日累计从前一天 23 时开始 | 定位当地日期首个有效秒 | `TestAlertCivilBoundary` |

## WAN、探测与测速

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `daemon/sampler.go` · interfaces，`daemon/quality.go` · sample | 一次恢复先按载波、再按缓存在线时长下降计为两次重拨，误触发告警 | 载波消失后清零旧在线时长，恢复只计一次 | `42b1449`，`TestTrafficB03Redial` 复验一次重拨、零活动告警 |
| High | `daemon/quality.go` · sample，`daemon/quality_probe.go` · analysis | 晚到一秒的样本抹掉刚测得的 100% 丢包，告警漏报 | 历史按采样时间记录，实时探测按运行时钟判断 | `51b289f`、`TestQualityProbeAlertOrder` |
| High | `daemon/quality_probe.go` · analysis | 晚到 1195 秒的离线样本重新发布过期信号，恰好一小时前的重拨也触发告警 | 统一按当前时间核对 300 秒有效期与左开右闭的一小时窗口 | `c8511f6`、`TestQualityDelayedAlertExpiry` |
| High | `daemon/api.go` · 191，`web/features/quality.js` · mount | 另一会话更改测速地址后，旧页面点击测速向新地址发送四次请求 | 页面提交读取时版本，网关在写入前拒绝旧版本，保留草稿 | `53739d2`、`TestRevisionBindsMaskedSavesAndConfirmations` |
| Medium | `daemon/quality.go` · addRedial，`daemon/quality_probe.go` · analysis | 四出口共 200 次重拨只剩 172 次，当前 WAN 未知还会抹掉已确认计数 | 独立维护和持久化小时计数，未知期间按时间正常过期 | `TestQualityRedialSnapshot`、`TestQualityRedialAlertAcrossUnknown` |
| Medium | `daemon/quality.go` · sample | VLAN 短暂消失后确认离线，既漏发转换事件，又可能有离线时长却无断网次数 | 同名接口保留 60 秒明确状态，仅用于转换，未知时段不补覆盖 | `52cfb98`、`1dc9b51`，1、5、15 秒单双出口共六组均只重拨一次 |
| 未分级 | `daemon/quality.go` · sample | 移除唯一在线出口或整体替换出口时误记断网 | 用持续存在的出口核实真实断线，保留当前离线状态和时长 | `ab1f3f5`、`TestQualityOutletSelection` |
| Medium | `daemon/quality.go` · sample、restore | 仅有首次地址记录时重启并回拨时钟，未来基线触发虚假变化 | 独立清理未来地址记录，重新建立基线 | `TestQualityFutureBaseline` |
| Medium | `daemon/quality_speed.go` · qualityTransfer | 下载仅 1 B 仍计为成功并进入速率趋势 | 下载不足 64 KiB 保留实际载荷，速率留空并标记未完成 | `TestQualityShortDownload` |
| Low | `daemon/quality.go` · restore | 异常快照上传仅 1 B 仍带成功速率 | 上传未达完整 4 MiB 时清除速率和成功标志 | `TestQualitySpeedRestoreConsistency` |
| Medium | `web/features/quality.js` · mount | 自定义区间没有轮询，手动测速结束后按钮持续禁用 | 测速单独有界轮询，完成或页面销毁后停止 | `46f70df`，自定义区间浏览器回归 |
| Medium | `web/features/quality.js` · mount | 摘要与编辑版本不一致时仍可操作，首次读取乱序也会留下旧表单 | 冲突后锁定保存及测速，保留草稿并提供重读入口 | `1dc9b51`，四种浏览器版本冲突场景 |
| Medium | `daemon/quality_archive.go` · archiveRound、qualityArchive | 目标恢复后重查原故障区间，实时结果取代历史诊断 | 有界保留目标观测及故障恢复记录，独立查询历史 | `TestQualityArchive`、`TestQualityArchiveRetention` |
| Medium | `daemon/quality_archive.go` · qualityArchive | 相邻桶各一个成功样本，改变查询起点后同一桶抖动从 100 毫秒变为空 | 仅在同一桶内配对，单样本不计算抖动 | `TestQualityJitterBucketBoundary` |
| Medium | `daemon/quality.go` · read | 持锁时查询超过 10 毫秒期限，120 毫秒后仍排队 | 等待模块锁时响应上下文取消 | `TestQualitySummaryCancelWhileLocked` |
| Low | `web/features/quality.js` · 诊断证据渲染 | 名为 telemetry 的 DNS 目标误显示为 WAN 接口 | 仅对完整 WAN 遥测证据特殊处理 | `46f70df`，同名目标页面回归 |
| 未分级 | `tests/router-quality.py` · 构建入口，`tests/router-quality.go` · 测速检查 | 固定旧提交导致无版本库时构建失败，额外请求和错误历史归属可漏检 | 构建当前源码，验证版本拒绝、测速前零请求、事件和每桶归属 | `9956789`、`130e202`，17 个宿主负例和 30 个历史桶 |

## 设备计量与服务诊断

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| 未分级 | `daemon/store.go` · load，`daemon/device_presence.go` · seed | 目录溢出后固定区间设备数由 513 降至 512，仅有发现记录的设备重启后无法查询 | 持久化物理设备首次证据，保留更早的有效计数 | `b957acf`、`TestF10Stable`、`TestF10SeenThenCount` |
| Medium | `daemon/traffic.go` · readTraffic | 发现前诊断多计下载 500 B、上传 50 B，归档重载后分桶仍与设备图不符 | 按物理成员首次计数切割当前与历史，独立保留总覆盖 | `5bae28a`、`TestTrafficPhysicalRollupReload`、`TestTrafficPhysicalMembers` |
| Medium | `daemon/netdev.go` · UnmarshalJSON，`daemon/sampler.go` · selectNetworks | 接口响应缺少 up 或为空时被当作明确离线 | 保持未知并清空不可信在线时长 | `42b1449`，`TestTrafficB03Missing` 复验 |
| Medium | `daemon/traffic.go` · readTraffic，`web/features/diagnostics.js` · 状态区 | 采样间隔为 1 或 15 秒时过期判断与系统页不同，旧状态仍显示已连接和规则已加载 | 共用采样有效期，过期后不再显示为当前状态 | `6926082`、`f8ca076`，`TestTrafficB03Stale`、临时用例 `TestR12Stale` |
| Medium | `daemon/sampler.go` · offloadFlags，`daemon/traffic.go` · readTraffic | true、yes 被判为关闭，未采样时也显示已关闭 | 解析有效布尔值，缺测、过期和非法配置均显示未知 | `6926082`、`0cc193c`，初始、过期、有效关闭分别复验 |
| Medium | `daemon/netdev.go` · 原 400–439 行 | 规则安装失败后修改内容，同一接口代次仍等待近 30 秒 | 规则或接口代次改变立即重试，相同失败继续退避 | `42b1449`，`TestTrafficB03Retry` 复验 |
| Medium | `daemon/traffic_services.go` · discover | 停用规则占满服务名额，单个停用项的数组字段还能阻断全部发现 | 先判断启用状态，再逐项校验并分配名额 | `0cc193c`、`f8ca076`，32 和 64 条停用项及异常字段 |
| Medium | `daemon/traffic.go` · readTraffic | 仅外网或回流更新时合并行仍用旧服务名 | 采用最新有效名称，同刻优先外网，计量独立 | `0cc193c`，两个更新方向均复验 |
| Low | `web/features/diagnostics.js` · coverage | 一天覆盖 86399 秒和 1 秒分别显示为满覆盖和零覆盖 | 对部分覆盖使用上下界提示 | `6926082`，分别显示大于 99.9% 和小于 0.1% |
| Low | `daemon/traffic_services.go` · discover、redirectProtocols | 长名称随 512 个重复协议反复清洗 | 名称只校验一次，复用解析结果 | `42b1449`，`TestTrafficB03DiscoverRepeated` |

## 分析、导出与可访问性

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | `daemon/analytics.go` · analyticsRead，`daemon/system.go` · 13 行 | 精简系统缺时区库，原构建依赖中无时区数据，按地区查询会失败 | 在守护程序嵌入时区数据库 | `dab7f26` 已导入 `time/tzdata`，仅核对构建依赖 |
| High | `daemon/analytics.go` · analyticsRows，`web/features/analytics.js` · download | 仅有 WAN 的五秒区间带出 1024 个区间外设备身份，导出还包含实时值 | 按生命周期和覆盖筛选对象，历史导出移除实时速率 | `2d96925`、`TestAnalyticsIdentityScope`，仅 WAN 场景返回零个身份 |
| Medium | `daemon/analytics.go` · analyticsBill | 午夜跳时导致账单日提前一小时生效 | 以账单日当地首个有效时刻为界 | `2d96925`，圣保罗午夜跳时用例 |
| Medium | `web/features/analytics.js` · mount、label | 同一设备在匿名排行和曲线中编号不同 | 按设备键共享匿名编号，刷新时保留 | `dab7f26` 中排行与图例共用标签映射 |
| Medium | `web/features/analytics.js` · 652–673、799–803 | 切换区间并延迟响应，加载时仍能下载上期报告 | 加载时禁用导出，下载前复核当前历史状态 | `1f071ba`、`513afe1` |
| Medium | `daemon/analytics.go` · analyticsRead | 5 秒 WAN 帧后追加无关接口的 900 秒帧，WAN 曲线粒度变为 900 秒 | 只按 WAN 和所选对象确定摘要与曲线粒度 | `TestAnalyticsResolutionScope` |
| Medium | `web/features/analytics.js` · 446 行 | 夏令时或短月平移后时长不同，直接比较合计会误导 | 时长不同或覆盖不足时提示不可直接比较 | `fbbaaff`，日历比较页面回归 |
| Medium | `tests/platform-contrast.mjs` · luminance、inspect | 将透明度作为第四个亮度分量，八组布局的 1144 个色条全部误报 | 先把背景合成三通道，再校验有限值并计算亮度 | `82e2baf`，原用例最低对比度 5.84∶1，零误报 |
| Low | `tests/platform-contrast.mjs` · keyboard，`web/features/analytics.css` · .an-gap | Home 定位缺测格时命中格内短线，八组均误报焦点遮挡 | 让装饰短线不参与命中，保留遮挡检查 | `82e2baf`，320 和 1440 像素明暗共 40 次操作无遮挡 |
