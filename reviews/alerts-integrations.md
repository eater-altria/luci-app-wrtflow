# 告警与集成审查

## 运行入口与网络质量

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| Critical | daemon/main.go · newService、serve | 生产入口仍用旧查询协议，向服务请求质量摘要被判为时间无效，后台模块未启动 | 启动时恢复配置和历史，接通采样、双套接字和后台任务 | 6742ce0，临时套接字读写及服务重建通过 |
| High | daemon/quality.go · sample、daemon/sampler.go · selectNetworks | WAN 已离线，采集器缺少可计量接口，断网统计和告警同时消失 | 单独传递已确认的接口状态，恢复后清除告警 | TestQualitySamplerAlerts，离线 10 秒后重拨一次 |
| High | web/features/quality.js · mount | 开启隐私模式后探测域名仍可见，仍能发起测速 | 切换时立即撤下配置并阻止写入 | 373cccd，320px 外壳联测无测速请求 |
| High | daemon/quality.go · qualityValidateTargets | 保留掩码目标并新增或更换代理，旧地址可经新路径访问 | 路径改变时要求重填目标 | TestQualityPathCheck，网关拒绝复用掩码 |
| High | daemon/quality.go · newQuality.Apply | 仅改测速周期即清空正常探测，长间隔下可漏报一小时 | 分开管理测速和探测的配置变更 | TestQualityConfigurationIsolation，原失败率仍为 100% |
| High | daemon/quality_probe.go · publish | 探测失败后补到早一秒的采样，丢包率消失，90% 规则漏报 | 按探测时间保留最新结果 | 51b289f，TestQualityProbeAlertOrder |
| High | daemon/quality.go · sample、daemon/quality_probe.go · 实时窗口 | 晚到 1195 秒的离线帧误触告警。晚到一秒还会把恰好满一小时的重拨算入窗口 | 以运行时钟判定新鲜度，重拨窗口排除左端点 | TestQualityRuntimeWindow、TestQualityDelayedAlertExpiry |
| High | web/features/quality.js · 测速按钮、daemon/api.go · 管理写入 | 会话换目标后旧页仍向新地址发出四次请求，收到新摘要也未锁定 | 测速绑定原表单版本，摘要冲突时保留草稿并锁定保存和测速 | 53739d2、1dc9b51，双会话复测两端请求均为零 |
| Medium | daemon/quality.go · sample、addRedial | 四出口 200 次重拨仅剩 172 次，短暂未知又使累计信号消失 | 独立保存一小时计数，未知期间保留有效证据 | TestQualityRedialRetention、TestQualityRedialAlertAcrossUnknown |
| Medium | daemon/quality.go · sample | 在线经短暂未知转离线漏记断网，移除唯一在线出口又误记断网 | 仅比较连续可确认的同一出口，未知时段不补覆盖 | 1dc9b51、ab1f3f5，替换出口计零次，真实断线计一次 |
| Medium | daemon/quality.go · sample、restore | 25 字符合法接口被忽略，首次观测或重启回拨后误报地址变化 | 共用网络名校验，首次只建基线，剔除未来记录 | 373cccd、TestQualityFutureBaseline |
| Medium | daemon/quality.go · sample、read | 时钟回拨后拒收后续样本，午夜跳时地区合法区间被拒 | 重建时间基线，使用当地首个有效时刻 | TestQualityRollback、TestQualityDSTBoundary |
| Medium | daemon/quality_probe.go · qualityAnswers | 有效答案后附加记录截断仍算成功 | 检查各声明分区和记录边界 | TestQualityExtraDNS |
| Medium | daemon/quality_speed.go · startSpeed | 测速中重启可绕过 300 秒冷却，禁用后旧请求仍写入失败记录 | 持久化启动时间，取消后按配置代次丢弃旧结果 | TestQualitySpeedCooldown、373cccd |
| Medium | daemon/quality_speed.go · qualityTransfer、daemon/quality.go · restore | 下载仅一字节仍算成功，恢复时也接受极短上传 | 成功要求至少 64 KiB 下载和完整 4 MiB 上传，恢复时复查 | TestQualityShortDownload、TestQualitySpeedRestoreConsistency |
| Medium | web/features/quality.js · 手动测速刷新 | 自定义区间测速已结束，310 秒后按钮仍禁用 | 测速期间独立限时查询进度 | 46f70df，离线页面恢复可操作 |
| Medium | daemon/quality_archive.go · 分桶、daemon/quality.go · read | 固定历史区间的故障随目标恢复消失，单样本桶还会借用上桶计算抖动 | 留存有界故障证据，仅在同桶连续成功时计算抖动 | TestQualityArchive、TestQualityJitterBucketBoundary |
| Medium | daemon/quality.go · summary | 10 毫秒期限的查询等锁 120 毫秒仍未退出 | 使用可取消的 queryLock | TestQualitySummaryCancelWhileLocked |
| Low | web/features/quality.js · 故障证据 | 名为 telemetry 的 DNS 目标被标为接口状态 | 按证据类型区分目标与接口 | 46f70df，原目标标识复测通过 |

