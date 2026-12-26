# 计量与跨模块审查

## 采样与对账

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
| --- | --- | --- | --- | --- |
| High | `daemon/sampler.go` 的 `refresh`、`interfaces` | 载波恢复后沿用旧运行时长，一次恢复产生两次重拨并触发告警 | 失去载波或状态未知时清除旧基线，等新观测再判定 | `42b1449`，`TestTrafficB03Redial` 复测为一次重拨、零条活动告警 |
| Medium | `daemon/sampler.go` 的 `selectNetworks` | WAN 状态字段缺失或为空时被判成离线 | 保留未知状态，明确返回假值才判离线 | `TestTrafficB03Missing` |
| Medium | `daemon/traffic_counter.go` 的 `delta`、`nftDelta` | 配置 15 秒采样，实测 15.001 秒便丢弃接口和包计数增量 | 容许调度误差至 16.5 秒，仍按实测时长校验字节上限 | `5b57b59`，复测两种计数位宽及超限 1 字节边界 |
| Medium | `daemon/device_presence.go` 的 `sample` | 终端采集正常，连续出现卸载提示时，在线 10 秒累计却为零 | 用有效采样及终端覆盖判断计时，保留独立风险提示 | `470445d`，核对 `Valid` 与 `Clients` 联合条件 |
| Medium | `daemon/traffic.go` 的 `readTraffic`、`web/features/diagnostics.js` 的 `report` | 诊断与系统过期阈值不同，百秒前的采样仍显示已连接和规则已加载 | 统一按采样间隔两倍加两秒判断，缺失、过期和未来样本显示未知 | `TestTrafficB03Stale`、`f8ca076` |
| Medium | `daemon/sampler.go` 的 `offloadFlags` | 布尔配置解析不全，无法识别或没有新采样时显示卸载已关闭 | 识别标准布尔值，无证据时标记未知，区分配置和实际加速 | `TestTrafficB03Flags`、`0cc193c` |
| Medium | `daemon/netdev.go` 的 `nftOwner.sync` | 规则加载失败后重建接口或重新启用，仍等待原退避窗口 | 相同规则保留退避，规则或接口变化时允许立即重试 | `3087208`、`TestTrafficB03Retry` |
| Medium | `daemon/sampler.go` 的 `recordTraffic` | 仅发现的实体占满目录，新实测终端连续三帧无覆盖 | 优先淘汰最旧的纯发现项，保留实测列和零字节列，传递物理首次时间 | `78df3e5`、`da91f3d`，三帧恢复覆盖，全为实测项时仍保留 WAN |
| Medium | `daemon/traffic.go` 的 `readTraffic` | 第 50 秒首次计数，归档后查询前 20 秒，主图为零，诊断多出下载 166 B 和上传 33 B | 每个物理成员从首次证据切分字节，汇总和差值桶共用同一算法，覆盖按采集链路计算 | `5bae28a`，`TestTrafficPhysicalRollupReload`、`TestTrafficPhysicalMembers` |
| Low | `web/features/diagnostics.js` 的 `coverage` | 一天覆盖 1 秒或 86399 秒，四舍五入后看似全缺或全满 | 极小和极大比例分别显示小于 0.1% 和大于 99.9% | `6926082`，边界夹具复验 |

