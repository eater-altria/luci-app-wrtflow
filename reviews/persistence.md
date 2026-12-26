# 持久化与计量审查

## 历史写入与资源限制

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| P1 | `daemon/history.go` · checkpoint、protected | 降采样后追加保存丢字节和峰值。首次写入失败后再加 10 B，重启只剩 10 B | 保护已写入边界，失败或取消时释放待写边界，保留原峰值 | `TestReviewPrefix`、`TestReviewPeak`、`TestRecheckFailedSave` 复验通过，失败重试保留 20 B、10 秒 |
| P1 | `daemon/store.go` · encodeSegment、saveShards | 小时档交替出现不同接口，121680 个值不能合并，实际编码未超限却卡住后续保存 | 按真实编码大小判断，超限再拆成五分钟分片 | `86f9950`，`TestRecheckUnmergeable` 通过 |
| P1 | `daemon/store.go` · write、confirmRename | 文件替换成功但目录同步失败，追加样本重试报区间重叠 | 核对已替换文件摘要，补做同步后再推进保存位置 | `3a94714`，`TestRecheckSyncRetry` 通过 |
| P1 | `daemon/store.go` · saveNext、writeShards | 分片部分提交后同步失败，继续采样再试，2410 B 仅恢复 1815 B，也可多计 | 保留未完成分片的原始快照，先重放再写新增样本 | `e69259c`，`TestF03AutoShardRetry` 恢复 2410 B、605 秒 |
| P1 | `daemon/storage_dir.go` · compactDay | 日档改名后同步失败，再维护直接删除来源 | 删除小时档和分片前，重新确认日档已持久化 | `7c85271`，`TestF03DailySync` 通过 |
| P1 | `daemon/store.go` · load、saveNext | 时钟回拨到已写小时内，非重叠新记录丢失或被分片阻塞 | 按时间合并不重叠区间，拒绝真实冲突 | `ee80227`，`TestF03Rewind` 通过，交错加载保留 175 B、25 秒 |
| P1 | `daemon/store.go` · recoveryIndex、load | 跨档实体超过 1024 个，重启后设备有覆盖却计为零，WAN 峰值消失 | 优先保留可核实的实体和独立峰值，无法完整恢复时取消相应覆盖 | `TestStorageF05Cap` 复验保留下载 104 B、上传 20 B，WAN 峰值 21 B/s |
| P1 | `daemon/store.go` · pruneFiles | 密集日档或跨小时实体超限使日压缩失败，过期和配额清理一起停止 | 保留来源，延后该日压缩，继续执行清理 | `16cc2f8`，`TestStorageF05Cap` 在 1 MiB 配额下通过 |
| P1 | `daemon/storage_dir.go` · reserveEntry | 在线分段已满时仍发布新文件并推进保存位置，维护与重启均失败 | 发布前预留目录项和分段名额，允许安全替换已有分段 | `6559365`，`TestF07Limit`、`TestF07LimitStageRestart` 缩限复验通过 |
| P2 | `daemon/history.go` · protected、reduce | 极低预算下跨整点或午夜聚合，边界前 45 B 被分成 2557 B | 保留未提交的整点及分片边界，按原样本分账 | `TestRecheckBoundary`、`TestF03ShardBoundary` 通过 |
| P2 | `daemon/history.go` · trim，`daemon/store.go` · load | 一天保留期内首个样本突发，重启后半分钟的 5000 B 变成零 | 裁剪保留原始分母，统一运行和加载时的边界计算 | `TestF07Trim`、`TestF07Spike` 两侧均为 5000 B、30 秒 |
| P2 | `daemon/history.go` · queryContext | 月级历史查询返回的步长小于数据分辨率 | 按自然月分桶，查询步长不得小于实际分辨率 | `eed1090`，`TestReviewMonthly` 通过 |
| P2 | `daemon/store.go` · enforceQuota、sameObservation | 无新增样本仍反复读取最早归档，单次空闲保存耗时升至 4.849 ms | 缓存带文件身份的首条记录，来源或裁剪边界变化时重查 | `6559365`，`e192b84` 同负载复测为 0.0864 ms |
| P2 | `daemon/storage_dir.go` · scanStorage、cleanPending | 目录全量枚举占用随文件数增长，中断备份遗留临时文件 | 分批扫描并限制总量，仅清理可确认的临时项 | `TestStorageF05BoundedScan`、`TestRecheckPower` 通过 |
| P2 | `daemon/runtime_storage.go` · read、refresh | 配额淘汰后仍将内存最早时间当作磁盘可恢复时间 | 分别报告磁盘和内存起点 | `0a464de`，磁盘状态与冷启动均为 255 天前 |