## 告警与通知

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| P1 | daemon/alert_metrics.go · value | 两小时流量从 400 增至 460，恰好 15% 却漏报 | 按覆盖时长加权后计算差值，保护等值边界 | TestAlertReviewDeviation，3240 秒覆盖命中 |
| P1 | daemon/alerts.go · 531–546 行、daemon/alert_notify.go · 投递确认 | 64 项队列已满，触发丢失却发送恢复。无渠道也消耗冷却 | 记录丢弃，成功入队才计冷却，按接收端确认触发后再恢复 | TestAlertReviewOverflowRecovery、TestAlertReviewCooldown、TestAlertConfirmedRecovery |
| P1 | daemon/alerts.go · apply、daemon/alert_notify.go · 发送上下文 | 禁用渠道后旧请求继续，原样保存又会静默丢掉已排队通知 | 等价配置保留队列，变更时取消旧请求和重试、统计丢弃 | 528d138、TestAlertReviewDisable、TestAlertReviewQueue |
| P1 | web/features/alerts.js · refresh | 展开邮件设置后切换隐私模式，地址和保存按钮仍可见 | 权限变更立即撤下表单，不等待读取完成 | 44c836f，阻塞状态读取时外壳撤权回归通过 |
| High | daemon/alerts.go · apply、事件接收、daemon/alert_metrics.go · evaluateObservation | 更换渠道或脱敏开关后，未分派事件和待评估历史仍将旧设备标识发给新接收端 | 建立事件序号边界，清空待评估观测，提交前核验配置代次 | TestAlertDeliveryBoundary、TestAlertScheduledDeliveryBoundary，回环误投降至零 |
| High | daemon/alert_notify.go · 357 行分批 | 32 条长名称同批触发仅发出 28 条，遗漏项仍可恢复 | 达到 3600 字节时分批，逐渠道跟踪实际送达 | TestAlertCompleteBatch，健康端收到 32 条触发和 32 条恢复 |
| High | web/features/alerts.js · changed、daemon/api.go · 管理写入 | 同一规则改名换条件后，旧页仍能确认、静默或向新渠道测试 | 保存和动作绑定原表单版本，状态或历史版本冲突时锁定并保留草稿 | be7be72、TestAlertEditorRevision，双标签旧请求被拒 |
| High | daemon/alert_metrics.go · aggregateWindow | 预算压力下保护帧漏计，1000 字节只读到 60 字节 | 遍历含保护帧的全部层级 | 1471584、TestAlertProtectedFrames，保存失败、重试与冷启动均为 10 秒覆盖 |
| Medium | daemon/alert_metrics.go · duplicate、value | 重放同一样本或原样保存后五秒内重评即可凑足两次，未来样本也参与速率判定 | 按样本和历史评估周期去重，拒绝未来样本 | TestAlertReviewDuplicate、TestAlertReviewSlow、TestAlertReviewFuture |
| Medium | daemon/alert_metrics.go · evaluateObservation、step | 工作线程晚一秒吞掉下一周期，晚一帧又会用新速率和信号解释旧历史 | 统一计划时刻并固定当时的采样、信号和设备视图 | TestAlertMinutePlan、TestAlertDelayedObservation |
| Medium | daemon/alert_metrics.go · aggregateWindow、daemon/alerts.go · history | 设备合并后从设备原规则变为零覆盖，在线状态未知 | 按成员映射计算逻辑设备，拆分后恢复原键，历史按原键或分组查询 | TestAlertMergedMemberLifecycle、TestAlertMergedHistoryTotals |
| Medium | daemon/alert_notify.go · 渠道工作线程 | 首个发送器阻塞导致健康端也无法处理队列 | 每渠道独立有界队列，按渠道统计失败 | TestAlertIndependentChannels、TestAlertIndependentQueues |
| Medium | web/features/alerts.js · render | 启用的扩展渠道不可见，新设备规则未说明外发原始设备标识 | 显示扩展名称和状态，提供停用、脱敏及外发提示 | 3063836，离线页面保留扩展掩码 |
| Medium | daemon/alerts.go · 462–486 行、web/features/alerts.js · refresh | 同一规则恢复再触发后旧确认误作用于新事件，浏览器快两小时又无法解除静默 | 确认绑定独立 incidentRef，静默比较使用路由器时间 | TestAlertIncidentGateway、44c836f，同秒重触发拒绝旧引用 |
| Low | daemon/alerts.go · 事件序号与 599 行 | 多出口通知无法辨认接口，重放第 257 项之前的事件会重复入史 | 显示已验证接口名并按事件序号去重 | TestAlertInterfaceReplay |
| Low | daemon/alerts.go · restore、trimCounters | 累计 33 种渠道导致快照恢复失败，冷启动提前淘汰启用渠道 | 配置绑定后裁剪统计，保留现用渠道和累计数 | TestAlertCounterRetention、TestAlertStartupCounters |
| Low | daemon/alerts.go · 490–503 行 | 第 65 项测试被拒，公共丢弃信号仍为零 | 失败后同步发布计数 | TestAlertTestOverflowPublished |