## 转发服务

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
| --- | --- | --- | --- | --- |
| Medium | `daemon/traffic_services.go` 的 `discover` | 32 条停用规则挤掉唯一启用服务，64 条占满候选区 | 先判断启用状态，再分配候选名额 | `0cc193c`，复测停用规则占位边界 |
| Medium | `daemon/traffic_services.go` 的 `discover` | 一条停用规则含异常字段，其他有效服务也消失 | 逐条解析，将错误限制在当前规则 | `f8ca076`、`TestTrafficB05RedirectIsolation` |
| Medium | `daemon/traffic_services.go` 的 `redirectProtocols` | 32 条显式空协议展开为 64 个候选，混合类型协议或空端口也会占位 | 区分缺省和非法输入，验证后再展开协议 | `2e98a7b`、`TestTrafficB06RedirectSlots` |
| Medium | `daemon/traffic_services.go` 的 `discover` | 大小写冲突字段覆盖停用标志，清洗后为空的显式名称仍占名额 | 精确匹配字段名，拒绝无效显式名称，保留缺省名称 | `2f55843`、`TestTrafficB07ExactOptions` |
| Medium | `daemon/traffic.go` 的 `latestServiceSpec` | 外网和回流标签更新时间不同，旧名优先，新标签无效还会丢失流量 | 选最新有效名称，分别累计两条路径的字节及覆盖 | `0cc193c`，核对标签选择与计数分支 |
| Medium | `daemon/traffic_services.go` 的 `discover`、`selectActive` | 非法公共字段经双协议展开后重复报错，超限端点重复出现时重复计超限 | 展开前统一验证，首次超限后只记重复 | `TestTrafficB07OverflowDedup`、`TestTrafficB08SharedFields` |
| Medium | `daemon/traffic_services.go` 的 `redirectProtocols` | 长协议数组末尾含错误类型，重复解码耗费约 41.5 MB，缓存填满后重复输入耗费约 56 MB | 增量解析并循环替换缓存项，仅未命中时分配解码变量 | `6e25e5a`、`fd70f25`，两组复测约 8.2 MB 和 8.0 MB |
| Low | `daemon/traffic_services.go` 的 `redirectProtocols` | 重复 18 万次转义标记产生约 18 万次分配 | 复用已解码的转义协议，保留非法输入诊断 | `TestTrafficB11EscapedBudget`，原夹具降至 51 次分配 |

## 终端档案与历史

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
| --- | --- | --- | --- | --- |
| P1 | `web/app.js` 的历史失效与暂停处理 | 合并两台后延迟历史响应并立即暂停，八行排行仍有两条同名记录 | 暂停时完成写后历史重读并保留区间 | `338e1f1`，真实服务复测八行变七行，拆分恢复八行 |
| P1 | `daemon/history.go` 的 `queryContext` | 五秒帧内第 3 秒通过租约发现设备，帧内无该设备计数，主图多算 3 秒覆盖 | 推断空闲从发现时刻开始，保留成员直接计数证据 | `990c02e`、`daemon/dashboard_precision_test.go`，发现前零覆盖，整帧覆盖两秒 |
| High | `daemon/device.go` 的 `write`、`web/features/devices.js` 的 `syncEditor` | 两页编辑同一备注，旧草稿覆盖另一页刚保存的值 | 锁内比较档案版本，保留冲突草稿，明确确认后才覆盖 | `654d217`，双会话复验普通提交被禁用并显示远端值 |
| High | `web/features/devices.js` 的 `syncEditor` | 另一页合并从设备，轮询切换主档案并清空未提交备注 | 主键或成员变化时冻结原草稿，禁止转移到新档案 | `654d217`，从设备草稿及主设备成员变更回归通过 |
| High | `web/features/devices.js` 的 `save`、`syncEditor` | 写入成功后延迟响应，用户清空备注，轮询把已提交内容写回输入框 | 请求期间暂停表单同步，成功后按提交值重建基线，保留后续编辑 | `499bbe8`，双页延迟回执复测清空值保留 |
| Medium | `web/features/devices.js` 的 `save` | 写入已生效但回执丢失，改回原值的备注又被轮询覆盖 | 保留待核实字段和原版本，只读核对，出现第三方修改时提示冲突 | `04cb9b3`，`devices_concurrency.test.mjs` 丢失回执用例 |
| Medium | `daemon/device.go` 的 `page`、`web/features/devices.js` 的 `loadDirectory` | 512 份合法转义长文本加长厂商名，列表超出 2 MiB | 分页读取并校验目录版本，旧全量调用超限仍明确报错 | `654d217`，双页面复核四页共 512 个唯一键 |
| Medium | `web/features/devices.js` 的 `save` | 合并后状态写盘失败，内存已生效，页面报失败且排行未刷新 | 单独处理 `state_not_saved`，提示重启风险并刷新档案和历史 | `654d217`，复测内存生效提示与历史失效回调 |
| Medium | `web/features/devices.js` 的 `tags`、`formatTags` | 给含中英文逗号的旧标签追加新标签，原有标签被拆开 | 可逆转义分隔符和反斜杠 | `654d217`，标签往返复测通过 |
| Medium | `daemon/device_presence.go` 的 `sample`、`daemon/device.go` 的 `page` | 回拨后合并档案仍显示未来时间和地址 | 清理未来证据，重建原始及合并时钟，保留累计时长和成员关系 | `499bbe8`、`TestDeviceMergedClockRollback` |
| P2 | `daemon/main.go` 的 `publish`、`daemon/history.go` 的 `queryContext` | 有效帧后采样失败，主图仍用前一帧的 4.875 秒计算实时速率 | 最新速率置为未知，历史累计不变 | `990c02e`、`daemon/dashboard_precision_test.go` |
| P2 | `web/app.js` 的暂停导航 | 暂停排行后等待一个采样周期，再进详情，起止时间均前移五秒 | 导航沿用暂停时展示的区间 | `b9e8a71`，真实服务复验起止时间一致 |
| Low | `web/features/devices.js` 的 `draw` | 刷新排序使焦点设备从第一页移至第二页，键盘焦点丢失 | 按设备键定位新页并恢复焦点 | `654d217`，跨页键盘回归通过 |
| Low | `daemon/device.go` 的 `page` | 时钟回拨至下次采样前，列表和详情仍显示在线及连续时长 | 读取时返回待确认，连续时长归零，保留采样基线 | `04cb9b3`、`TestDeviceRollbackBeforeSample` |