## 迁移、混合归档与损坏恢复

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| P1 | `daemon/runtime_migration.go` · inspectMigration | 混放 v1 和 v2 时漏判旧档，维护删除回滚原件 | 检查完整来源，在独立活动副本维护 | `c13d306`，`TestR4Mixed`、`TestR4MixedTotals` 通过 |
| P1 | `daemon/runtime_migration.go` · prepareMigration、seedUpgrade | 自动迁移跳过有效恢复日志，或被无关零长度旧档阻断 | 优先验证恢复事务，按日志建立副本，保留原件 | `TestR4Journal`、`TestF06R8JournalResidual` 通过 |
| P1 | `daemon/runtime_migration.go` · readMigrationProof、prepareMigration | 来源摘要非法、字节数为负的回执仍能把服务切入空历史 | 校验回执字段、私有凭证和活动目录身份，异常时拒绝切换 | `c13d306`，`TestR4Receipt`、`TestMigrationRejectsUntrustedState` 通过 |
| P1 | `daemon/runtime_migration.go` · setMigrationEmpty | 过期淘汰或恢复空备份后，合法空目录导致重启和保存失败 | 用凭证代次标识合法清空，重新写入即撤销空目录许可 | `da7861e`，`TestF06R8Expired`、`TestF08EmptyCycle` 复验通过 |
| P1 | `daemon/storage_dir.go` · reconcileDay | 日档与小时档覆盖互补，迁移只剩 111 B、5 秒 | 合并互补来源，完整重叠只计一次 | `TestF06R8MixedDay` 重启恢复 333 B、10 秒 |
| P1 | `daemon/storage_order.go` · archiveOrder.add | 小时档与分片同时间不同计数或部分重叠，迁移未拒绝，维护才失败 | 按时间合并来源，完全相同才去重，冲突在发布前拒绝 | `e192b84`，`TestF08Interleave` 覆盖互补、重复及三方冲突 |
| P1 | `daemon/storage_dir.go` · compactDay、reconcileDay | 新日档合并不同来源，清理一份后中断，剩余来源无法完整核对，重启失败 | 压缩时保留来源切换边界，使任意清理进度均可验证 | `TestF08PartialCleanup` 复验保留 30 B、10 秒 |
| P1 | `daemon/store.go` · discard | 保留期落在旧混合日档内部，提前删除首片，普通保存成功后无法重启 | 日档仍在时保留整个边界日的验证来源，淘汰日档先同步目录 | `57086c2`，`TestR12Expiry`、`TestR12RoutineExpiry`、`TestF09Expiry` 通过 |
| P1 | `daemon/storage_backup.go` · restoreReference、install | 冲突备份已替换活动分段才报错，再启动不可用 | 在发布恢复日志和替换文件前完整验证暂存来源 | `e192b84`，`TestF08ConflictRestore` 保留原 777 B，冲突日志也被拒绝 |
| P1 | `daemon/store.go` · readLive，`daemon/runtime_migration.go` · validateActive | 单个小时档损坏阻断运行中保存或冷启动，健康小时也无法查询 | 重复确认格式损坏后隔离，保留健康来源并继续保存 | `TestStorageF05Damage`、`TestR12ColdDamage` 通过，健康小时保留 20 B |
| P1 | `daemon/store.go` · write、completeRepair | 损坏隔离后首次重建遇到空间或配额错误，重试只剩新增 10 B，原峰值丢失 | 保留重建任务至成功提交，空闲保存也可重试 | `6559365`，`TestF07Rebuild`、`TestF07RebuildIdleRetry` 恢复 110 B、峰值 20 B/s |
| P1 | `daemon/runtime_migration_isolation.go` · beginIsolation、resumeIsolation | 唯一迁移分段隔离后尚未采集即重启，凭证拒绝空目录并阻断保存 | 先记录移动意图，核对两侧身份和摘要并同步，再批准空目录 | `831ce5d`，`TestRFLast`、`TestF11IsolationRecovery` 通过 |
| P1 | `daemon/storage_order.go` · liveOverlaps | 运行中混合日档的独立小时档损坏，严格预检连续失败，新增时段丢失 | 在线预检隔离损坏档后重新枚举并严格核对剩余来源 | `831ce5d`，`TestRFLive` 两次保存成功，重启保留新增样本 |
| P2 | `daemon/store.go` · load | 日档删除后目录同步中断，过期分片参与聚合，两次冷启动分别得到 15 B 和 20 B | 只用过期来源核对冲突，避免计入剩余分片分母 | `831ce5d`，`TestRFQuotaRestart` 两次均为 20 B、5 秒 |
| P1 | `daemon/storage_conflict.go` · isolateConflict、resumeConflict | 日档跨两个分片，一片损坏后另一片无法独立核对，新增保存和可信恢复均被阻断 | 仅在损坏来源唯一且缺口可证时整日隔离，保全原始字节，允许其他时段继续写入 | `c67837f`，`TestExtra20Partial` 通过，可信恢复后为 30 B、10 秒 |
| P1 | `daemon/runtime_migration.go` · prepareMigration | 纯 v2 隔离中断后另一日也有坏档，连续重启、保存和可信恢复全部失败 | 按日验证待处理来源，其他日的可确认损坏分别处理 | `7221937`，`TestR21FInterrupted` 三个中断位置通过，健康日保留 101 B |
| P2 | `daemon/storage_codec.go` · archiveVersion，`daemon/store.go` · readArchive | 损坏字段先于版本字段，未来版本被隔离，或可识别 v1 原件被移走并消耗待处理清单 | 受限扫描顶层版本，保留旧版提示，拒绝未来版本，损坏行不得入账 | `TestF07Future` 通过，在 `dab7f26` 上用 `TestIndependent18` 复验，v1 和 v3 两次重启保留原件与清单，v2 恢复 780 B 下行、120 B 上行 |
| P2 | `daemon/runtime_migration.go` · legacyStamp | 原地更改旧分段但保持大小和修改时间，回滚来源变化未被发现 | 按内容摘要核对原始来源 | `TestR4Change` 通过 |
| P2 | `daemon/runtime_migration.go` · migrationDir、cleanupUpgrade | 迁移未充分校验目录所有权和权限，中断复制后遗留目录 | 校验可信目录，只回收与未完成迁移匹配的副本 | `TestMigrationRejectsUntrustedState`、`TestMigrationAbandonedCopies` 通过 |
| P2 | `daemon/runtime_migration.go` · prepareMigration，`MIGRATION.md` 第 6 节 | 旧凭证无法证明空目录成因，合法清空后升级受阻且恢复指引缺失 | 保持保护性停机，明确诊断并从核验过的独立备份离线恢复 | `TestF08LegacyEmpty`、`d091033`，离线恢复两次启动均为 777 B，仍需人工核验 |

