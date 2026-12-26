# 平台操作

所有配置由 config.get 和 config.set 读写，版本为 1。对 URL 或秘密字段，原值由八个星号代替。保存时保留同一对象的掩码字段，明确传空字符串可删除。数组按 id 或 kind 关联，不能借重排复制另一项秘密。每份配置单独校验，模块间不共享私密配置。

- system 配置包括 profile（lite、standard、advanced）、interval（1 到 15 秒）、saveMinutes（1 至 1440）、downMbps 和 upMbps（0 表示未配置，上限 1000000）。profile 影响内存和请求并发。
- storage 配置包括 days、limitMiB、backupDir、backupHours、backupCount。历史实际目录沿用 UCI main.history，通过 LuCI 的原设置表单维护。备份目录为空则与历史同目录。外部挂载必须可用，目录以 /wrtflow 结尾。恢复、清理必须携带明确确认。原始配置和密码不进入历史备份。
- 读取 system.summary 接受 {zone}，返回今日和本月 WAN 合计与覆盖、带宽参数、在线数、运行状态、信号、最近事件和问题。system.status 接受空对象。events.list 接受 {after,wait}，wait 为 0 至 3 秒。history.query 接受原有 Query。storage.status 返回配置、路径、已用容量、上限、最早时间、备份列表和最近操作。
- 写入 storage.backup 接受空对象。storage.restore 接受 {name,confirm:"restore"}，storage.maintain 接受 {confirm:"maintain"}。管理任务串行，排队成功不代表已完成，需检查 storage.status。
- HTTP 在原控制器下提供 session、api、manage、metrics、events。POST 表单的 request 为协议 JSON，manage 要求 token。只读 ubus 方法 read、写方法 manage 接收 method、args、version，运行时不监听 TCP。
