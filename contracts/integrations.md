# 外部集成

所有开关默认关闭。只读方法均接受空对象。integrations.metrics 在 prometheus 为 true 时返回 Prometheus 文本字符串，否则返回 disabled。integrations.summary 返回 {status,nikki,localRunning,outputs,dropped,pending,cleaned,cleanupPartial,reviewRef,offlineReview,archived,archiveLimit,archiveBlocked,scopeKnown,scopeTopics,revision}。status 按输出名称给出最近一次尝试的 {at,ok}，缺失表示未尝试。dropped 为本进程事件排队失败数，pending 为已记录的发现主题数。nikki 为空或包含 at、active、rows、partial。每行有 kind、name、down、up、active 和可选 delay（毫秒）。管理确认操作见下文。

通过 config.set 保存以下配置。url、token 和 password 采用平台保留掩码。明文协议仅适合可信网络，建议使用 TLS。开启导出后所选终端标识可发送到外部系统。

- prometheus 为布尔值。entities 为最多 32 个 wan、i:接口名、d:小写 MAC 键，默认仅 wan。metrics 为非空分组列表，可选 traffic、quality、devices、alerts、system、nikki，默认全选。选择作用于 Prometheus、MQTT 与 InfluxDB 指标。流量为最近有效采样区间字节与每秒速率，均为 gauge。系统与质量信号按白名单输出，未知值省略。
- nikki、influx、webhook 各含 enabled、url、token。分别填写控制器根地址、InfluxDB v2 完整写入地址（含 org、bucket，使用默认纳秒精度）、Webhook POST 地址。Webhook 以 Bearer 认证发送 JSON 事件，InfluxDB 使用 Token 认证写指标与事件。事件独立于指标选择，仅发送 id、at、kind、level。每个目的端独立排队 32 项，尽力投递，不重放。summary 的 outputs 按 webhook 和 influxEvents 返回 queued、failed、dropped。更换地址、凭据或关闭时取消在途发送并统计丢弃，其他改动保留队列。
- mqtt 含 enabled、url（mqtt 或 mqtts，显式端口）、username、password、id（默认 wrtflow，最多 32 位字母数字、下划线或短横线，同一代理上必须唯一）、discovery。MQTT 3.1.1 在 wrtflow/设备ID 下发布保留状态和 availability，使用遗嘱，按 homeassistant 下的 sensor 和 binary_sensor 发布发现配置。指标键决定稳定 ID。取消 discovery 只移除发现，普通发布继续。关闭或迁移前保持原代理、设备 ID 和 enabled 不变，设置 mqtt.cleanup 为 true 并保存。此模式仅清空该 ID 的已记录和已选择主题，包括发现、状态、各级可用性与 metrics。等 summary 的 cleaned 为 true 后再关闭或迁移并取消 cleanup。传输失败会重试，归档容量不足时暂停连接，pending 仅代表发现数。直接关闭时停止通信，不连接旧代理清理。快照保存主题标识、范围摘要、修订号及核查状态，不含凭据。
- 每 15 秒采集推送，单次 HTTP 最长 4 秒，响应最多 1 MiB，不跟随重定向。MQTT 每批最多 40 秒，最多 16 条 QoS 1 消息同时等待确认，每次读取确认最多 4 秒。