## 备份、调度与进程状态

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| P1 | `daemon/runtime_storage.go` · enqueue、installWithPolicy | 恢复入队后新增一帧，执行恢复时该帧消失 | 入队即固定边界，保护并合入提交后的样本 | `e9de6ff`，`TestA03RestoreQueue` 通过 |
| P1 | `daemon/runtime_storage.go` · load、execute | 中断恢复回放后，磁盘截止第 5 秒，内存却把已回退的第 10 秒数据合回 | 记录被中断任务的边界，重载时剔除回退区间 | `TestA03JournalTail` 通过 |
| P1 | `daemon/runtime_storage.go` · load、installWithPolicy | 延迟挂载后发现恢复日志，等待期间样本丢失，跨边界帧也被整帧跳过 | 区分冷启动和本进程回放，按累计整数差保留未覆盖尾段及对应时长 | `f754558`、`191060f`，重启保留 991 B、13 秒覆盖 |
| P1 | `daemon/runtime_storage.go` · installWithPolicy | 合入延迟采样时实体已满，整帧连同 WAN 一起丢失 | 仅过滤无法纳入的列，同步调整峰值并保留 WAN | `TestA03InstallFull` 通过 |
| P1 | `daemon/runtime_storage.go` · perform、run | 历史盘不可用时模块状态和事件也停止落盘，校时异常退出时还可能沿用成功状态 | 独立保存模块状态，分别记录历史与状态结果，更新最终任务回执 | `TestA03StateShutdown`、`TestA03ShutdownLastOp` 通过 |
| P1 | `daemon/runtime_storage.go` · execute、save | 任务排队后将保留期改为 2 天，旧策略执行后内存仍用 3650 天，容量也回退 | 仅固定任务目标，执行和安装时采用当前策略 | `TestA03QueuedPolicy` 通过 |
| P1 | `daemon/runtime_storage.go` · backupRef、confirm，`daemon/storage_backup.go` · restoreReference | 同名备份原地改写且长度和时间不变，旧确认仍能恢复或删除新内容 | 引用绑定路径、文件身份及内容摘要，恢复时复核副本 | `cc88d01`，原地替换及目录替换后的恢复、删除均被拒绝 |
| P1 | `daemon/runtime_storage.go` · bindDestination、checkSource | 手动和定时交替后替换目录，读取已拒绝，写入仍进入替换目录 | 分别固定两类目录身份，统一读写检查，目录消失报告清单异常 | `84c7a14`，`TestExternalBackupSwap`、`TestExternalBackupGone` 通过 |
| P1 | `daemon/runtime_storage.go` · reserveChild，`daemon/storage_backup.go` · writeBackup | 满目录首次创建定时子目录使扫描超限，同目录手动备份也会占掉最后写入名额 | 创建前检查受管父目录，为在线原子替换预留一项，外部目录可用最后一项 | `65d373f`，缩限至 14 项，移除一个填充文件后保存并重启查得 1100 B |
| P2 | `daemon/storage_backup.go` · restoreReference、install | 手动备份可越过目录项上限，恢复扩容也需同时容纳日志、暂存和回退文件 | 发布前核算全部临时项与新增分段，空间不足保留原数据 | `c518f15`，`TestR13Restore` 剩 4 项拒绝、5 项成功，`TestR13Replay` 通过 |
| P2 | `daemon/runtime_storage.go` · backupHealth、refresh、perform | 定时备份失败后普通保存或排队期间改配额会清掉故障，重试由 1 小时推迟到 24 小时 | 按目标独立保存失败状态与退避时间，成功恢复后再清除 | `0a464de`、`84c7a14`，`TestA03BackupRetry`、`TestExternalBackupPending` 通过 |
| P2 | `daemon/runtime_storage.go` · listBackups、rotate | 超过 16384 个无关历史项也会阻断备份清单和轮换 | 单独统计匹配的备份文件，轮换只扫描定时目录 | `a80e148`，源码已核对 |
| P2 | `daemon/storage_dir.go` · checkMount，`package/root/etc/init.d/wrtflow` · start_service | 冷启动缺少嵌套挂载时误认父卷，启动脚本又未传预期挂载点 | 校验实际覆盖目标的最深挂载，显式传递配置，运行中拒绝换卷 | `9a90673`，`TestRecheckColdMount` 通过，启动参数已静态核对 |
| P2 | `daemon/api.go` · events | 进程重启复用事件序号，携带旧游标的客户端漏掉启动事件 | 重启后识别过期游标，返回重置标志或新事件 | `TestA03EventRestart` 通过 |

