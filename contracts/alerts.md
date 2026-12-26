# alerts

空配置关闭全部规则与通知。zone 默认 Local，可用 IANA 时区。quiet 可填 HH:MM-HH:MM，左闭右开，支持跨午夜。rules 最多 32 条，每条包含唯一 id（1–32 位字母数字、下划线或短横线）、name、enabled、level（info/warning/critical）、target（wan、d: 地址或 g:组名）、any（默认全部满足）、count（1–720）、duration（0–86400 秒）、cooldown（0–604800 秒）和 1–6 个 conditions。

设备规则始终保留配置的原 MAC 键。合并后，主键和成员键均按当前逻辑设备的全部成员去重计量，共用逻辑设备的在线状态。拆分后，规则随原 MAC 归属重新计算。活动告警在下次有效评估不再满足条件时恢复，设备目录暂时缺失时保留活动状态。组规则按当前逻辑设备的组名匹配。

条件 metric 取公共 quality 和 system 信号、offline、device.new、wan.ip、rate、bytes 或 deviation。threshold 为大于等于的正阈值，布尔和事件填 1。纯 quality 或 system 规则的 target 必须为 wan。混合规则要求目标设备或组存在，触发消息注明全局条件和设备或组条件的命中情况。后三个流量指标需 direction 取 down/up/total，单位分别为 B/s、B 和百分比。bytes 的 window 取 day/week/month（当地当日、周一或月初的首个有效时刻起算）、24h 或 30d。deviation 比较最近一小时与前一小时的平均速率增幅，要求两段各覆盖至少 90% 且基线大于零。累计量使用已观测数据。含历史条件的整条规则按需每分钟后台评估，其余按样本评估。相同结束时间的有效样本只计一次，未来样本不提供速率。事件独立为单条件即时规则，device.new 用 wan 匹配任意新设备，通知后直接记入历史。wan.ip 表示接口地址变化。事件按本次运行中的事件 ID 去重，同一秒内的不同事件分别记入历史。未知中断连续计数，保留活动状态。

channels 最多 6 个，每个 kind 唯一，enabled 默认关闭。webhook 使用完整 HTTPS url，bark 使用服务根 url 与 token 设备码，telegram 使用 token 与 chat（固定官方端点），gotify 使用根 url 与 token，ha 使用完整服务 url 与 token，smtp 使用 smtps://主机:端口、from（兼登录名）、to 与 password。URL 和密钥通过平台掩码保留，私有快照只保留规则和投递配置的版本摘要，不保存渠道配置。规则版本缺失或不匹配时重置对应运行状态，投递版本缺失或变化时清除冷却和恢复通知资格。通知合并一秒内的消息，队列有界，单次最多 8 秒，暂时性 HTTP 失败最多重试一次。静默和冷却只抑制发送，不补发。触发通知成功入队后才开始冷却并允许对应的恢复通知。保存相同配置或调整渠道顺序会保留队列。启用的渠道或投递地址、凭据变更时，取消旧批次和重试，清空旧队列并计入 dropped。

- 读 alerts.history 接受 {} 或 {key}，返回 {alerts:[{at,key,level,message,id,kind,suppressed,dropped?,eventId?}]}，队列满时 dropped 和 suppressed 均为 true。最新在前，最多 256 条。key 按原键精确过滤，支持 wan、d:地址、g:组名。合并和拆分不重写历史，查询各成员键后可直接汇总。
- 读 alerts.status 接受 {}，返回 {active,states,failed,dropped,sent}，states 按 id 索引，包含 active、ack、mute、since、hits、last 以及可选的 sampleEnd（最近有效样本结束时间）和 opened（本次触发通知已入队）。发布 alerts.active、alerts.failed 和 alert.open、alert.recover。
- 写 alerts.ack 接受 {id}，确认本次活动。alerts.mute 接受 {id,seconds}，最长七天，零取消。alerts.test 接受 {kind}，仅向指定已启用渠道排队测试，绕过静默。成功返回 {ok:true}。发送计数按渠道累计，重启恢复规则状态和历史，不恢复在途发送。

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

自定义发送器接收 context.Context、alertChannel 和合并后的消息，返回发送是否成功、失败是否可重试。发送器须遵守上下文取消、限制响应体、不跟随重定向，并避免记录地址和凭据。队列、超时、重试和计数由公共工作线程管理。daemon/alert_plugin_test.go 演示独立注册、校验与离线投递。页面新增入口时，在 web/features/alerts.js 的 channels 和 fields 中声明名称与字段。旧页面保存时保留无法编辑的扩展渠道。
