# 运行时与集成审查

## 公共接口与事件

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|

| P0 | daemon/platform.go · Emit、run | 单核下消费者先等待，连续发布 130 条事件后持锁阻塞，首条回调也无法执行 | 分派时释放共享锁，保持事件顺序 | 21ea125，TestConcurrentBurstBeforeConsumption，原用例重复 50 次通过 |
| 高 | daemon/runtime_config.go · secretJSON | 改变 URL 字段大小写、改写 Kind 或删除通道身份字段后，掩码仍能继承旧秘密 | 严格匹配字段名、身份和目的端，拒绝降级继承 | 2219103，TestSecretOwnersRequireExactFieldNames |
| 高 | daemon/runtime_config.go · 探测目标合并 | 保留已遮蔽的目标地址并新增代理，旧目标可经新代理转发 | 变更嵌套路由须重新输入目标，拒绝后保留原配置 | TestNestedMaskedProbeRouting 验证拒绝及配置未变 |
| 高 | daemon/api.go · 管理请求解码 | 合法对象后附第二个对象，首个管理操作仍执行 | 写入前验证完整单行请求，拒绝尾随内容 | 5e3d1c6，原尾随 JSON 用例通过 |
| 高 | web/api.js · 请求与重定向 | 管理请求跟随重定向，登录失效又被当作网络故障持续重试 | 限定同源，手动识别重定向并终止失效会话 | 5e3d1c6、bef36d0，不透明重定向及卸载回归通过 |
| 中 | daemon/runtime_config.go · config.set | 重复键在模块校验前被覆盖，转义或 Unicode 等价字段也可绕过 | 在转换前按解码器字段匹配规则查重 | TestGatewayRejectsDuplicateSettings、TestNestedMaskedProbeRouting |
| 中 | daemon/runtime_config.go · 配置落盘 | 替换文件后目录同步失败，内存配置与重载值分离 | 应用已替换的内容并报告同步不确定 | 2219103，TestConfigDirectorySyncFailure |
| 中 | daemon/platform.go · 事件恢复 | 已发第 11 条但仅保存到第 10 条，重启复用序号，续订漏读 | 重启后通知客户端重置游标 | TestA03EventRestart，旧游标续订收到重置信号 |
| 中 | package/scripts/post-deinstall · 卸载 | 移除软件包后 rpcd 仍保留旧注册和权限 | 两种包格式均在卸载后刷新服务 | 2727222，APK 与 IPK 钩子核对 |

## MQTT 与指标出口

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|

| 高 | daemon/integration_mqtt.go · 首次发布 | 满配 144 项且确认延迟 35 毫秒，逐条等待导致周期反复超时 | 限制在途确认数并允许恢复进度 | TestIntegrationReviewSlow、TestIntegrationAckWindow，434 条消息约 16 秒完成 |
| 高 | daemon/integration_mqtt.go · 发现清理 | 关闭发现后仍留状态和设备标识，发布后检查点滞后又使重启清理误报完成 | 发布前持久化主题范围，清理发现与状态，清单缺失时保留部分完成标志 | 0701b00、29567c9，TestIntegrationLifecycleCheckpoint、TestIntegrationReconcileMissing |
| 高 | daemon/integration_mqtt.go · 可用性 | 短时缺测触发删除发现配置，恢复采样前实体消失 | 保留配置，仅切换单项可用性 | TestIntegrationMissingSignals、TestIntegrationReviewCleanup |
| 高 | daemon/integration_mqtt.go · 删除确认 | 代理确认删除后检查点失败，恢复原选择并重连仍不补发实体 | 区分删除与发布进度，重新核对保留主题 | 29567c9，TestIntegrationReconcileDeleted |
| 高 | daemon/integration.go · 设备指标 | 合并成员有流量时主设备漏计，发现消息仍暴露成员标识 | 按逻辑主设备汇总并排除成员发现消息 | TestIntegrationReviewDevices，合并值为 7 且成员未重复发布 |
| 高 | web/api.js、web/features/integrations.js · 清理提交 | 另一会话换代理后旧表单借新版本清理，后端还允许同次改目标并删除 | 将版本绑定到原编辑对象，拒绝跨目标清理及无归属旧清单 | 6739c35、2f07151，双代理删除数未变，TestIntegrationReconcileLegacy |
| 中 | daemon/integration_mqtt.go · 离线核查 | 切换代理后旧按钮可确认另一设备，归档满 16 项又阻断恢复 | 按代理和设备绑定核查凭据，连接前预检容量，允许离线释放 | 074e60e，TestIntegrationOfflineReviewGuard、TestIntegrationFullArchiveDoesNotConnect |
| 中 | daemon/integration.go · 覆盖判定 | 完整覆盖的空闲设备缺少稀疏行，被当作未知 | 已知空闲输出零，未知设备保持缺测 | TestIntegrationLifecycleCoverage |
| 中 | daemon/integration.go · Nikki 解析 | 超量或单条异常被判断线，完整解码后才限量 | 流式限制记录与资源，区分数据异常和断线 | 85853f8，TestIntegrationReviewNikki、TestIntegrationNikkiLimits |
| 中 | daemon/integration.go · 事件队列 | 重应用丢弃积压事件且无记录，分派前换接收端还会转发旧事件 | 同目标保留队列，跨目标隔离并计数 | 0701b00，TestIntegrationReviewQueue、TestIntegrationLifecycleDelayedEvent |
| 中 | daemon/integration.go · 出口分派 | 阻塞 Webhook 同时拖住 InfluxDB | 独立排队和发送 | TestIntegrationEventIsolation，阻塞一路时另一路可达 |
| 中 | daemon/api.go · 指标授权 | 读取开始后关闭 Prometheus，在途请求仍交付旧设备指标 | 交付前重新检查授权 | f607969，TestAPIRevokePendingMetrics |
| 中 | web/app.js、web/host.js · 隐私切换 | 慢请求期间开启隐私，旧表单仍显示用户名、设备标识，事件及导出残留明文 | 立即清除敏感视图，作废旧响应并脱敏导出 | 3c6c7aa、b660e6f，慢请求完成前后均无明文 |