## 计量与对账

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| P1 | `daemon/sampler.go` · recordTraffic | 实体已满时旧查询仍显示部分终端流量，诊断显示无覆盖，过滤还改写原始样本 | 独立分配过滤结果，终端与分族统一标记缺测，保留独立 WAN | `TestReviewBEntity` 在 `f761a3e` 复验通过 |
| P1 | `daemon/netdev.go` · Meter.sample | 同一计数器从 100 回退到 7，仍计入 7 B | 异常回退中断覆盖并重建基线 | `TestReviewBEdge/reset` 复验通过 |
| P1 | `daemon/netdev.go` · Meter.sample | 首次快照集合已满，恢复后立即从不完整基线计算增量 | 先检查容量并清除基线，下一份完整快照仅作起点 | `TestReviewBEdge/fullStart` 复验通过 |
| P1 | `daemon/traffic_counter.go` · wanAncestors，`daemon/sampler.go` · interfaces | VLAN 与底层接口同时入选，同批 100 B 汇总成 200 B | 识别上下层和网桥关系，排除重复路径 | `b8577b2`，`TestReviewBStack` 模拟拓扑复验通过 |
| P1 | `daemon/sampler.go` · selectNetworks、interfaces | 排除底层接口后独立 WAN 和原始接口历史也被移除 | 分开维护接口原始计数、WAN 汇总和终端筛选 | `TestReviewBExcluded` 复验通过 |
| P1 | `daemon/sampler.go` · clients，`daemon/traffic_services.go` · prefixBudget | 部分 LAN 缺前缀或双栈前缀超限，缺规则仍宣称完整覆盖 | 逐网络检查能力，缺少必要地址族时中断相应汇总 | `TestReviewBNoPrefix` 复验通过，`b9d7b4e` 增加 `TestB02LANFamily` |
| P1 | `daemon/sampler.go` · edgePeers，`daemon/netdev.go` · edgeRules | 排除访客接口后丢失本地对端规则，跨 LAN 互访可能进入互联网计数 | 保留已知本地前缀的双向排除规则，独立筛选参与采集的接口 | `b9d7b4e`，`TestB02EdgeScope` 已核对规则断言 |
| P1 | `daemon/sampler.go` · interfaces | 双 WAN 中一路无法识别，另一路 100 B 仍作为完整汇总参与对账 | 区分已知离线和未知，缺失时仅保留原始接口计数 | `b9d7b4e`，`TestB02PartialWAN`、`TestTrafficKnownOfflineWAN` 已核对 |
| P2 | `daemon/netdev.go` · nftOwner.clear | 读取自有表超时后清空所有权信息，无法重试删除 | 仅在确认删除、表不存在或所有权变化后清除记录 | `TestReviewBClear` 复验通过 |
| P2 | `daemon/traffic_counter.go` · nftDelta | 采样设为 15 秒，实际 15.001 秒时采样时钟接受而计数器拒绝 | 统一调度容差，按实际时长校验计数 | `5b57b59`，`TestA03Interval` 通过 |
| P2 | `daemon/traffic.go` · validate | 两次无版本修改互相覆盖，版本零绕过并发检查 | 实际修改要求版本递增，保留旧配置加载和幂等重验 | `b9d7b4e`，`TestB02RevisionZero` 已核对 |
| P2 | `daemon/sampler.go` · excludedEndpoint | 反向代理后端已被网段排除，诊断仍列为生效 | 生成规则和展示前统一排除条件，记录忽略数量 | `b9d7b4e`，`TestB02EdgeScope` 已核对 |
| P2 | `daemon/traffic_services.go` · discover | 前 64 条转发规则指向同一服务，第 65 条有效服务被截断 | 按协议、端点及端口去重后限制唯一候选数 | `b9d7b4e`，`TestB02Auto` 断言保留两个服务 |
| P2 | `daemon/traffic.go` · validateTrafficLAN | 未选中的网络可保存附加网段，实际不生成规则 | 校验显式 LAN 与实际默认 LAN 的成员关系 | `TestB02ConfigIgnored`、`TestTrafficDefaultLANRestart` 已核对 |
| P2 | `web/panels.js` · interfaces | 新增服务和分族统计进入旧网卡列表 | 只保留接口键，排除设备行 | `f761a3e` 复验通过 |

## 配置反馈与质量测试

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| P2 | `web/features/config-feedback.js` · saveConfig | 目录同步失败时配置已生效，诊断、告警、质量及集成编辑器仍报保存失败 | 显示持久化未确认，重读当前配置和版本，不自动重写 | 诊断页深浅色均曾复现，`9cfd05d` 已接入四个编辑器，本轮仅核对源码 |
| P2 | `tests/router-quality.go` · checkIdle、checkSpeedEvents | 未授权 HEAD、返回错误的 GET 及失败测速事件都能通过零载荷断言 | 在处理请求前计数，并校验全部测速终态 | `130e202` 已加入请求和异常终态反例 |
| P3 | `tests/router-quality.go` · ProbeHistory、ProbeEvents 校验段 | 删除历史桶和事件时间，仅保留汇总仍能通过 | 按各轮时间检查桶起止、事件顺序和故障恢复时点 | `130e202` 已加入缺失时间、错序和越界反例 |
