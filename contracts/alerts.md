# alerts

空配置关闭全部规则与通知。zone 默认 Local，可用 IANA 时区。quiet 可填 HH:MM-HH:MM，左闭右开，支持跨午夜。rules 最多 32 条，每条包含唯一 id（1–32 位字母数字、下划线或短横线）、name、enabled、level（info/warning/critical）、target（wan、d: 地址或 g:组名）、any（默认全部满足）、count（1–720）、duration（0–86400 秒）、cooldown（0–604800 秒）和 1–6 个 conditions。

设备规则始终保留配置的原 MAC 键。合并后，主键和成员键均按当前逻辑设备的全部成员去重计量，共用逻辑设备的在线状态。拆分后，规则随原 MAC 归属重新计算。活动告警在下次有效评估不再满足条件时恢复，设备目录暂时缺失时保留活动状态。组规则按当前逻辑设备的组名匹配。

条件 metric 取公共 quality 和 system 信号、offline、device.new、wan.ip、quality.publicIPChanged、speed.complete、rate、bytes 或 deviation。threshold 为大于等于的正阈值，布尔和事件填 1。纯 quality 或 system 规则的 target 必须为 wan。混合规则要求目标设备或组存在，触发消息注明全局条件和设备或组条件的命中情况。后三个流量指标需 direction 取 down/up/total，单位分别为 B/s、B 和百分比。bytes 的 window 取 day/week/month（当地当日、周一或月初的首个有效时刻起算）、24h 或 30d。deviation 比较最近一小时与前一小时的平均速率增幅，要求两段各覆盖至少 90% 且基线大于零。累计量使用已观测数据。含历史条件的整条规则按需每分钟后台评估，其余按样本评估。相同结束时间的有效样本只计一次，未来样本不提供速率。事件独立为单条件即时规则，device.new 用 wan 匹配任意新设备，通知后直接记入历史。wan.ip 表示接口地址变化。平台按序分派事件，告警模块记录本次运行已处理的最大非零事件 ID，忽略重复和更旧的序号。同一秒内的不同事件分别记入历史。wan.ip 历史键仍为 wan，消息包含经校验的接口名称，不包含 IP 地址。未知中断连续计数，保留活动状态。