[Nikki 项目](https://github.com/nikkinikki-org/OpenWrt-nikki) 在 OpenWrt 上运行 Mihomo。只访问明确配置的 [Mihomo REST API](https://wiki.metacubex.one/api/)，以 GET /connections 可用性发布 nikki.down 和中断、恢复事件。不可达时发布 down=1。认证、HTTP 错误、响应超限和无效数据在 nikki.issue 中分别用 auth、http、limit、invalid 标识，不作为断线。连接总数未知时省略 nikki.active。GET /proxies 提供类型与最近历史延迟，不触发主动测速。根据 [TrackerInfo](https://github.com/MetaCubeX/mihomo/blob/Meta/tunnel/statistic/tracker.go) 的 download、upload 和 chains 聚合当前活跃连接存续期字节。首项按出口节点解释，后续已识别的组单独汇总，嵌套组会重叠。无法分类时标为未知。最多解析 4096 条连接、512 个代理、每链 16 项、每代理 64 条历史、显示 128 个节点与组，缺少代理信息或截断时 partial 为真。已结束和绕过内核的连接不可见。此视角不写入 WAN 或历史，不代表 Nikki 进程本身的运行状态。

启用 nikki 后，summary 另有 localRunning（布尔或 null）。根据 [Nikki 启动脚本](https://github.com/nikkinikki-org/OpenWrt-nikki/blob/main/nikki/files/nikki.init) 的命名实例和 [procd 服务接口](https://github.com/openwrt/procd/blob/master/service/service.c)，本机执行 ubus call service list '{"name":"nikki"}'，只提取 nikki.instances.nikki.running。限时 2 秒、输出上限 64 KiB。服务缺失、缺字段和失败均为未知。该值与控制器状态独立，不参与 nikki.down 判定，外部控制器不受本机状态影响。控制器成功时还发布 nikki.active。

普通 MQTT 客户端订阅 wrtflow/设备ID/metrics 即可获得保留的 JSON 数组，每项含 name、entity、value、unit。无对象的信号使用空 entity，布尔量以 0 或 1 表示。HA 单项状态位于 wrtflow/设备ID/摘要/state。摘要为指标名、斜杠与对象键拼接后 SHA-256 的前 12 字节十六进制。发现配置位于 homeassistant/类型/设备ID/摘要/config。移除对象或指标会清除对应保留消息。连接断开由代理发布 offline，订阅方应结合可用性判断缓存是否过期。

[控制器的统计快照实现](https://github.com/MetaCubeX/mihomo/blob/Meta/tunnel/statistic/manager.go) 在没有活跃连接时可能返回 null，按零连接处理。缺失 connections 字段视为无效响应。[链定义](https://github.com/MetaCubeX/mihomo/blob/Meta/constant/adapters.go) 将首项作为出口，控制器返回的历史延迟不等于当前连接即时 RTT。


选择逻辑设备主键时合计其全部原始成员，重复键只计一次。同时选择主键与成员时由主键优先，成员不会再次输出。单独选择成员时输出原始键。终端采集无覆盖时省略相应数值。暂时缺失的 HA 指标保留发现配置，通过单项 availability 标记 offline，恢复采集后重新上线。隐私模式隐藏配置和代理名称。

### 持久化与变更边界

MQTT 按代理地址和设备 ID 的摘要隔离主题清单。清单带格式版本与修订号。新增或变更保留主题前同步调用 Runtime.Checkpoint，写入失败时停止本批发布并重试。清理收到全部确认后同步保存结果。cleaned 仅表示本次已知范围完成，cleanupPartial 为 true 时无法核实更早的保留数据，页面提示核查原代理。缺少清单时只能清理当前选择，无法枚举代理上的未知主题。旧格式快照没有代理身份，清理范围也标为不完整。直接切换地址或 ID 不会自动访问原代理。

逻辑主键接管的成员在缺测时也不单独发布。有效且终端覆盖完整时，已知设备无增量记为零，未知设备与覆盖缺失仍为未知。事件接收端切换地址、凭据或重新启用后，丢弃并统计截至切换时已产生但尚未分派的事件。隐私切换由外壳同步取消旧页面，模块在取消事件中立即移除表单与状态内容。

### MQTT 归属与人工核查

首次启动读取空 MQTT 设置，随后明确配置专用的代理和设备 ID，视为首次部署。启动时已有 MQTT 地址却缺失对应清单时，普通发布不会解除历史范围不确定的提示。没有代理身份的旧清单独立保存，不据此在新代理删除主题。取消发现只清除已记录的发现配置。启用 cleanup 会清除当前范围内已记录和显式选择的主题，因此只应对本机独占的代理与 ID 使用。发现删除消息不计作发布确认，连接中断后可重新发现。

summary 的 cleanupPartial 为 true 表示历史范围仍待核查。已完成已知主题清理且历史范围不确定时，或满足下述离线核查条件时，返回非空 reviewRef。管理员在代理上检查旧 ID、旧地址及历史保留消息并手工处理遗留项后，可调用写方法 integrations.confirmCleanup，传入 {revision,ref,confirm:"verified"}，revision 须为当前配置版本，ref 须为最新 reviewRef。成功返回 {ok:true}，仅确认本次核查，不授权向旧代理发送消息。过期引用或未完成清理时返回 invalid_arguments。保存失败时按平台写入错误处理，重读状态。其他代理的核查状态独立保留。

### 多会话与归档容量

网关为 integrations.summary 附加 revision。编辑器绑定读取或保存配置时的 ctx.revision('integrations')，刷新仅更新状态。版本缺失、不一致或写入返回 config_changed 时，停止保存与核查，保留旧输入供比对。选择“重新加载设置”会放弃旧输入。变更代理地址或设备 ID 时须先取消清理，单独保存设置并确认目标。config.set 与 integrations.confirmCleanup 的版本由平台自动附加并校验。人工核查使用已保存的设备 ID 和当次 reviewRef，编辑中的地址或 ID 不得用于确认。

summary 的 archived 是已归档范围数，archiveLimit 为 16，不含当前清单。切换到新范围且无法保存原清单时，archiveBlocked 为 true，工作线程在连接前停止，不发送遗嘱、发布或删除消息。已有归档范围仍可换回。scopeKnown 表示已保存的地址和设备 ID 与清单精确匹配，scopeTopics 表示该范围记录的主题键数量。摘要不提供代理地址、凭据或范围摘要。

归档满时，先关闭 MQTT，填入需要核查的原代理地址和设备 ID，保存并等待旧工作线程退出。更换地址时清空旧密码或重新填写正确凭据。对已匹配且无已记录主题的待核查范围，offlineReview 为 true。管理员在原代理上自行检查并处理历史保留消息后，可通过相同的确认操作解除该范围的待核查状态。若为归档项，仅释放这一项。该操作不会连接代理。仍有主题的清单禁止离线确认，需核实归属后在原代理执行清理。未知地址、无归属旧清单均不能据此删除。重新选择目标并保存后恢复发布。

### 指标读取期限

integrations.metrics 仅在开启 Prometheus 时提供，沿用只读权限和请求期限。未选 system 时跳过存储状态读取。选中时优先使用平台可取消的只读状态接口，旧平台通过 Runtime.View(ctx) 取得同一采样的缓存视图。超时返回 timeout，不返回部分文本。采样锁释放后再整理、编码或发送指标。

MQTT 和 InfluxDB 每轮取数最多等待一秒，并响应配置切换和停机取消。取数失败时跳过本轮发送，下一轮重新取数。MQTT 不把读取失败当作空选择，不据此删除保留主题或提交清理结果。已连接的 MQTT 会话断开时仍按配置使用离线遗嘱。

Prometheus、MQTT 和 InfluxDB 每轮只获取一次 Runtime 指标快照。样本、设备目录和信号索引在同一读锁下取得，等待锁时可取消。释放读锁后才读取存储状态、聚合和发送。不同来源各自更新，快照不保证它们的采集时间相同。冷启动尚无样本或信号时，Prometheus 和 InfluxDB 省略缺测值，MQTT 保留订阅项并按缺测处理。取消读取不产生部分指标，也不触发主题清理。