## 历史与存储

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|

| 高 | daemon/analytics.go · 报告扫描 | 增强档 500 台积累 551100 条读数，只查最近一分钟也触发全局上限 | 按查询窗口扫描并使用运行档预算 | caa0ee3，原规模查询通过 |
| 高 | daemon/analytics.go、daemon/alert_metrics.go · 历史窗口 | 等待持久化的保护分片未计入分析和告警，覆盖少一秒 | 统一读取含保护分片的有序历史 | 13dd5f8、1471584，三处覆盖均为 197 秒，双向字节一致 |
| 高 | web/features/settings.js、daemon/runtime_storage.go · 删除与恢复 | 两个目录有同名同大小备份，另一会话换目录后自动刷新使旧选择误删新文件 | 绑定文件身份、目录和策略版本，刷新或弹窗期间变更即作废 | 74f5e28、a55375f、16a39a0，双会话旧删除和恢复均被拒 |
| 中 | daemon/device_history.go · 当前速率 | 最新帧无客户端覆盖，单设备和汇总显示零速率 | 保留历史，缺测时当前覆盖秒数归零，WAN 独立计算 | TestMissingLatestClientSample，设备为零秒，WAN 为五秒 |
| 中 | LuCI settings.js · 历史目录与挂载点 | 页面接受 253 字节多字节路径，重启时超过后端限制 | 统一按 UTF-8 字节校验 | 8219a40，240 字节通过，241 和 253 字节拒绝 |
| 中 | web/features/settings.js · 任务回执 | 同秒删除失败却匹配上一次成功记录，启动加载任务名缺失 | 按任务身份显示最终状态并补齐名称 | 4b2e3d0，浏览器实测失败提示与任务状态一致 |
| 低 | web/features/settings.js · 恢复确认 | 确认文案错误描述恢复期间的采样行为 | 说明提交后新增样本仍保留 | 4b2e3d0，恢复确认文案复核通过 |
| 中 | daemon/system.go、web/features/settings.js · 待写入计数 | 成功保存后保护帧仍驻留，设置页在下一轮采样前继续显示待写入 | 只统计未提交帧，任务结束刷新运行状态 | 97f50b5、2546600，注入同步失败仍为 1，成功重试立即归零 |
| 低 | daemon/history.go · 列身份缓存 | 500 台、400 帧、随机省略两成设备，分配字节增加约 14.6% | 按列稳定度评估缓存成本，保留稀疏基准 | e9f6a0f 前后对照，dab7f26 仍有列缓存，未证实回退消除 |

## 网关与传输

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|

| 中 | daemon/api.go · watchReadPeer | 取消 SSE 后槽位不释放，先半关闭再断开仍占用长轮询 | 保留半关闭后的合法回包，完整断开时取消等待 | 4296302、689622a，TestCloseAfterHalfCloseCancelsPendingRead |
| 中 | daemon/api.go、daemon/runtime_config.go · 读取期限 | 采样锁或配置写入阻塞时，查询超时仍等待或收到空响应 | 锁等待计入期限，持久化期间允许读取已发布配置 | 4296302、689622a，写入阻塞期间三个状态接口返回 |
| 中 | daemon/integration.go · 指标快照 | 采样锁或运行时锁竞争使指标读取超过五秒 | 使用可取消的一致快照，超时时预留回包时间 | 327929a、62e98a4，TestIntegrationMetricSocketDeadline、TestIntegrationRuntimeDeadline |
| 中 | daemon/api.go · 事件读取 | 持有运行时锁后取消事件查询，处理器仍阻塞 | 锁等待响应取消并归还槽位 | 1abddc7，TestEventsReadBudget、TestEventsWakeCancellation |
| 低 | daemon/api.go · wakeReaders | 提升并发档位后排队请求仍忙，目录同步报错时已生效的扩容也未通知 | 实际扩容后唤醒旧请求，覆盖同步不确定分支 | 1abddc7、0bd87b6，TestReadersObserveProfileIncrease |
| 中 | rpcd/wrtflow、wrtflow.uc · 分块续读 | 首包断管三次耗尽共享配额，回退调用未显式绑定登录会话 | 回收未交付快照，首包和续读绑定认证会话 | 8ab9a61，断管不影响其他快照，跨会话续读被拒 |
| 中 | tests/router-transport-http.py · probe | 单转发端口并发时静态和 API 各仅成功 4 次，共 16 次请求 | 保留同步并发及严格负例，使用双监听口并增加客机回环对照 | 062ad59，双转发及回环各 16 次全通过 |
| 中 | daemon/browser_fixture_test.go · previewSampler | 500 台固定查询区间后新增五秒采样重算末帧，旧参照拒绝新报告 | 仅冻结传输合成夹具，动态预览继续采样 | 19441b0，冻结前后四份响应相同，动态 500 个键变化且三个负例被拒 |

