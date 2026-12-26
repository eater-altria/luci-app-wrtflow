# 任务台账

每行一个独立交付单元，含文件所有权、依赖、接口、验收及证据。协调者负责合入，Reviewer 必须独立于作者检查实际代码。破折号表示尚未生成提交或证据。版本起点为 `8339e9c`。

| ID | Owner | Reviewer | Dependencies | Owned files | Shared interfaces | Acceptance criteria | Test evidence | Commit SHA | Current status |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A01 | 主协调者 | J | 无 | 七份治理文档 | 契约、基线 | 审计、约束、隔离、计划 | TEST_MATRIX.md | f69d267 | VERIFIED |
| A02 | 主协调者 | RA | A01 | daemon/platform*, runtime*, main.go, api*, system*, package/root | Module、HTTP、ubus、CLI | 单采集、快照、权限、生命周期、配置和事件 | 服务与会话回归、事件突发、J06 | 0a4d96d、59afc6a、2219103、f24d30c、86fa97e、5e3d1c6、9d4d1f8、6742ce0、59ed502、21ea125、85c3336 | IN_REVIEW |
| B01 | B | RF | A01 | daemon/sampler.go, netdev.go, relay.go, traffic*, contracts/traffic.md, web/features/diagnostics*, services* | Observation、traffic | 多接口、双栈、独立本机和服务计量、诊断和对账 | J04、流量方向与拓扑重试 | 4bc163e、f761a3e、4a65ee3、b8577b2、b9d7b4e、5b57b59、e6b3881 | INTEGRATED |
| C01 | C | D | A02 | daemon/device*, contracts/devices.md, web/features/devices* | DeviceInfo、devices | 身份、在线、归档、合并拆分、详情和批量 | 设备状态、别名、峰值、告警与地址证据 | 1373595、825d3d8、d118c59、12dd3d7、85330fe、f1e784f、470445d | INTEGRATED |
| D01 | D | E | A02 | daemon/analytics*, contracts/analytics.md, web/features/analytics* | History、analytics | 同期、图、排行、热力、分位、预测及导出 | 历法、覆盖、分位、导出和并发选择 | 7b6c9d1、c767fca、aac2be6、211f179、52efd50、504e684 | INTEGRATED |
| E01 | E | C、G | A02 | daemon/quality*, contracts/quality.md, web/features/quality* | Telemetry、quality | 主动和被动监控、故障诊断及可选测速 | J07、探测超时及隐私回归 | 68b0b77、5409fbd、0593feb、62d1520、373cccd | INTEGRATED |
| F01 | F | RF | A01 | daemon/history.go, store.go, storage*, contracts/storage.md | History、Store、storage | 分层、快照、容量、旧数据、备份与故障恢复 | F03 分片重试、小时边界、时钟回退 | eed1090、88e6578、489180f、7d2b892、6ee3425、128425d、70953bd、3a94714、7abb91e、92e2802、ee80227 | INTEGRATED |
| G01 | G | H、E | A02 | daemon/alert*, contracts/alerts.md, web/features/alerts* | signals、events、alerts | 规则与生命周期、六种通知、隐私 | 阈值、去重、合并成员与通知边界 | 528d138、44c836f、7ce8bd0、6700183、7d5c6d3 | INTEGRATED |
| H01 | H | G | A02 | daemon/integration*, contracts/integrations.md, web/features/integrations* | signals、events、integrations | Prometheus、MQTT、HA、Nikki、InfluxDB、Webhook | 四路传输、清单与事件回归 | c35f369、43f313d、85853f8、0701b00 | INTEGRATED |
| I01 | I | RA | A01 | web 顶层、tools/build-web.mjs、tests/shell* | ctx、导航、图表 | 仪表盘、偏好、可访问性和旧交互 | 浏览器原版交互与 shell 通过 | 7b54359、fb6effa、856000e、e82b5dc、315c057、a25add6、008741e | INTEGRATED |
| I02 | I、主协调者 | RA | A02,F01,I01 | web/features/settings*, web/api.js | settings、配置 API | 存储与系统设置、危险操作保护 | 设置页 8 项回归 | 5e3d1c6、7f686ce | INTEGRATED |
| J01 | J | 主协调者 | A01 | tools 打包、安装与隔离脚本、tests/package* | APK、procd | 独立环境打包、安装与回退 | 双架构 APK/IPK、1.1.0-r3 隔离重建 | 999a114、fcff179、2727222、8ff028e、c1fd760 | VERIFIED |
| J02 | 主协调者 | J | A02 | daemon/bench*, tests/platform*, tools/preview.mjs | 负载与跨模块测试 | 真实调用、故障、性能、界面 | 实服务 192 个布局及 48 次 axe 通过 | a72b7c1 | IN_PROGRESS |
| J03 | 交叉复核组 | 主协调者 | 全部实现 | 审查记录、回归用例 | 全部接口 | 复验 Critical、High 及整体验收 | 独立复现和源码审查，见 INTEGRATION.md | 2219103、5e3d1c6、3c6c7aa、56b3c90、e07f961、21ea125、e9de6ff | IN_PROGRESS |
| K01 | 主协调者 | J | 全部实现 | 根目录文档、docs | 安装、API 和运维 | 版本、证据和局限与源码一致 | 首版 API 和用户指南 | 868c7ab、9a977a7 | IN_PROGRESS |
| A03 | 主协调者 | RF | A02,F01 | daemon/runtime_storage*, daemon/main.go | storage、system、采样 | 异步落盘、备份、恢复和限额、热配置 | 恢复边界、延迟挂载和备份身份竞态三轮通过 | 6742ce0、e9de6ff、f754558、74f5e28 | IN_REVIEW |
| J04 | J | B、主协调者 | B01 | tests/router-network*, contracts/router-network.md | 网络虚拟机 | 真实内核双栈流量及转发验证 | 四台隔离客机双栈、VLAN、回流与接口重建通过 | fa32299 | VERIFIED |
| J05 | RA | 主协调者 | A02,F01 | daemon/scale_test.go, tools/scale-benchmark.sh, contracts/scale.md | 基准 | 四种设备数、分位和并发 | contracts/scale.md 初测 | 2cb0fc1 | IN_REVIEW |
| J06 | J | 主协调者 | A02,J01 | tests/router-lifecycle.py | LuCI、procd、UCI、apk | 安装、身份、重启、外部挂载及旧档回滚 | 128 MB 虚拟机真实升级及降级通过 | 20afac5、5bfa2f4 | VERIFIED |
| J07 | E | 主协调者 | E01,J01 | tests/router-quality* | 主动探测与测速 | 隔离系统五种目标启停及双向限流 | 回环故障和 4 MiB 双向测速 | 065b95e | IN_REVIEW |
| J08 | D、G | 主协调者 | C01,D01,E01,G01 | 组合复现目录 | 设备、告警、质量、历史 | 主视图、详情、探测与告警一致 | 独立服务与 Chrome 复现 | 4e1e3bb | VERIFIED |
| J09 | RA | 主协调者 | A02 | 隔离复核目录 | rpcd、LuCI 传输 | 多档规模响应上限和超时 | — | — | IN_PROGRESS |
| J10 | RF | 主协调者 | F01,A03 | 隔离复核目录 | 容量和保留策略 | 检查长期可用性和安全降级 | — | — | IN_PROGRESS |
| F04 | F、主协调者 | RF | A03 | daemon/runtime_migration* | origin.json、原档保护 | 混合目录、回执、恢复顺序、回滚分歧 | 旧档读取通过，混合目录等在修 | 1770459、3e8bde2 | CHANGES_REQUESTED |
| A04 | 主协调者 | D | F01,C01 | daemon/history.go、dashboard_precision_test.go | orderedTiers、逻辑设备 | 逐成员切片，无发现证据不进排行 | 图表桶与单独查询比对通过 | 4a34f4f、a40d202 | IN_REVIEW |
| B02 | B | RF | B01 | web/features/diagnostics*、services* | traffic | 有符号趋势可读、可分页 | — | — | IN_PROGRESS |
| C02 | C | D | C01,I03 | daemon/device*、web/features/devices* | devices、ctx | 速率分母、生命周期、写后更新和紧凑布局 | — | — | IN_PROGRESS |
| D02 | D | C | A04,D01 | daemon/analytics*、web/features/analytics* | orderedTiers | 覆盖保护帧并支持长时段热力图 | — | — | IN_PROGRESS |
| E02 | E | G | E01 | daemon/quality*、web/features/quality* | signals | 探测与采集交错、重拨累计 | — | — | IN_PROGRESS |
| G02 | G | H | A04,G01 | daemon/alert*、web/features/alerts* | orderedTiers、notify | 保护帧与可扩展通知 | — | — | IN_PROGRESS |
| H02 | H | RA | H01 | daemon/integration*、web/features/integrations* | MQTT 快照 | 清理确认与恢复边界 | — | — | IN_PROGRESS |
| I03 | I | D | I01 | web 顶层、tests/shell* | ctx | 暂停时刷新逻辑身份和区间 | — | — | IN_PROGRESS |
| I04 | J | RA | I02,A03 | web/features/settings* | ref、jobId | 目录切换和异步任务反馈 | — | — | IN_PROGRESS |