## 网络和传输验收

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
| --- | --- | --- | --- | --- |
| High | `tests/router-transport.py` 的 `validate`、`curve` | 保留 500 个键，删掉名称、计数、覆盖和曲线，三个接口仍通过，六条叠加线也未核对 | 逐设备验证资料、窗口、字节、覆盖和占比，所选曲线须与独立历史相符 | `d89a4b8`、`45a06b6`、`dd795b2`，源码已核对逐键比较及曲线集合断言 |
| High | `tests/router-network.py` 的 `check_rebuild` | VLAN 重建后仅接口和服务有增量，终端历史缺失且 WAN 为零，验收仍通过 | 核对客户端、后端、分族、服务与回流增量，WAN 应等于两条出口之和 | `b8265e9`，源码确认 `verify_delta` 要求新覆盖及双向至少 3480 B |
| Medium | `tests/router-network.py` 的 `check_wan` | 双 WAN 各方向仅 1 B、覆盖仅一秒，求和正确便通过 | 检查各出口最低报文字节数及两类覆盖至少五秒 | `b8265e9`，核对逐出口下界与求和断言 |
| Medium | `tests/router-network.py` 的 `check_tcp` | TCP 终端下载异常放大且缺失终端历史，服务计数存在便通过 | 按报文数限制封装差，核对终端、分族和服务历史 | `b8265e9`，核对报头校验与 `verify_delta` |
| Medium | `tests/router-network.py` 的 `check_offload`、`check_redial` | 原场景固定关闭卸载，重建后未核对重拨次数和活动告警 | 增加软件卸载场景，检查实际规则、旁路证据与重拨事件 | `b8265e9`，脚本已分场景校验，物理硬件卸载未验证 |
| Medium | `tests/router-transport.py` 的 `memory`、`check_memory` | 缺失预览进程、可用内存仅 20 KiB 仍返回，多进程峰值相互覆盖 | 按进程记录峰值，核对采样次数、最低可用内存、重启和内存耗尽记录 | `d89a4b8`，核对进程集合、至少六次采样及最低 1024 KiB 断言 |
| Low | `tests/router-network.py` 的 `check_pause` | 暂停 20 秒即可通过，漏检 WAN 补记与恢复 | 至少暂停 21 秒，检查缺口、未补记流量和恢复后的有效增量 | `dab7f26` 第 605–636 行已核对 |
| Medium | `tools/legacy-package.sh` 的架构选择与打包 | 指定 x86_64 仍生成 ARM64 二进制和包名 | 按目标选择构建、文件名及制包参数并验证 ELF 架构 | `4393609` 后续修复，核对双架构分支与 ELF 校验，未运行客机 |