[测速结果上报](../API.md#测速结果上报)使用 `speed.complete` 单事件规则，固定 `target="wan"`、`threshold=1`、`count=1` 和 `duration=0`。规则需手动添加。手动和定时测速成功、失败均触发，跳过和取消不触发。源事件 `message` 分别保留 `complete` 和 `incomplete`。成功通知包含下载、上传、空载延迟及有值的抖动和丢包率。测速摘要不带 IP、节点或结果链接。将规则 `cooldown` 设为 0 可逐次上报，仍遵循静默、免打扰和渠道配置。

channels 最多 6 个，每个 kind 唯一，enabled 默认关闭。webhook 使用完整 HTTPS url，bark 使用服务根 url 与 token 设备码，telegram 使用 token 与 chat（固定官方端点），gotify 使用根 url 与 token，ha 使用完整服务 url 与 token，smtp 使用 smtps://主机:端口、from（兼登录名）、to 与 password。URL 和密钥通过平台掩码保留，私有快照只保留规则和投递配置的版本摘要，不保存渠道配置。规则版本缺失或不匹配时重置对应运行状态，投递版本缺失或变化时清除冷却和恢复通知资格。通知合并一秒内的消息，队列有界，单次最多 8 秒，暂时性 HTTP 失败最多重试一次。静默和冷却只抑制发送，不补发。触发通知成功入队后开始冷却。每个渠道只有在触发消息实际发送成功后才发送相应的恢复消息。保存相同配置或调整渠道顺序会保留队列。启用渠道集合、投递地址、凭据或设备标识脱敏策略变更时，取消旧批次和重试，清空旧队列。变更时已产生但尚未分派的匹配事件也会被丢弃并计入 dropped。

- 读 alerts.history 接受 {} 或 {key}，返回 {alerts:[{at,key,level,message,id,kind,suppressed,dropped?,eventId?}],revision?}，队列满时 dropped 和 suppressed 均为 true。最新在前，最多 256 条。key 按原键精确过滤，支持 wan、d:地址、g:组名。合并和拆分不重写历史，查询各成员键后可直接汇总。
- 读 alerts.status 接受 {}，返回 {active,states,failed,dropped,sent,channels?,revision?}，states 按 id 索引，活动告警带有独立生成的不透明引用 incidentRef。各状态包含 active、ack、mute、since、hits、last 以及可选的 sampleEnd（最近有效样本结束时间）和 opened（本次触发通知已入队）。channels 按渠道 kind 汇总 sent、failed 和 dropped，最多保留 32 种。冷启动先加载旧快照，等配置绑定后再裁剪统计。若统计超出容量，按名称顺序淘汰未启用渠道的统计，保留本次新增项和模块总计。发布 alerts.active、alerts.failed、alerts.dropped 和 alert.open、alert.recover。
- 写 alerts.ack 接受 {id,revision,incidentRef}，确认本次活动。incidentRef 必须取自用户看到的 alerts.status.states[id].incidentRef。每次触发重新生成，即使同秒重复触发也不同。恢复后清除，重启后沿用，旧快照缺失时为活动告警补发引用。网关校验 revision 后，告警模块在同一把锁内检查规则、活动状态及引用并写入确认。缺少引用返回 invalid_arguments，活动已结束或引用不匹配返回 incident_changed。页面会刷新列表并保留草稿，须由用户重新确认。alerts.mute 接受 {id,seconds,revision}，最长七天，零取消。alerts.test 接受 {kind,revision}，仅向指定已启用渠道排队测试，绕过静默。入口队列满时返回 queue_full 并立即更新 alerts.dropped。成功返回 {ok:true}。发送计数按渠道累计，重启恢复规则状态和历史，不恢复在途发送。

保存配置和所有告警操作均使用原表单对象对应的 revision。网关校验并移除告警操作的 revision 后再调用模块。状态和历史分别读取，任一查询跨越版本变更时，支持版本校验的网关返回 config_changed。页面将两份响应各自携带的版本与原表单版本比对，全部匹配才展示结果。旧网关未在状态中附带版本时，页面在读取状态后通过 config.get 核对版本。若版本不符或收到 config_changed，页面保留草稿、撤下操作列表并禁用保存与测试。用户选择放弃草稿并成功重新读取配置后才恢复操作。

## 评估周期、投递与隐私

历史评估以调度采样时间为截止点。混合规则使用该次调度保存的速率样本、设备目录和信号，后台线程晚启动不会取用下一帧的实时观测。最多保留一份待处理观测，积压时以最近一次调度为准。启用渠道、接收地址、凭据或设备脱敏策略变化后，丢弃待评估观测，拒绝已在读取历史的旧任务提交结果，从下一次采样重新调度。规则包含日、周或月累计条件时，任意一个自然周期切换都会重置尚未触发的整条规则的连续次数和持续时间，包括任一满足模式。仅含滚动窗口的规则不因跨日重置。已触发的告警保持活动，直到一次有效评估确认条件不再满足。切换周期不会自动解除静默或重置通知冷却。

通知入口和每个启用渠道分别最多排队 64 项，每个渠道独立串行处理，每批最多合并 64 项，按整条消息拆分成不超过 3600 字节的正文。发送成功和失败按最终请求计数，重试不另计。分派前丢弃按任务计数，分派后按未投递的渠道任务计数，包括队列满、取消、最终失败和缺少触发成功记录的恢复。全部渠道未能送达时，历史将该项标为 dropped 和 suppressed。私有快照记录活动告警已成功送达的渠道种类，重启后无法确认送达的渠道不会收到恢复通知。

maskDevices 默认 false。启用后，告警通知和 alert.open、alert.recover 事件使用“设备已隐藏”替代目标 MAC，本地 alerts.history 仍按真实设备键查询。设备发现源事件、其他模块的外发策略、规则名称和分组名称不受此选项影响。浏览器隐私模式只控制页面展示和操作。保存通过 ctx.save 携带平台维护的配置版本，收到 config_changed 时保留草稿，重新读取前禁用保存和渠道测试。

## 历史计量与渠道扩展

累计量和历史偏离通过 History.orderedTiers() 读取同一快照中的受保护帧和常规帧。保存失败后仍计算可查询的受保护帧，重试成功后不会重复计量。覆盖秒数只代表当前快照可查询的区间。

新增 HTTPS 渠道可在独立的 daemon/alert_*.go 文件中注册。仅在包初始化阶段调用注册函数，重复名称、无效名称和空回调均返回 false。每份配置最多保留 6 个渠道。公共校验负责 HTTPS 地址、字段长度和掩码检查，扩展负责令牌格式与服务路径。下面的调用复用 Webhook 的 JSON 消息格式和有界传输。

```go
func init() {
    if !registerAlertHTTPS("relay", func(c alertChannel) bool {
        return c.Token == ""
    }, alertHTTP) {
        panic("invalid alert channel registration")
    }
}
```

自定义发送器接收 context.Context、alertChannel 和合并后的消息，返回发送是否成功、失败是否可重试。发送器须遵守上下文取消、限制响应体、不跟随重定向，并避免记录地址和凭据。队列、超时、重试和计数由公共工作线程管理。daemon/alert_plugin_test.go 演示独立注册、校验与离线投递。页面新增入口时，在 web/features/alerts.js 的 channels 和 fields 中声明名称与字段。未声明专用表单的扩展仍显示名称和启用状态，可单独停用。保存时保留其他字段及凭据掩码。