## 指标与外部集成

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | daemon/integration_mqtt.go · send、batch | 32 设备共 144 指标，逐次确认延迟 35 毫秒，首批超时且未发布在线状态 | 每窗最多 16 条，收齐确认再推进，整批限时 40 秒 | TestIntegrationReviewSlow、TestIntegrationAckWindow |
| High | daemon/integration_mqtt.go · batch | 按旧说明关闭发现后，保留状态和设备标识仍可读取 | 区分关闭发现与显式清理，迁移前在原代理清除状态、指标和可用性，失败保留清单 | TestIntegrationReviewCleanup，清理重试覆盖原主题 |
| High | daemon/integration_mqtt.go · batch、commitManifest | 删除发现主题后检查点失败，重连误以为发现仍有效 | 删除后撤销旧发布确认，重连补发发现配置 | 29567c9、TestIntegrationReconcileDeleted |
| High | web/features/integrations.js · conflict、daemon/integration.go · intChange | 旧页提交带掩码的清理表单，可能删除另一会话更换后的代理主题 | 绑定编辑版本，禁止改目标时同时清理，摘要冲突即锁定 | 6739c35、2f07151，双代理复测新端误删零条 |
| High | daemon/integration_mqtt.go · batch | 临时无样本触发删除实体，整体仍显示在线 | 保留发现清单，单独将缺测实体标为离线 | TestIntegrationReviewCleanup、TestIntegrationMissingSignals |
| High | daemon/integration.go · intReadPoints | 选中合并主设备但仅成员有流量，所有出口均缺指标 | 按逻辑归属汇总物理成员，重叠键只计一次 | TestIntegrationReviewDevices，成员单独有值时导出四项 |
| Medium | web/features/integrations.js · mount、refresh | 隐私模式仍显示设备地址、用户名和设备 ID | 撤下编辑控件并隐藏标识 | 85853f8、集成页 320px 隐私回归 |
| Medium | daemon/integration_http.go · intCollection、intInspect | 4097 条连接或单条损坏即报断线，先完整解码再限量 | 解析时限制条目，保留有效行并标注部分未知 | TestIntegrationReviewNikki、TestIntegrationNikkiLimits |
| Medium | daemon/integration.go · run、daemon/integration_http.go · sendEvents | 原样应用配置丢失 32 项事件且未记丢弃，慢端阻塞另一出口 | 按接收端分队列和工作线程，等价配置保留任务 | TestIntegrationReviewQueue、TestIntegrationEventIsolation |
| Medium | daemon/integration_mqtt.go · restore、confirmCleanup | 无代理身份的旧清单误删新代理主题，清单丢失后的警告无法持续 | 隔离未知归属，保留待核查标记，确认绑定原代理与核查引用 | TestIntegrationReconcileLegacy、TestIntegrationReconcileMissing、074e60e |
| Medium | daemon/integration_mqtt.go · blocked、publish | 16 项归档已满仍先发五条删除，关闭后无法核查 | 连接前检查容量，允许在原范围离线核查空清单 | TestIntegrationFullArchiveDoesNotConnect、TestIntegrationOfflineReviewGuard |
| Medium | daemon/integration.go · intReadPoints、intPushPoints | 指标等待采样锁超过期限，套接字返回空响应，推送还会混用不同时刻的信号 | 一次取得可取消的运行快照，超时释放槽位并跳过外连 | 327929a、62e98a4，TestIntegrationMetricSocketDeadline、TestIntegrationSnapshotCoherent |