## 浏览器验收

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
| --- | --- | --- | --- | --- |
| High | `tools/browser-benchmark.mjs` 的 `frame` | 500 台夹具只剩一个有效采样点，原判定等待曲线路径而超时 | 区分单点、曲线与无数据，验证实际图形 | `74e3a71`，五个客户端均识别一个有效点，无超时 |
| Medium | `tools/browser-benchmark.mjs` 的 `navigate`、`validate` | 隐藏图表和排行使就绪超时，已返回的请求证据也丢失 | 独立保留响应和计数，以便区分数据失败与渲染失败 | `74e3a71`，注入超时后仍保留两个成功响应及设备数 |
| Medium | `tools/browser-benchmark.mjs` 的 `frame`、`hasName` | 延迟摘要后隐藏图表、排行或仅隐藏名称，附属地址仍可触发就绪 | 同帧检查图形、排行及独立名称文本的可见性 | `74e3a71`、`8977394`，仅留附属文本时不再产生就绪时间 |
| Medium | `tools/browser-benchmark.mjs` 的 `validate` | 十台在线，页面持续显示零，仍通过首屏校验 | 比对就绪帧数字、摘要响应与夹具预期 | `8977394`，注入错误零值后拒绝就绪并保留差异 |
| Low | `tools/browser-benchmark.mjs` 的 `hasText` | 数字子元素隐藏或字号为零，外层容器仍可见，误报就绪 | 检查数字文本的渲染尺寸、颜色和可见区域 | `0de36c9`、`81160e4`，已核对文本范围及命中检查 |
| Low | `package.json` 的 `test:platform` | 平台测试入口遗漏真实操作脚本 | 将操作回归加入统一命令 | `74e3a71`，原复验十组操作通过 |

## 使用与恢复说明

| 严重度 | 文件和位置（函数或相对行） | 问题与复现 | 预期和修复 | 复验依据 |
| --- | --- | --- | --- | --- |
| Medium | `API.md` 第 224 行 | 单设备第 50 秒首次计数，归档后前 20 秒旧查询有 166 B 下载，主图为零，原说明只强调合并关系 | 明确旧查询按全帧分配，设备视图按物理首次证据切分 | `dab7f26` 已写明两种语义及核对入口 |
| Medium | `KNOWN_LIMITATIONS.md` 第 93 行 | 恢复后新增 500 B 遇重叠备份仅保留备份的 15 B，实体满时还可能失去终端覆盖 | 说明仅合入晚于备份末端的新增尾段，受容量和保留策略限制 | `03def9d`，对照 `daemon/runtime_storage.go` 第 551–616 行 |
| Low | `USER_GUIDE.md` 第 45 行 | 网络健康卡片存在不同首要问题时进入不同页面，旧说明只写固定入口 | 说明按首要问题导航，无明确问题时进入网络质量 | `dab7f26` 已与 `web/overview.js` 跳转逻辑一致 |
| Low | `ARCHITECTURE.md` 第 72 行 | 采样间隔由五秒改为十秒，省略版本的旧脚本仍能覆盖回五秒 | 明确部分调用兼容省略版本，编辑器须携带原版本 | `03def9d`，与 `API.md` 第 145 行一致 |
| Low | `ARCHITECTURE.md` 第 112 行 | 平台保存 30 天和 8 MiB 后，以 180 天和 64 MiB 重启仍沿用前者 | 说明首次沿用 UCI 默认值，已有平台私有策略优先 | `03def9d`，对照存储校验与启动配置加载顺序 |