## 页面与验收

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
|---|---|---|---|---|

| 高 | web/features/analytics.js · 区间刷新 | 慢报告加载时切换区间，新请求被丢弃 | 按实际起止时间补发最新请求，忽略过期结果 | 52efd50、1f071ba，核对待处理区间比较 |
| 中 | web/features/quality.js · 摘要刷新 | 其他会话更新配置后仍可操作旧编辑器 | 比较摘要与表单版本，冲突时锁定操作 | 1dc9b51，质量页版本冲突回归通过 |
| 中 | daemon/system.go、web/overview.js · 健康卡片 | 普通告警遮蔽迁移严重错误，点击看不到恢复建议 | 优先显示恢复问题并跳转设置，隐私模式隐藏详情 | ed1ef0a，普通失败和人工恢复两种跳转通过 |
| 低 | web/host.js · 首次挂载 | 首次挂载失败后无法重试 | 清理失败实例并恢复重试入口 | bef36d0，浏览器点击重试通过 |
| 低 | web/panels.js · 设备筛选 | 筛选后搜索仍以全部设备为分母 | 按当前筛选集计数 | 7b54359，筛选两台再搜索显示一台命中 |
| 高 | tools/browser-benchmark.mjs · 图表就绪 | 500 台只有一个有效点，等待曲线路径导致五个样本均超时 | 首绘和重绘识别有效单点，继续拒绝空图 | 74e3a71，单点与空数据判定分离 |
| 中 | tools/browser-benchmark.mjs · 导航计时 | 等待超时后丢失已收到的响应，无法区分无响应和渲染失败 | 失败路径也保留采集到的响应证据 | 74e3a71，超时记录路径核对 |
| 中 | tools/browser-benchmark.mjs · 首屏判定 | 隐藏排行或图表仍记为就绪，透明、裁剪或零字号数字也可通过 | 校验可见业务内容、实际数字及文字绘制区域 | 8977394、0de36c9、81160e4，透明及裁剪负例均被拒 |
| 中 | tests/platform-browser.mjs · 展开表单与 axe | 窄屏折叠区未检查，人工复核节点被忽略或截断 | 展开编辑器和确认框，保留完整目标及复核信息 | cee585d、69a738b，304 组检查记录复核 |
| 低 | web/style.css、web/features/devices.js · 窄屏工具栏 | 视觉顺序与键盘焦点顺序不同 | 协调控件排列与焦点顺序 | cee585d，窄屏焦点顺序复核通过 |
| 低 | package.json · test:platform | 默认平台入口遗漏真实操作测试 | 将操作脚本纳入平台测试链 | dab7f26 的入口包含 platform-actions.mjs |
| 低 | API.md · 版本控制和离线核查 | 管理调用文档遗漏版本及核查凭据，调用方缺少必要参数说明 | 补充版本约束及离线核查流程 | d93167f，接口文档修订 |
| 高 | tools/verify.sh · backend、tools/test-storage-limits.py · 测试选择 | 继承 GOFLAGS 后只跑一个顶层测试仍成功，跳过全部 F17 也返回成功 | 清空外部筛选并核对必跑清单，拒绝零用例和意外跳过 | 4340395 后以 `-run=^TestTimeSlices$` 复验仍执行 492 项，以 `-skip=TestF17` 复验缩限组仍通过 12 项和 43 个子用例 |
| 中 | tools/verify.sh · routers、tools/legacy-package.sh · 旧包准备 | 仅生成 ARM64 旧包且目录与验证默认值不同，按文档准备后升级缺包 | 统一旧包目录，启动前预检两个架构 | 348584e、28c4377，双架构原包、复建包和 18 个异常输入通过。原包实测升级及回退通过 |
| 中 | tests/router-transport.py · check_memory | 模拟相同 PID 的 VmHWM 回退 28 KiB，误报进程已变 | 保留回退即失败，分别记录进程启动时刻与峰值异常 | b8b85ee，同进程回退 1 KiB、28 KiB 及进程替换均单独判错。最终四档客机未重现，原内核读数变化原因未证实 |