## 服务发现与历史计量

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | daemon/history.go · trim | 聚合帧仅裁掉首次发现前一秒，501 字节降为 493 字节 | 依据列的实际起点裁剪，保留有效时段全部字节 | 2db63c5、TestRetentionPhysicalCounters，五档保留期复测 |
| High | daemon/history.go · 物理列引用回收 | 在线连续低估，30 秒时下载 1000 字节，重载后为 1500 字节 | 历史或保护帧仍引用物理列时保留首次证据 | 9d3b863、TestF16LiveRetention |
| Medium | daemon/history.go · 物理列切分 | 目录初始化后空闲设备丢覆盖，压缩又把流量分到首次发现前 | 按物理证据切分后再合并，保留有证据的空闲覆盖 | 53d857b、TestPhysicalIdleAfterDiscovery、TestPhysicalEvidenceSlices |
| Medium | daemon/traffic_services.go · discover | 32 条启用规则显式空协议占满 64 个候选，大小写近似字段还会覆盖停用标记 | 精确匹配选项名，先判断启用，再区分缺省与非法字段 | TestTrafficB06RedirectSlots、TestTrafficB07ExactOptions |
| Low | daemon/traffic_services.go · discover | 清洗为空的名称占位，超长名称按协议重复报错，超限重复项重复计数 | 先校验共享字段，再展开协议，超限候选也去重 | 2f55843、94543c9，TestTrafficB08SharedFields |
| Medium | daemon/traffic_services.go · redirectProtocols | 34 万个重复标记加错误尾项累计分配约 41.5 MB，八项转义缓存填满后重复第九种达 56 MB | 复用原缓冲，循环替换缓存，未命中才解码，整项有效后提交计数 | 6e25e5a、fd70f25，原两例降至 46 和 92 次分配，单一转义降至 51 次 |

## 管理接口与验收

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|
| High | daemon/browser_fixture_test.go · seedBrowserFixture、tests/router-transport.py · 设备校验 | 35 天预填反复覆盖首次证据，200 和 500 台正常夹具跨桶合计失败 | 保留最早物理证据，按历史年龄判断新鲜度 | dd795b2，两个规模固定时刻复验通过 |
| High | daemon/browser_fixture_test.go · TestTransportSnapshot、tests/router-transport-fixed.py · 前后对照 | 500 台夹具采样推进五秒触发聚合，固定区间跨请求字节不一致 | 传输对照冻结合成历史，独立保留动态采样反例 | 19441b0，源码核对冻结与动态两组前后断言 |
| Medium | web/features/config-feedback.js · saveConfig | 五页配置已生效却提示保存失败，容易重复提交 | 提示同步风险并只回读一次脱敏配置，版本不可核实时暂停写入 | 9cfd05d，真实网关故障注入及五页离线回归 |
| Medium | web/features/alerts.js · page.onclick | 状态写盘失败后静默已生效，通知测试也已排队，页面却报失败 | 提示重启风险并刷新状态，避免重复投递 | b218db7，静默和解除各一次写入，四种动作离线回归 |
| Medium | API.md · 告警管理参数 | 旧示例缺少版本及事件引用，无法确认，静默前提不清 | 补齐版本和事件引用，注明仅启用规则可静默及免打扰起止不能相同 | d93167f、0bd87b6，核对现行接口表 |
| Low | daemon/main.go · readCommandFrame | 72 KiB 合法请求加换行后被误拒 | 单独处理传输换行，按有效载荷限长 | 0bd87b6 |
| Medium | daemon/service_test.go · 服务测试上下文 | 声明 Go 1.23 却使用更高版本的测试上下文接口，静态检查失败 | 改用最低版本支持的上下文 | dab7f26 源码核对，原八处调用已移除 |
| Medium | tests/router-network.py · 卸载验收、tests/router-network-checks.py · 负例 | 过期历史通过验收，删除覆盖、第二出口或上传门槛也未被发现 | 独立校验新鲜度、覆盖、双向字节和转发命中范围 | 523b7fd、45a06b6，删除各保护后用例失败 |
| Medium | tests/router-transport.py · 仪表盘与分析交叉校验 | 占比错误、整组交换字节和曲线、名称错配仍通过 | 对照独立仪表盘逐键校验，七选六验证分母，检查曲线身份 | 523b7fd、45a06b6、dd795b2 |
| Low | tests/router-transport.py · 分块续读 | 超过 320 KiB 的分块、非法类型或格式的游标仍被接受 | 严格限制块大小和游标格式 | 523b7fd、45a06b6，超界一字节与非法游标均被拒 |
| Medium | tests/router-quality.go · 测速和探测断言 | 零载荷请求、未完成测速及历史桶归属异常漏检 | 请求到达即计数，检查全部终态和时间归属 | 130e202，宿主自测拒绝 17 个反例 |
