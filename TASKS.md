# 任务台账

每行一个独立交付单元，含文件所有权、依赖、接口、验收及证据。协调者负责合入，Reviewer 必须独立于作者检查实际代码。破折号表示尚未生成提交或证据。版本起点为 `8339e9c`。

| ID | Owner | Reviewer | Dependencies | Owned files | Shared interfaces | Acceptance criteria | Test evidence | Commit SHA | Current status |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A01 | 主协调者 | J | 无 | 七份治理文档 | 契约、基线 | 审计、约束、隔离、计划 | TEST_MATRIX.md | f69d267 | INTEGRATED |
| A02 | 主协调者 | RA | A01 | daemon/platform*, runtime*, main.go, api*, system*, package/root | Module、HTTP、ubus、CLI | 单采集、快照、权限、生命周期、配置和事件 | 服务与会话回归、事件突发、J06 | 0a4d96d、59afc6a、2219103、f24d30c、86fa97e、5e3d1c6、9d4d1f8、6742ce0、59ed502、21ea125、85c3336 | INTEGRATED |
| B01 | B | RF | A01 | daemon/sampler.go, netdev.go, relay.go, traffic*, contracts/traffic.md, web/features/diagnostics*, services* | Observation、traffic | 多接口、双栈、独立本机和服务计量、诊断和对账 | J04、流量方向与拓扑重试 | 4bc163e、f761a3e、4a65ee3、b8577b2、b9d7b4e、5b57b59、e6b3881 | INTEGRATED |
| C01 | C | D | A02 | daemon/device*, contracts/devices.md, web/features/devices* | DeviceInfo、devices | 身份、在线、归档、合并拆分、详情和批量 | 设备状态、别名、峰值、告警与地址证据 | 1373595、825d3d8、d118c59、12dd3d7、85330fe、f1e784f、470445d | INTEGRATED |
| D01 | D | E | A02 | daemon/analytics*, contracts/analytics.md, web/features/analytics* | History、analytics | 同期、图、排行、热力、分位、预测及导出 | 历法、覆盖、分位、导出和并发选择 | 7b6c9d1、c767fca、aac2be6、211f179、52efd50、504e684 | INTEGRATED |
| E01 | E | C、G | A02 | daemon/quality*, contracts/quality.md, web/features/quality* | Telemetry、quality | 主动和被动监控、故障诊断及可选测速 | J07、探测超时及隐私回归 | 68b0b77、5409fbd、0593feb、62d1520、373cccd | INTEGRATED |
| F01 | F | RF | A01 | daemon/history.go, store.go, storage*, contracts/storage.md | History、Store、storage | 分层、快照、容量、旧数据、备份与故障恢复 | F03 分片重试、小时边界、时钟回退 | eed1090、88e6578、489180f、7d2b892、6ee3425、128425d、70953bd、3a94714、7abb91e、92e2802、ee80227 | INTEGRATED |
| G01 | G | H、E | A02 | daemon/alert*, contracts/alerts.md, web/features/alerts* | signals、events、alerts | 规则与生命周期、六种通知、隐私 | 阈值、去重、合并成员与通知边界 | 528d138、44c836f、7ce8bd0、6700183、7d5c6d3 | INTEGRATED |
| H01 | H | G | A02 | daemon/integration*, contracts/integrations.md, web/features/integrations* | signals、events、integrations | Prometheus、MQTT、HA、Nikki、InfluxDB、Webhook | 四路传输、清单与事件回归 | c35f369、43f313d、85853f8、0701b00 | INTEGRATED |
| I01 | I | RA | A01 | web 顶层、tools/build-web.mjs、tests/shell* | ctx、导航、图表 | 仪表盘、偏好、可访问性和旧交互 | 浏览器原版交互与 shell 通过 | 7b54359、fb6effa、856000e、e82b5dc、315c057、a25add6、008741e | INTEGRATED |
| I02 | I、主协调者 | RA | A02,F01,I01 | web/features/settings*, web/api.js | settings、配置 API | 存储与系统设置、危险操作保护 | 设置页 8 项回归 | 5e3d1c6、7f686ce | INTEGRATED |
| J01 | J | 主协调者 | A01 | tools 打包、安装与隔离脚本、tests/package* | APK、procd | 独立环境打包、安装与回退 | 双架构 APK/IPK、1.1.0-r3 隔离重建 | 999a114、fcff179、2727222、8ff028e、c1fd760 | INTEGRATED |
| J02 | 主协调者 | J | A02 | daemon/bench*, tests/platform*, tools/preview.mjs | 负载与跨模块测试 | 真实调用、故障、性能、界面 | 304 个布局、304 次 axe、10 组操作 | a72b7c1、b480298、16a39a0、2836012、cee585d、69a738b | INTEGRATED |
| J03 | 交叉复核组 | 主协调者 | 全部实现 | 审查记录、回归用例 | 全部接口 | 复验 Critical、High 及整体验收 | 七份分域记录、r2 和 r3 复核，见 REVIEWS.md 和关联回归用例 | 2219103、5e3d1c6、3c6c7aa、56b3c90、e07f961、21ea125、e9de6ff、018cbd9、057b485、45edbb0 | INTEGRATED |
| K01 | 主协调者 | J | 全部实现 | 根目录文档、docs | 安装、API 和运维 | 版本、证据和局限与源码一致 | 架构、迁移、版本、限制与发布包核验，见 K11 至 K16 | 868c7ab、9a977a7、e5fb92c、36ea5fc、cb30b97、193972a | INTEGRATED |
| A03 | 主协调者 | RF | A02,F01 | daemon/runtime_storage*, daemon/main.go | storage、system、采样 | 异步落盘、备份、恢复和限额、热配置 | 恢复边界、延迟挂载和备份身份竞态三轮通过 | 6742ce0、e9de6ff、f754558、74f5e28 | INTEGRATED |
| J04 | J | B、主协调者 | B01 | tests/router-network*, contracts/router-network.md | 网络虚拟机 | 真实内核双栈流量及转发验证 | 四台隔离客机双栈、VLAN、回流与接口重建通过 | fa32299 | INTEGRATED |
| J05 | RA | 主协调者 | A02,F01 | daemon/scale_test.go, tools/scale-benchmark.sh, contracts/scale.md | 基准 | 四种设备数、分位和并发 | contracts/scale.md 初测 | 2cb0fc1 | INTEGRATED |
| J06 | J | 主协调者 | A02,J01 | tests/router-lifecycle.py | LuCI、procd、UCI、apk | 安装、身份、重启、外部挂载及旧档回滚 | 128 MB 虚拟机真实升级及降级通过 | 20afac5、5bfa2f4 | INTEGRATED |
| J07 | E | 主协调者 | E01,J01 | tests/router-quality* | 主动探测与测速 | 隔离系统五种目标启停及双向限流 | 回环故障和 4 MiB 双向测速 | 065b95e | INTEGRATED |
| J08 | D、G | 主协调者 | C01,D01,E01,G01 | 组合复现目录 | 设备、告警、质量、历史 | 主视图、详情、探测与告警一致 | 独立服务与 Chrome 复现 | 4e1e3bb | INTEGRATED |
| J09 | RA | 主协调者 | A02 | 隔离复核目录 | rpcd、LuCI 传输 | 多档规模响应上限和超时 | 分块、半关闭和请求期限通过 | 8219a40、4535358、4296302、689622a | INTEGRATED |
| J10 | RF | 主协调者 | F01,A03 | 隔离复核目录 | 容量和保留策略 | 检查长期可用性和安全降级 | 日档、回绕和损坏重试复验 | 16cc2f8、6559365 | INTEGRATED |
| F04 | F、主协调者 | RF | A03 | daemon/runtime_migration* | origin.json、原档保护 | 混合目录、回执、恢复顺序、回滚分歧 | 混合档、合法空目录与日志回放通过 | 1770459、3e8bde2、c13d306、da7861e | INTEGRATED |
| A04 | 主协调者 | D | F01,C01 | daemon/history.go、dashboard_precision_test.go | orderedTiers、逻辑设备 | 逐成员切片，无发现证据不进排行 | 513 台退化时仅计发现后的空闲覆盖 | 4a34f4f、a40d202、e9f6a0f、990c02e、f785a7f | INTEGRATED |
| B02 | B | RF | B01 | web/features/diagnostics*、services* | traffic | 有符号趋势可读、可分页 | 负差异、断点、分页和暗色切换 | a7a46c7 | INTEGRATED |
| C02 | C | D | C01,I03 | daemon/device*、web/features/devices* | devices、ctx | 速率分母、生命周期、写后更新和紧凑布局 | 写后刷新、合并和拆分 | a384968、f9482b5、8d42551 | INTEGRATED |
| D02 | D | C | A04,D01 | daemon/analytics*、web/features/analytics* | orderedTiers | 覆盖保护帧并支持长时段热力图 | 保护帧与长时段报告 | 13dd5f8、9a27237 | INTEGRATED |
| E02 | E | G | E01 | daemon/quality*、web/features/quality* | signals | 探测与采集交错、重拨累计 | 故障信号与多 WAN 重拨计数 | 51b289f、8ba4ef7 | INTEGRATED |
| G02 | G | H | A04,G01 | daemon/alert*、web/features/alerts* | orderedTiers、notify | 保护帧与可扩展通知 | 合并成员、周期与扩展接口 | 1471584、416902c、669a079 | INTEGRATED |
| H02 | H | RA | H01 | daemon/integration*、web/features/integrations* | MQTT 快照 | 清理确认与恢复边界 | 同代理恢复通过，跨会话归 H03 | 29567c9、6999915 | INTEGRATED |
| I03 | I | D | I01 | web 顶层、tests/shell* | ctx | 暂停时刷新逻辑身份和区间 | 选点、隐藏窗口与设备上下文 | ffad49b、41a6228、629a8bb | INTEGRATED |
| I04 | J | RA | I02,A03 | web/features/settings* | ref、jobId | 目录切换和异步任务反馈 | 任务反馈通过，同名替换归 I06 | 4b2e3d0 | INTEGRATED |
| A05 | 主协调者 | RA | A02 | daemon/api.go、runtime_config.go、web/api.js | revision、SampleInterval | 保护凭据与过期写入 | 配置往返及错序、过期写入 | d17507a、18a9771、50e47ac、62671e4 | INTEGRATED |
| B03 | B | E | B02,A05 | daemon/traffic*、sampler、netdev、diagnostics* | WANState、SampleInterval | 重拨只计一次、缺失状态未知 | 集成竞态与覆盖率边界 | 42b1449、6926082 | INTEGRATED |
| C03 | C | B | C02 | daemon/device*、web/features/devices* | devices.detail | 焦点、Unicode、合并曲线 | 18 项设备页面测试 | 3246f0c、2f8835c、575345c | INTEGRATED |
| D03 | D | RA | D02 | daemon/analytics* | orderedTiers | 大预算可查询 | 551100 读数可分析 | caa0ee3 | INTEGRATED |
| D04 | D | I | D02 | web/features/analytics* | 热力图 | 窄屏无不可达单元格 | 192 组合复查 | e086c9d | INTEGRATED |
| D05 | D | C | D04 | daemon/analytics*、web/features/analytics* | report | 刷新乱序、首次发现、日期边界 | 18 项浏览器测试和竞态检查 | 5588a73、1f071ba | INTEGRATED |
| E03 | E | G | E02,A05 | daemon/quality*、web/features/quality* | quality | 历史探测与时效正确 | 五种探测、过期信号、2048 条快照 | c8511f6、46f70df | INTEGRATED |
| G03 | G | H | G02,A05 | daemon/alert*、web/features/alerts* | alerts | 隔离通知，按目的地确认恢复 | 44 项告警、3 组页面测试 | e81e154、c0152b3、3063836 | INTEGRATED |
| H03 | H | RA | H02,A05 | daemon/integration*、web/features/integrations* | confirmCleanup | 旧表单及满额不得发送 | 双 MQTT 代理和上限预检 | 074e60e、6739c35 | INTEGRATED |
| I05 | I | D | I03 | web/app.js、tests/shell-browser.mjs | invalidateHistory | 暂停导航与写后数据一致 | 外壳和真实合并拆分通过 | b9e8a71、338e1f1 | INTEGRATED |
| I06 | 主协调者 | RA | I04,A05 | web/features/settings*、tests/platform-actions.mjs | revision、ref | 重新选择、阻止跨目录写入 | 16 项设置和双会话真实备份操作 | a55375f、16a39a0 | INTEGRATED |
| F05 | F | RF | F04 | daemon/store.go、storage*、history.go | 层级文件与容量 | 隔离损坏、容量与峰值 | 首轮故障注入通过，重试归 F07 | 16cc2f8 | INTEGRATED |
| F06 | F、主协调者 | RF | F05 | daemon/runtime_migration*、storage_dir.go、store.go、storage_backup.go | 迁移凭证 | 兼容混合档与合法清空 | F06 回放、日档与迁移测试 | da7861e | INTEGRATED |
| F07 | F | RF | F06,J10 | daemon/store.go、storage_dir.go、storage_codec.go、history.go 老化 | 重建、配额、版本 | 隔离重试、前向保护和跨层保留 | R9 和 R12 故障及缩容复验通过 | 6559365 | INTEGRATED |
| A06 | 主协调者 | RF | F06,A03 | daemon/runtime_storage.go、storage_backup.go、storage_recovery_test.go | ref、状态、恢复 | 原地替换被拒、延迟挂载不漏计、备份失败可追踪 | 恢复、挂载延迟与目录替换复验 | cc88d01、191060f、0a464de、a80e148 | INTEGRATED |
| J11 | J | B | J09 | tests/router-transport* | LuCI | 128 和 256 MiB 真实请求 | 1 MiB 回退失败已复现 | d0796f7 | INTEGRATED |
| J12 | J | RA | J11 | daemon/rpc_chunks*、api.go rpcPlugin、wrtflow.uc、tests/router-transport* | cursor | 2 MiB 一次只读查询，禁止重放 | 中间包两档客机 48 次逐字节对照 | 93ff894、19512f6、202e230 | INTEGRATED |
| J13 | I | 主协调者 | J02 | tools/browser-benchmark.mjs、contracts/browser-benchmark.md | livePreview | 四个规模单页和并发性能 | 单点误判归 J16 | cd03f66 | INTEGRATED |
| J14 | J | B | J12,J04 | tests/router-network*、tests/router-transport* | 隔离网络 | 核对业务数据和卸载、内存证据 | 双 WAN、载波与卸载实测，9 条负例，J17 补强 | b8265e9、d89a4b8 | INTEGRATED |
| H04 | H | RA | J09 | daemon/integration* | Prometheus | 指标读取按期限取消 | 写锁与查询超时验证 | 327929a | INTEGRATED |
| A07 | 主协调者 | RF | A06 | daemon/runtime_storage.go | 目录身份 | 备份路径不可被替换 | 独立插拔与换盘测试 | 84c7a14 | INTEGRATED |
| A08 | 主协调者 | RA | A05 | daemon/api.go、web/api.js | revision | 危险操作及敏感读取保护 | 双标签与在途撤权复测 | 2f07151、33e623c、f607969 | INTEGRATED |
| A09 | 主协调者 | RF | A07,F07 | daemon/storage_{backup,capacity_test}.go、runtime_storage.go | 扫描容量 | 备份及回滚临时目录容量预留 | 13 条边界用例通过 | c518f15、65d373f | INTEGRATED |
| A10 | 主协调者 | RA | J13 | daemon/api*.go | 并发读取 | 配额内吸收并发打开请求 | 12 轮并发与 40 次实际导航通过 | 5e810b0 | INTEGRATED |
| B04 | B | E | B03 | daemon/traffic*、web/features/diagnostics* | service | 自动发现与未知状态 | 停用规则和接口复核 | 0cc193c | INTEGRATED |
| B05 | B | G | B04 | daemon/traffic*、web/features/diagnostics* | service | 异常停用项隔离与过期状态 | 前端和后端专项验证 | f8ca076 | INTEGRATED |
| C04 | C | B | C03 | daemon/device*、web/features/devices* | expected | 合并草稿与并发编辑冲突 | 512 台双页、两次独立登录 | 654d217 | INTEGRATED |
| C05 | C | B | C04 | daemon/device*、web/features/devices* | deviceRecord | 保存期间的输入保护和回拨 | 回执保护和回拨用例，丢包另见 C06 | 499bbe8 | INTEGRATED |
| D06 | D | C | D05 | daemon/analytics*、web/features/analytics* | First | 日历、覆盖与缺测 | 28 项后端与 27 项前端复验 | fbbaaff | INTEGRATED |
| D07 | D | C | D06,I07 | web/features/analytics* | explicitRange | 午夜回拨、暂停、迟到响应 | 与诊断共 35 项专项检查 | 513afe1 | INTEGRATED |
| E04 | E | G | E03 | daemon/quality*、web/features/quality* | wan.down | 重拨与短时未知转换 | 五种探测和旧目标保护 | 52cfb98、53739d2 | INTEGRATED |
| E05 | E | G | E04 | daemon/quality*、web/features/quality* | summary | 断线次数及测速草稿 | 质量告警、旧版编辑器和断网计数回归 | 1dc9b51 | INTEGRATED |
| F08 | F | RF | F07 | daemon/store*、storage*、runtime_migration.go | manifest | 混合日档与备份冲突检查 | 来源重合与旧凭证恢复验证 | e192b84 | INTEGRATED |
| F09 | F | RF | F08 | daemon/store*、storage*、runtime_migration.go | 来源集合 | 过期清理、冷启动隔离 | 61 个专项测试与容量回归 | 57086c2 | INTEGRATED |
| F10 | F | D | F09,A04 | daemon/store*、dashboard*、sampler.go、analytics.go | 物理发现证据 | 首次发现不随活跃时间漂移 | 513 台目录溢出与冷启动，压缩切片见 F12 | b957acf | INTEGRATED |
| G04 | G | H | G03 | daemon/alert*、web/features/alerts* | revision | 通知配置切换时保护目标 | 在途配置更换、确认和冷却 | be7be72 | INTEGRATED |
| G05 | G | H | G04 | daemon/alert*、web/features/alerts* | incidentRef | 防止旧确认落到新实例 | 双会话、脱敏及重启复测 | 8c0b836 | INTEGRATED |
| H05 | H | RA | H04 | daemon/integration* | metricSnapshot | 取消等待及一次读取信号 | 真实套接字和冷启动竞态 | 62e98a4 | INTEGRATED |
| I07 | I | D | I05 | web/app.js、host.js | invalidateHistory | 导航、暂停和导出一致 | 合并拆分及隐私模式复测 | b660e6f | INTEGRATED |
| I08 | 主协调者 | RA | J02 | web/style.css | responsive | 窄屏触控与文字完整 | 304 个布局和 304 次 axe 检查 | 63ea133、69a738b | INTEGRATED |
| I09 | I | D | I07,D07 | web/app.js、host.js、tests/shell* | explicitRange | 写入进行中切换隐私不放行旧导出 | 跨页面旧时段导出保护，跨标签见 I10 | 9157087 | INTEGRATED |
| J15 | J | RA | J12,J14 | daemon/rpc_chunks*、api.go、wrtflow.uc、tests/router-transport* | authsession | 跨会话续读、断管配额 | 256 MiB 两次登录，八个分块回查 | 8ab9a61 | INTEGRATED |
| J16 | I | B | J13 | tools/browser-benchmark.mjs、package.json | livePreview | 可见内容与单点图、超时诊断 | 两轮 40 个客户端均通过 | 74e3a71 | INTEGRATED |
| J17 | J | H | J14,J15 | tests/router-* | 隔离网络 | 校验覆盖、总量和分块上限 | 宿主检查，业务输入边界见 J20 | 523b7fd | INTEGRATED |
| K03 | C、主协调者 | H | A08,C04 | API.md | RPC | 接口实例及权限、版本保护 | 30 个方法及 12 例 JS，含提交状态与采样口径 | d93167f、0bd87b6、97f50b5 | INTEGRATED |
| K04 | E、主协调者 | B | I07 | USER_GUIDE.md | 用户操作 | 实际选项和任务步骤 | 对照设置与验证器 | d93167f | INTEGRATED |
| K05 | RF | J | F08 | MIGRATION.md | 迁移 | 离线保护与回滚 | 目录、配置和 1.x 原件离线保护，K06 补强 | d091033 | INTEGRATED |
| A11 | 主协调者 | RA | A10 | daemon/api*、runtime* | reader slots | 取消超时请求并唤醒排队读者 | 唤醒、同步失败及 CLI 消息边界 | 1abddc7、0bd87b6 | INTEGRATED |
| A12 | 主协调者 | RA | A11 | daemon/system*、web/features/settings*、总览 | historyUsage | 迁移建议与生效配置可见 | 两种迁移异常、三档预算与隐私复验 | c6cbde8、ed1ef0a | INTEGRATED |
| A13 | 主协调者 | RA | A12 | daemon/system*、API.md | reservedFrames | 归档后立即扣减等待帧 | 存档前后实际状态 1→0 | 97f50b5 | INTEGRATED |
| B06 | B | G | B05 | daemon/traffic* | UCI redirect | 缺少、无效、空白与停止配置区分 | 组合测试，大小写修订见 B07 | 2e98a7b | INTEGRATED |
| B07 | B | G | B06 | daemon/traffic* | UCI redirect | 字段名精确匹配，异常协议数组及重复项受限 | 294 组字段组合和异常数组复测 | 2f55843 | INTEGRATED |
| C06 | C | J | C05 | daemon/device*、web/features/devices* | revision | 丢回执保留草稿、回拨立即失效 | 512 台设备双页编辑及查询回拨 | 04cb9b3 | INTEGRATED |
| C07 | C | D | C06,F13 | daemon/device_presence.go、device_discovery_test.go | Entity.First | 历史信号提前首次发现，不延长活动 | 成员合并、拆分、重启和空闲覆盖 | da91f3d | INTEGRATED |
| E06 | E | G | E05 | daemon/quality* | wan.down | 配置切换不产生虚假离线 | 三出口组合与同名断线、旧配置测速复验 | ab1f3f5 | INTEGRATED |
| F11 | F | RF | F09,F10 | daemon/store*、storage*、runtime_migration* | isolation | 隔离最后一份坏档、中断配额清理后可重启 | 连续重启、同路径替换及容量边界 | 831ce5d | INTEGRATED |
| F12 | H | D | F10,C07 | daemon/history.go 查询、dashboard、analytics、device_history、alert_metrics | counterStart | 压缩帧不把流量分到发现前 | 第 4、95、366 天，物理切分后字节守恒 | 53d857b | INTEGRATED |
| F13 | B | D | F10 | daemon/sampler.go、history.go 采样 | deviceRefs | 优先实测，满额时保留活动列 | 实体上限与引用索引，零计数列不淘汰 | 78df3e5 | INTEGRATED |
| I10 | I、主协调者 | D | I09,C06 | web/app.js、host.js、analytics.js、tests/shell-history.mjs | historyRevision | 跨标签禁止旧报表及未决批量写入的导出 | 成功、回执丢失、未确认与 130 台批量用例 | 00c4625 | INTEGRATED |
| J18 | I | B | J16 | tools/browser-benchmark.mjs、tests/browser-benchmark.mjs | firstChartMs | 校验在线数和排行的真实呈现 | 排行榜与在线数反例，隐藏数字见 J22 | 8977394 | INTEGRATED |
| J19 | E | RF | J07 | tests/router-quality* | 质量客机 | 按归档输入构造可复验镜像 | 无网卡 Linux 客机及旧版本拒绝 | 9956789 | INTEGRATED |
| J20 | J | H | J17 | tests/router-network*、router-transport* | 真实安装包传输 | 校验逐设备归属、分母、上传与续读 | 14 个宿主测试、16 正常及 52 个变异 | 45a06b6 | INTEGRATED |
| J21 | E | G | J19 | tests/router-quality* | 质量客机 | 端点请求计数、时序和事件完整 | 17 项反例，30 个历史桶、4 MiB 双向 | 130e202 | INTEGRATED |
| J22 | 主协调者 | RA | J18 | tools/browser-benchmark.mjs、tests/browser-benchmark.mjs | onlineVisible | 隐藏文字和零字号不能通过基准 | 7 个首屏可见性及异常用例 | 0de36c9、81160e4 | INTEGRATED |
| J23 | I | 主协调者 | J02 | tests/platform-contrast.mjs、platform-browser.mjs | axe | 核对待复核节点与颜色 | 304 布局，14704 项补查及键盘复验 | 0215740、82e2baf | INTEGRATED |
| J24 | 主协调者 | J | J20,J21,J22 | tools/verify.sh、package.json、reports | 宿主与客机 | 运行全量回归和基准，保留可追溯结果 | r3 守护程序 616 项、网页 199 项、304 组布局及双架构生命周期，详见 TEST_REPORT.md | 27ed7e0、4340395、348584e、e82fcc4、561be8f、eed72c0、b84629a、f0935fa、a717aeb、22171ce | INTEGRATED |
| K06 | 主协调者 | J | K05 | MIGRATION.md | UCI 和历史目录 | 配置无法读取时保护旧档 | 13 个脚本块和 12 个异常用例 | eb4be0e | INTEGRATED |
| K07 | F | 主协调者 | A13,F11 | ARCHITECTURE.md | 架构 | 记录运行链路、容量和权限 | 逐项核对各模块、归档与版本契约 | 03def9d | INTEGRATED |
| K08 | E | 主协调者 | E06 | KNOWN_LIMITATIONS.md | 产品边界 | 区分功能、默认值和实机限制 | 核对默认值、探测及第三方依赖与上限 | 03def9d | INTEGRATED |
| K09 | C | 主协调者 | A08,G05 | 独立审查副本 | 权限 | 撤权和旧版本跨模块复核 | 双会话撤权、已生效写入及令牌校验 | 9cfd05d、b218db7 | INTEGRATED |
| K10 | B | 主协调者 | K03,K04 | 独立审查副本 | 用户与接口说明 | 核查指南和文档实际行为 | 核对服务端配置、范围、时间窗、告警权限 | 03def9d | INTEGRATED |
| F02 | F | RF | F01 | daemon/store*、storage* | 冷热分片 | 高密度小时可分片、慢盘可重试 | 超大小时与写入边界 | 86f9950、daccdc2 | INTEGRATED |
| F03 | F | RF | F02 | daemon/store*、storage* | 分片持久化 | 重放期间不可漏计或重复 | 2410 字节与 605 秒、目录不同步和回拨 | 56b3c90、e69259c、7c85271、ee80227、363decd | INTEGRATED |
| A14 | 主协调者 | RA | A13 | web/features/settings* | reservedFrames | 异步任务结束刷新保护帧计数 | 成功、失败后重试 | 2546600 | INTEGRATED |
| A15 | 主协调者 | RA | A11 | daemon/runtime_config* | null 语义 | 拒绝空标量或版本覆盖设置 | 错误类型与更新原子性 | 3d69f36 | INTEGRATED |
| A16 | 主协调者 | C | A15 | web/features/settings* | 配置回执 | 区分已提交与同步未确认 | 多标签与目录故障、隐私权限 | 477969f | INTEGRATED |
| B08 | B | G | B07 | daemon/traffic_services.go、traffic_redirect_test.go | redirect | 协议拆分前只校验一次公共字段 | TestTrafficB08SharedFields 和别名边界 | 94543c9 | INTEGRATED |
| B09 | B | D | B08,F12 | daemon/traffic.go、traffic_physical_test.go | difference | 按逐设备首次发现时间校准有符号差额 | TestTrafficPhysical 四组裁剪重载 | 5bae28a | INTEGRATED |
| B10 | B | G | B08 | daemon/traffic_services.go、traffic_redirect_test.go | redirect | 受限协议解析和临时内存 | 异常数组与协议预算 | 6e25e5a | INTEGRATED |
| B11 | B | G | B10 | daemon/traffic_services.go、traffic_redirect_test.go | redirect | 转义协议缓存饱和仍受限 | 两组极端转义均少于 200 次分配 | fd70f25 | INTEGRATED |
| C08 | C | D | C07 | daemon/device*、dashboard、system、platform、web/features/devices* | 状态与编辑 | 失败后留草稿、回拨不延用未来状态 | 512 台双页编辑及 TestDeviceRollbackVisibility | a9d71ea | INTEGRATED |
| F14 | F | RF | F11 | daemon/storage_conflict*、runtime_*、storage_f14* | 冲突隔离 | 仅隔离已确认损坏段、重启可恢复 | 中断、并发、队列与整段拒绝 | c67837f | INTEGRATED |
| F15 | H | D | F12 | daemon/history.go、history_retention_evidence* | 保留切片 | 保留首次发现后的物理字节 | 五档裁剪，501 字节回归 | 2db63c5 | INTEGRATED |
| F16 | H | D | F15 | daemon/history.go、sampler.go、history_retention_live* | 实体引用 | 稀疏帧和保护段仍引用时保留证据 | 重载和在线视图字节守恒 | 9d3b863 | INTEGRATED |
| F17 | F | RF | F14 | daemon/storage_conflict*、runtime_migration.go、storage_f17* | 按日冲突 | 多日损坏可分步恢复 | 缩限故障和跨日冷启动 | 7221937 | INTEGRATED |
| F18 | F | RF | F17 | daemon/storage_codec.go、store.go、storage_f18* | 格式版本 | 损坏字段先于版本时保护原件 | v1、v2、未来版、嵌套版两次冷启 | dab7f26 | INTEGRATED |
| I11 | I | D | I10 | web/app.js、analytics.js、tests/shell-history* | 写入标记 | 配额耗尽时跨页导出仍安全 | 8 组广播、配额与未回复回归 | 9f705da | INTEGRATED |
| I12 | I、G | C | A16 | web/features/config-feedback*、各编辑器、alerts* | 已应用回执 | 未知写盘状态不重放动作或通知 | 五编辑器目录同步和告警动作 | 9cfd05d、b218db7 | INTEGRATED |
| I13 | D、I | 主协调者 | I08,J23 | web/features/analytics*、settings*、tests/platform* | 热图和恢复 | 缺测标记、焦点、单位换行、恢复范围 | 304 项布局、热图色块与键盘点读 | dcd2030、f0d263d、82e2baf | INTEGRATED |
| J25 | J | H | J20 | daemon/browser_fixture_test.go、tests/router-transport* | 夹具身份 | 跨桶保留最早证据、逐键校验 | 200、500 台逐项对照 | dd795b2 | INTEGRATED |
| J26 | 主协调者 | I | J25 | tests/router-http-client.go、router-transport-http.py | HTTP 并发 | 区分宿主转发和客机回环 | 双转发与回环各 16 次，单端口见 J33 | 062ad59 | INTEGRATED |
| J27 | J | H | J25 | daemon/browser_fixture_test.go、tests/router-transport* | 冻结历史 | 并发读同一摘要且保留动态负例 | 固定与动态快照分组通过 | 19441b0 | INTEGRATED |
| J28 | 主协调者 | I | J26 | tests/router-{http-client,lifecycle,transport-http}* | 响应校验 | 拒绝带错误媒体类型的 LuCI 响应 | JSON、媒体类型与序列校验 | 1ec6294 | INTEGRATED |
| J29 | 主协调者 | I | J28 | tests/router-{http-client,lifecycle,transport-http}* | 总期限 | 拒绝截断静态资源与分段慢响应 | 静态 5.003 秒、业务 22.010 秒超时 | 55a9bb5 | INTEGRATED |
| J30 | 主协调者 | E | J24 | tools/{legacy-package.sh,router-inputs.py,verify.sh} | 旧包和固件 | 重建双架构原包并预检输入 | 旧包和固件双架构通过 | 4393609、348584e | INTEGRATED |
| J31 | 主协调者 | RA | J27 | tests/router-transport*.py | 进程身份 | 分开判定 VmHWM 回退与进程更换 | 28 KiB、1 KiB、身份替换及回升用例 | b8b85ee | INTEGRATED |
| J32 | 主协调者 | E | J30 | tools/router-inputs.py、tests/router-inputs.py | 包元数据 | 拒绝错版、错架构和损坏头部 | 两套输入各 18 个负例及正例 | 28c4377 | INTEGRATED |
| J33 | 主协调者 | D | J29 | tests/router-host-queue* | 单端口对照 | 保持严格退出并清理异常进程组 | 监听队列 1 并发 8/16 失败、16 全通过，两个异常对照通过 | 1bf454e、5b60d11 | INTEGRATED |
| B12 | B | H、主协调者 | B09 | daemon/traffic*、web/features/diagnostics* | commonWAN | 共同分母、未知与分族可见性 | 共同覆盖、缺失分母、按方向有符号差异 | 9d0c2c2、e02308f | INTEGRATED |
| J34 | J | RF、主协调者 | J30,J32 | tests/router-minor* | 2.x 覆盖升级 | 1.x 历史不变，r1 可升级回退 | 两个架构真实 APK 往返保留基线 | 3142a0e | INTEGRATED |
| J35 | 主协调者 | F | J24 | package/VERSION、制包脚本、测试入口 | r2 | 所有校验入口与制包修订一致 | 两轮制包一致并完成隔离安装回退 | b431053 | INTEGRATED |
| A17 | 主协调者 | B、G | A02 | daemon/system_evidence*、system*、main.go | 系统时间与启动身份 | 内核证据和单调时间分开，重启只记一次 | 中断、非法游标、回拨、启动告警 | 9f28fa7、01dc186、5495182、746e161、85c2150、3616924、7ce94ae | INTEGRATED |
| A18 | 主协调者 | D、RA | A17 | daemon/api*、CONTRACTS.md | dashboard.events | 按查询区间裁剪事件，不在物理历史中混入事件 | 12 个实际下载、事件和时间边界 | 5133498、fd24827 | INTEGRATED |
| A19 | 主协调者 | RF、B | A16 | CONTRACTS.md、contracts/traffic.md | r2 观测与展示契约 | 固定证据语义、兼容边界和未知值 | 消费方交叉核对与回退测试 | edd5172、6195a1b、9d0c2c2、b868efc | INTEGRATED |
| A20 | 主协调者 | RA、E | C14,F21 | daemon/runtime_projection*、runtime_config.go | 主档摘要与补充记录 | 失效扩展不替换、破坏或隔离有效主档 | 缺失、摘要错误、陈旧、撤销、隔离均通过 | 91fd926 | INTEGRATED |
| A21 | 主协调者 | RA、E | A20 | daemon/runtime_config.go、runtime_projection_test.go | 持久化去重 | 免写前检查文件，安全恢复丢失或损坏的档案 | 双文件删除、截断、等长改动和链接共 8 个反例 | 693efd1 | INTEGRATED |
| A22 | 主协调者 | G | A17 | daemon/runtime_config.go、system_evidence* | 持久化事件游标 | 本次启动告警不扩大前次重启凭据上限 | 新服务加载实际损坏记录、临界偏移复验 | 7ce94ae | INTEGRATED |
| B13 | B | H、J | B11 | daemon/traffic_counter.go、traffic_default_counter* | 计数器上限 | 未知位宽也拒绝异常跳增 | 未知位宽、热更新及上限反例 | d7693fb | INTEGRATED |
| B14 | B | J、主协调者 | B13 | daemon/traffic_counter.go、sampler.go、main.go、traffic_hot* | 时间与位宽变化 | 保留调度边界，切换位宽重建基线 | 间隔变化、16 秒取整上限与热切换 | 374fa97 | INTEGRATED |
| C09 | C | F | C08 | daemon/device*、web/features/devices* | lastOnline 和连接数量 | 区分最后出现、最后在线及连接截断 | 地址重现、未知、截断和时间回拨 | 46fb808 | INTEGRATED |
| C10 | C | I | C09 | daemon/device*、web/panels.js | profile.icon | 当前所有者图标展示与隐私遮蔽 | 合并、拆分与匿名端到端 | 3462f14 | INTEGRATED |
| C11 | I | 主协调者 | C10 | 独立设备审查归档 | 图标与地址视图 | 复现设备映射和匿名状态问题 | 原始复核及 C12 关闭记录 | 3462f14、cb59f1b | INTEGRATED |
| C12 | C | F | C11 | daemon/device*、web/features/devices* | 地址共存与归档 | 恢复回拨快照，区分并存与重新分配 | IPv6 并存、匿名图标和两轮恢复 | cb59f1b | INTEGRATED |
| C13 | C | RA | C12 | daemon/device* | 地址共享的时钟回拨 | 丢弃未来变化并恢复已知成员 | 16 条时间线，越界反例在 C15 关闭 | c412e6d | INTEGRATED |
| C14 | C | RA | C13,A19 | daemon/device_projection* | splitDeviceState、joinDeviceState | 私有主档可供 r1 解码 | 实际 r1 读取 512 份档案与 256 个从属关系 | afc58fb | INTEGRATED |
| C15 | C | H | C14 | daemon/device.go、device_shared_limit_test.go | 共享变化压缩 | 保留首次即共享的状态 | 第 5 次变化后回拨及重启 | b48e1e2 | INTEGRATED |
| C16 | C | H | C15 | daemon/device.go、device_shared_limit_test.go | 共享变化边界 | 初始单地址也保留首次共享区间及最近变化 | 40 组跨状态反例，明确四次变化上限 | f8a579a | INTEGRATED |
| D08 | D | H、主协调者 | D07 | daemon/analytics*、web/features/analytics* | groups[].deviceIndexes | 同份报告展开分组，日历同期和导出一致 | 跨月、分组、列、时区与实际下载 | 4b2850e | INTEGRATED |
| D09 | D | 主协调者 | H06,I17 | 独立控制器和首页复核归档 | Mihomo、环图 | 检查空闲连接和点按 | H07 与首页交互验证 | 1fb558e、7460e16、3a31a2f | INTEGRATED |
| D10 | D | 主协调者 | I15 | 独立偏好审查归档 | 跨标签时间 | 复现已打开弹窗的偏好残留 | I21 补充回归 | 0664caf、0ed341c | INTEGRATED |
| D11 | D | 主协调者 | I15,C10 | 独立设备和时区审查归档 | 显示偏好 | 时间预算、隐私与图标一致 | 浏览器偏好及隐私切换 | ac0db19、cb59f1b、3462f14 | INTEGRATED |
| D12 | D | 主协调者 | A18 | 独立诊断审查归档 | 图表触摸与匿名 | 复现触摸选点漂移、图例映射错位 | 两条反例在 I22 复验 | 344e518、0d59495 | INTEGRATED |
| D13 | D | 主协调者 | A18,I19 | 独立浏览器下载审查归档 | 流量导出 | 事件不得进入流量 JSON | 3 视图 × 双主题 × 2 隐私状态 | d5ef55b | INTEGRATED |
| D14 | D | 主协调者 | I21,I22 | 独立多标签页审查归档 | 日期切换及帮助 | 复核时间同步、图例及帮助过期 | 33 项浏览器测试，跨页问题由 I23 关闭 | 0ed341c、0d59495、5f2f05d | INTEGRATED |
| E07 | E | RF、C | E06 | daemon/quality*、web/features/quality* | publicip 目标和 PPPoE | 区分接口、外部地址和端点历史 | IPv4/6、终端切换及协议判定 | ef7a175 | INTEGRATED |
| E08 | RF | 主协调者 | E07 | 独立质量审查归档 | 重拨与告警 | 复现协议切换误报并验证边界 | E09 实测及闭环复核 | ef7a175、3049efc | INTEGRATED |
| E09 | E | RF | E08 | daemon/quality* | 拨号前后证据 | 仅两端有 PPPoE 依据时确认 | DHCP 切换和多 WAN 测试 | 3049efc | INTEGRATED |
| E10 | E | RF | E09 | daemon/quality* | 延迟确认 | 缓存恢复后等待新读数，重拨只记一次 | 8 种场景，实际 Server、告警和质量页面 | 28826c3 | INTEGRATED |
| F19 | F | G | F18 | daemon/storage* | 归档追赶 | 补做逾期降采样并限制重试 | 跨日、过期分片与失败恢复 | fbc2806 | INTEGRATED |
| F20 | F | G | F19 | daemon/storage*、runtime_storage* | 冷启动降采样 | 启动补齐、单遍聚合轮换列 | 冷启动及轮换列基准 | 724076a | INTEGRATED |
| F21 | F | E | E10,A19 | daemon/quality_projection* | splitQualityState、joinQualityState | 保留 r1 可解码视图，分离历史端点 | 2048 个探测、3600 个重拨桶满载和 r1 回读 | afc58fb | INTEGRATED |
| F22 | F | E | F21 | daemon/quality_projection* | 重拨计数关联 | 拒绝与已有重拨明细矛盾的扩展计数 | 同秒两次重连及告警误报回归 | ebf1f7c | INTEGRATED |
| G06 | G | C | G05,E07 | daemon/alert*、web/features/alerts* | 基线、外网事件 | 呈现可追溯的基线及确认的外网变化 | 独立校时和事件反例 | b58ec96 | INTEGRATED |
| G07 | E | C | G06 | daemon/quality_alert_link_test.go | 探测到告警 | 双栈及 WAN 恢复接入真实告警链 | 本地 HTTPS 和多 WAN 模拟 | aa9d0d4 | INTEGRATED |
| G08 | G | C | G07 | daemon/alert* | 异常时间基线 | 时钟回拨后恢复采集判断并隐藏未来值 | 阈值、回拨及恢复专项 | c226da0 | INTEGRATED |
| H06 | H | D、主协调者 | H05 | daemon/integration* | 设备与代理状态 | 拒绝未来状态及异常连接数 | 快照字段和接口夹具 | 1fb558e | INTEGRATED |
| H07 | H | D、主协调者 | H06 | daemon/integration* | Mihomo 状态 | 处理空闲连接的真实表示并保留异常识别 | null、空集合及缺失字段 | 7460e16 | INTEGRATED |
| H08 | H | E | H07 | web/features/integrations* | MQTT 首次设置 | 同时说明明文、TLS 和 HA 发现条件 | 320px 及双主题浏览器首配 | dde34a0 | INTEGRATED |
| H09 | H | B | H08 | daemon/runtime_config.go、integration_username_test.go、web/features/integrations* | MQTT 掩码 | 读写隐藏用户名，更换地址禁止沿用旧身份 | 网关凭据、换址、清理及错误响应 | 49dee56 | INTEGRATED |
| H10 | H | B | H09 | web/features/integrations* | 删除确认 | 每次保存清理需要新确认，失败不复用 | 两个保存入口、只读、冲突及范围扩大 | edc809f | INTEGRATED |
| I14 | I | RA | I13 | web/chart*、tests/chart* | 多曲线 | 触摸、框选、键盘及导出 | 主图与移动手势离线测试 | 23257c6 | INTEGRATED |
| I15 | RA | D | I13 | web/lib.js、web/app.js、tests/preferences* | 本地偏好 | 公制二进制、速率和时区持久化 | 跨年和闰年、时区、储存配额 | ac0db19 | INTEGRATED |
| I16 | J | G | A17 | web/features/settings* | timeSync | 内核校时与精确容量边界 | 系统与设置回归 | 0652f78 | INTEGRATED |
| I17 | RF | D | I13 | web/panels*、tests/panels-r2.mjs | 扇区导航 | 从占比图进入详情，说明当前政策 | 触屏、键盘、缺测与隐私 | 3a31a2f | INTEGRATED |
| I18 | 主协调者 | D | I15,I16 | web、tests | 偏好消费 | 按需取实际采样设置，多页联动 | 实际刷新与时间格式校验 | 0664caf | INTEGRATED |
| I19 | RA | D | A18,I15 | web、tests/preferences* | 主图事件 | 重复小时保留偏移，窗口标记联动 | 多主题多视图导出 | d5ef55b | INTEGRATED |
| I20 | I | D | I14,I19 | web/chart*、tests/chart* | 图表点读 | 图例筛选后悬浮和断档事件一致 | 图例、缺失、指针导航 | 344e518 | INTEGRATED |
| I21 | RA | D | I18 | web/app.js、tests/preferences* | 偏好刷新 | 跨标签页重绘已打开弹窗 | 保持输入与导出值 | 0ed341c | INTEGRATED |
| I22 | I | D | I20 | web/chart*、tests/chart* | 图表缩放 | 同一时刻和匿名编号不漂移 | 检查点、鼠标和触摸缩放 | 0d59495 | INTEGRATED |
| I23 | I | D | I21 | web/app.js、tests/preferences* | 说明隐私 | 隐私切换时废弃旧读数 | 双向切换与迟到响应 | 5f2f05d | INTEGRATED |
| I24 | I | D | I22 | web/chart*、tests/chart* | SVG | 下载时过滤事件，页面保留可访问标记 | 浏览器验证原 SVG 和下载内容 | c671bb0 | INTEGRATED |
| J36 | J | RF | J34 | tests/router-minor* | 跨版证据 | 非零 WAN 数据和所有客机包摘要 | 真实包跨版回退 | bcea4cd | INTEGRATED |
| J37 | 主协调者 | G | J32 | tools/router-inputs.py、tests/router-inputs.py | APK 输入 | 拒绝截断和超限数据 | 构造不完整 ADB | fe612c9 | INTEGRATED |
| J38 | J | RF | J36 | tests/router-minor* | 回滚 | 保留设备地址，不遗留损坏状态 | r1 与 r2 往返 | 0c002d4 | INTEGRATED |
| J39 | G | 主协调者 | J37 | tools/router-inputs.py、tests/router-inputs.py | ADB 文件 | 逐项比对声明和实际文件内容 | 两组输入各 38 个负例 | aecd07f | INTEGRATED |
| J40 | 主协调者 | RF | H08 | tests/home-assistant.py、daemon/integration_mosquitto_test.go | MQTT Discovery | 隔离认证、发现、可用性、清理 | HA Core 与 Mosquitto 本地实测 | 12468c4 | INTEGRATED |
| J41 | RF | 主协调者 | J40 | tests/home-assistant.py、daemon/integration_mosquitto_test.go | 保留主题 | 逐条核对调度发布及清理 | 11、4、0 实体和 30、14、0 主题 | 0562fc3 | INTEGRATED |
| J42 | J | RF | J38 | tests/router-minor* | 私有投影 | 降级前验证压缩文件和配对摘要 | 解压和持久化反例 | bafe9ac | INTEGRATED |
| J43 | 主协调者 | RF | J41 | tests/home-assistant.py、daemon/integration_mosquitto_test.go | MQTT 周期 | 第二次定时发布必须有独立回执 | 隔离定时推送与撤销 | 2eb24d3 | INTEGRATED |
| J44 | J | RF | J42 | tests/router-minor* | 恢复 | 升级后重启服务并核对地址证据 | ARM64、x86_64 真实 r2 APK 通过 | b597c4d | INTEGRATED |
| A23 | 主协调者 | B、RA | B12 | CONTRACTS.md、daemon/traffic* | pppoeCarriers | 按逻辑外网验证承载选择和冲突行为 | 双 WAN、空配置、重名与冲突复验 | 054769b、fa9ca05、236e946、1606d48 | INTEGRATED |
| A24 | 主协调者 | RA、H | A23 | daemon/runtime_config.go、traffic_names_test.go | 计量映射和掩码 | 允许接口名和网络名与凭据字段同名 | 三类标识符及嵌套凭据复验 | 9ee56df | INTEGRATED |
| B15 | B | F、H、RA | B14,A23 | daemon/traffic_carrier*、sampler.go | WANState、WAN 汇总 | 冲突时保留独立计数，不得回用失效的下层索引 | 连续冲突、重建、恢复基线及双 WAN | 0ebf843、8b54e05、8c3f6b4 | INTEGRATED |
| B16 | F | B、H | B15 | daemon/traffic_compare*、traffic.go | traffic.diagnostics.pppoe | 双层对照取共同覆盖，方向不明时停用该行 | 空窗、阈值、LAN 方向和独立线路 | f4f927b、9c3af15 | INTEGRATED |
| B17 | H | C | B14 | daemon/relay*、sampler.go | relayRoute | 旧中继按最长直连前缀确定双向接口 | 重叠网段、同前缀、排除与回程 | fe5d0e8、6689376 | INTEGRATED |
| I25 | I | D | B16 | web/features/diagnostics* | pppoe、pppoeCarriers | 展示双层统计与选择，区分缺测和实测零 | 诊断页面与双主题编辑状态 | 46380d6、601fa91 | INTEGRATED |
| I26 | D | I、C | I23,B17 | web/app.js、tests/preferences.mjs | 统计说明 | 一次读取匹配和忽略的中继数量 | 旧快照替换、权限和隐私回归 | 035fd79、6e22799 | INTEGRATED |
| I27 | 主协调者 | G | G03 | web/features/alerts* | 渠道状态与 Telegram 会话 | 区分待保存状态与已生效配置 | 内置与扩展渠道、会话 ID 和网关掩码 | 4752b6d、79db599 | INTEGRATED |
| J45 | J | RF | J44 | tests/router-minor* | 跨版状态 | 分别从 r1 和 r2 升级 r3，重启并回退 | 双架构四条路径、16 项辅助检查 | 900cdb1、fe6b234 | INTEGRATED |
| J46 | E、主协调者 | J | B15,B16 | tests/router-pppoe*、tools/verify.sh | 双层计量与卸载 | 真实拨号验证五个窗口及撤销恢复 | 13 项辅助检查、三台客机、3840 次应答 | f0c72ee、1b8deb7、09772d4 | INTEGRATED |
| J47 | 主协调者 | E | J01 | tests/package.sh、tests/package-order.py、package/VERSION | 双格式制包 | 每个架构独立复建并拒绝另一架构的错误输入 | 独立目录逐字节比较和双向错误返回 | bcb65ae、583cecb、b84629a | INTEGRATED |
| K11 | 主协调者 | E、J、F、D、I | J45,J46,J47 | README*、TEST_MATRIX.md、TEST_REPORT.md、PERFORMANCE.md、reports | 测量与复现 | 核对验证条件、基准、版本及产物摘要 | 两档共 3200 次查询、480 次对照导航，另保留初测 | 4fe8c0e、24db154、f0935fa、a717aeb、22171ce、1090b49 | INTEGRATED |
| K12 | RA | B | A23 | API.md | 计量接口 | 选源与实际覆盖分离，记录兼容边界 | 对照 30 个方法及计量返回值 | 32096f8、1606d48 | INTEGRATED |
| K13 | RF | I | I25,I27 | USER_GUIDE.md | 用户操作 | 说明 PPPoE、Telegram、MQTT 配置及清理 | 界面消息与实际方法签名逐项比对 | 274b1ed、1606d48、c1bb158 | INTEGRATED |
| K14 | G | RA | J45 | MIGRATION.md、KNOWN_LIMITATIONS.md | 降级与恢复 | 记录扩展兼容、迁移空间与旧版本掩码边界 | 双架构换包并核验状态投影 | d930a8d、5079884、a717aeb | INTEGRATED |
| K15 | C | J | A22,B16 | ARCHITECTURE.md、DECISIONS.md | 状态与事件 | 确认数据摘要、事件恢复、汇总范围 | 静态核对计量、主档与版本封装 | 656f989、1606d48、5079884 | INTEGRATED |
| K16 | 主协调者 | J、RA | K11,J47 | README*、CHANGELOG.md、INTEGRATION.md、ROADMAP.md | v2.0.0 | 公开下载名与已验证的 2.0.0-r3 软件包一致 | 从 45edbb0 独立复建四份包并进行字节比对 | ec79f65、193972a | INTEGRATED |
| A25 | 主协调者 | RA | A24 | 七份治理文件 | traffic.diagnostics | 定义原始与 IP 共同覆盖、兼容与回退 | CONTRACTS.md、诊断 API 联测 | 0bdf58f、0b5d276 | INTEGRATED |
| B18 | B | 主协调者、RA | A25 | daemon/traffic_boundary*.go | pppoeBoundary | 只采集验证通过的独占 PPPoE IP 帧 | 双栈、会话、378 组短包组合、隔离 ICMP | 11b1328、bc50804 | INTEGRATED |
| B19 | 主协调者 | RA、B | A25 | daemon/netdev.go、relay.go、sampler.go、traffic_services.go、traffic_recon*.go、traffic.go | Meter、Frame、traffic.diagnostics | 本机承接、分层计量、共同区间与回退 | Go 竞态与 API、清理、重拨及读取时差反例 | 2a30334、6e5c962、8ab7611、66bee7b、75d777e、a459190、0c0e118 | INTEGRATED |
| I28 | I | 主协调者、D | A25 | web/features/diagnostics* | reconciliation | 同期差异、缺测和旧页面兼容 | 浏览器、明暗 320px、连续刷新焦点和旧档回退 | 78e3e53、5762b89、30aabd4 | INTEGRATED |
| J50 | J、D、主协调者 | B、J | A25 | tests/router-reconcile* | 三机隔离夹具 | 直连、本机、代理、卸载对照 | 10 项宿主测试、三机对照与自有表清理 | 00dbc97、efee342、21138a6、4d139ee、b8ed501、acc0479 | INTEGRATED |
| J51 | 主协调者 | J、RA | B18,B19,I28,J50 | package/VERSION、验证报告 | APK、ubus、LuCI | 独立审查、回归、备份、升级和真实同期比对 | 双架构升级回退、原盘与备份核验、实机同窗对账和冷加载 | b21210f、b8ed501、0b5d276 | INTEGRATED |
| B20 | 主协调者 | B、RA | B18,B19 | daemon/traffic_boundary*.go、traffic_recon*.go | IP 层短帧长度 | 核对内外两层长度，保留原始值，拒绝矛盾计数 | 单元反例、936 组规则复验、真实内核长度冲突和恢复 | 8dcfb61、a7681dd | INTEGRATED |
| J52 | J、主协调者 | 主协调者、B | J50,B20 | tests/router-reconcile* | PPPoE 客机 | 双重封装边界的 34 B 数据报在 54 B 入站记录下仍有 34 B 的有效计量 | 14 项宿主测试、两种异常后恢复及 12 组增量变异 | 4fcd2e4、7bd5e7c、782e513 | INTEGRATED |
| J53 | D、主协调者 | I、主协调者 | B20,J52 | tests/router-minor*、tools/verify.sh、package/VERSION、验证报告 | r2 与 r3 回退 | 归档兼容、双架构回退、实机共同覆盖 | 双架构升级、重启、回退通过。实机原始覆盖正常，出站导致 IP 缺测，已转 B21 修复 | 1667182、3c1c069、929d80b、4421fef | INTEGRATED |
| B21 | 主协调者 | RA、B | B20,J53 | daemon/traffic_boundary*.go、traffic_recon*test.go | 出站最小帧与 IP 声明 | 只识别 68/48 出站长度组合，保留其他异常拒绝和原始量 | 实机逐包比对，256 组新边界和 936 组既有边界复核，出站 68 B 计为 40 B IP | 7c3f2e7、0f83f26、2be1ce6 | INTEGRATED |
| J54 | J | 主协调者、B | B21,J52 | tests/router-reconcile*.py | 出站填充回放 | 观察真实内核的 40 B IP、48 B PPPoE 声明、68 B 发送包，原反例不变 | 隔离内核发送 68 B、接收 54 B、参考 IP 40 B。5 项历史反例和 20 项计数器变异均被拒绝 | 02d984a、97e04f1、e7cee19 | INTEGRATED |
| J55 | D、主协调者 | I、主协调者 | J53,B21 | package/VERSION、tests/router-minor*、tools/verify.sh、验证报告 | 2.0.1-r4 双架构 | 旧档保存、重启、回退、真机有效覆盖与差额 | 双架构升级与回退、六组历史往返、真机 900 秒共同覆盖、895 秒落盘复读和跨版本核对通过 | cf7ef0e、97e04f1、c186bcb、ba5eca2 | INTEGRATED |
| J56 | 主协调者 | I | J55 | package/VERSION、package*.json、发布文档、reports/2.0.2-r1 | v2.0.2 发布包 | 双架构复建、原版本升级和回退、源码及摘要校验 | 四包重复构建一致、运行文件与 r4 相同，双架构 2.0.1-r1 升降级及宿主回归通过 | 82dfb1b、d9f99a8 | INTEGRATED |
| I29 | 主协调者 | I | I01,J56 | web/chart.js、tests/chart-gestures.mjs、图表文档 | 主图与分析图的事件标记 | 密集事件不遮挡曲线，逐段详情准确，缩放与隐私有效 | 图表专项 10 项、独立复核、8 档宽度明暗主题回放，曲线路径与总量一致 | dc872c7、f6b4d53、d8e7b88、f746c26 | INTEGRATED |
| J57 | 主协调者 | I | I29,J56 | 版本文件、下载和升级文档、tests/router-minor*、tools/verify.sh、reports/2.0.3-r1 | v2.0.3 双架构安装包 | 可复现构建、v2.0.2 升级与回退、前端与实测版本一致 | 两次构建、24 项升级检查、两种架构隔离客机、74 项前端测试 | 064dd45、1abecc4 | INTEGRATED |
