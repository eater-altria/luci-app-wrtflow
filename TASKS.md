# 任务台账

每行一个独立交付单元，含文件所有权、依赖、接口、验收及证据。协调者负责合入，Reviewer 必须独立于作者检查实际代码。破折号表示尚未生成提交或证据。版本起点为 `8339e9c`。

| ID | Owner | Reviewer | Dependencies | Owned files | Shared interfaces | Acceptance criteria | Test evidence | Commit SHA | Current status |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A01 | 主协调者 | J | 无 | 七份治理文档 | 契约、基线 | 审计、约束、隔离、计划 | TEST_MATRIX.md | f69d267 | VERIFIED |
| A02 | 主协调者 | RA | A01 | daemon/platform*, runtime*, main.go, api*, system*, package/root | Module、HTTP、ubus、CLI | 单采集、快照、权限、生命周期、配置和事件 | 平台与网关回归 | 0a4d96d、59afc6a、2219103、f24d30c、86fa97e、5e3d1c6 | IN_PROGRESS |
| B01 | B | RF | A01 | daemon/sampler.go, netdev.go, relay.go, traffic*, contracts/traffic.md, web/features/diagnostics*, services* | Observation、traffic | 多接口、双栈、独立本机和服务计量、诊断和对账 | 计量、方向、边界竞态 | 4bc163e、f761a3e | IN_REVIEW |
| C01 | C | D | A02 | daemon/device*, contracts/devices.md, web/features/devices* | DeviceInfo、devices | 身份、在线、归档、合并拆分、详情和批量 | 设备时钟、合并与历史 | 1373595、825d3d8 | IN_PROGRESS |
| D01 | D | E | A02 | daemon/analytics*, contracts/analytics.md, web/features/analytics* | History、analytics | 同期、图、排行、热力、分位、预测及导出 | 历法、筛选与导出 | 7b6c9d1、c767fca | CHANGES_REQUESTED |
| E01 | E | C、G | A02 | daemon/quality*, contracts/quality.md, web/features/quality* | Telemetry、quality | 主动和被动监控、故障诊断及可选测速 | 探测、超时、测速竞态 | 68b0b77、5409fbd | IN_REVIEW |
| F01 | F | RF | A01 | daemon/history.go, store.go, storage*, contracts/storage.md | History、Store、storage | 分层、快照、容量、旧数据、备份与故障恢复 | 密集分段和断点回归 | eed1090、88e6578、489180f、7d2b892 | CHANGES_REQUESTED |
| G01 | G | H、E | A02 | daemon/alert*, contracts/alerts.md, web/features/alerts* | signals、events、alerts | 规则与生命周期、六种通知、隐私 | 阈值与通知竞态 | 528d138、44c836f | IN_REVIEW |
| H01 | H | G | A02 | daemon/integration*, contracts/integrations.md, web/features/integrations* | signals、events、integrations | Prometheus、MQTT、HA、Nikki、InfluxDB、Webhook | 集成协议首轮 | c35f369 | CHANGES_REQUESTED |
| I01 | I | RA | A01 | web 顶层、tools/build-web.mjs、tests/shell* | ctx、导航、图表 | 仪表盘、偏好、可访问性和旧交互 | shell、原浏览器回归 | 7b54359、fb6effa | IN_REVIEW |
| I02 | I、主协调者 | RA | A02,F01,I01 | web/features/settings*, web/api.js | settings、配置 API | 存储与系统设置、危险操作保护 | 网页接口测试 | 5e3d1c6 | IN_PROGRESS |
| J01 | J | 主协调者 | A01 | tools 打包、安装与隔离脚本、tests/package* | APK、procd | 独立环境打包、安装与回退 | APK、IPK 复现与隔离安装 | 999a114、fcff179、2727222 | IN_REVIEW |
| J02 | 主协调者 | J | A02 | daemon/bench*, tests/platform*, tools/preview.mjs | 负载与跨模块测试 | 真实调用、故障、性能、界面 | — | — | IN_PROGRESS |
| J03 | 交叉复核组 | 主协调者 | 全部实现 | 审查记录、回归用例 | 全部接口 | 复验 Critical、High 及整体验收 | 第一轮交叉审查 | 2219103、5e3d1c6 | IN_PROGRESS |
| K01 | 主协调者 | J | 全部实现 | 根目录文档、docs | 安装、API 和运维 | 版本、证据和局限与源码一致 | — | — | BACKLOG |
| A03 | 主协调者 | RF | A02,F01 | daemon/runtime_storage*, daemon/main.go | storage、system、采样 | 异步落盘、备份、恢复和限额、热配置 | — | — | IN_PROGRESS |
| J04 | J | B、主协调者 | B01 | tests/router-network*, contracts/router-network.md | 网络虚拟机 | 真实内核双栈流量及转发验证 | — | — | IN_PROGRESS |
| J05 | RA | 主协调者 | A02,F01 | daemon/scale_test.go, tools/scale-benchmark.sh, contracts/scale.md | 基准 | 四种设备数、分位和并发 | — | — | IN_PROGRESS |
