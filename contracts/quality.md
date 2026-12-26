# quality

只读 quality.summary 接受 {from,to,zone}，默认最近 24 小时 UTC，最多 93 天。days 按 IANA 时区返回 date、covered、offline、longest、count、onlinePct。任一已知 WAN 在线即在线，全部已知且离线才算离线。以上次观测覆盖到当前有效样本，间隙超过 300 秒、重启和未知均断开。跨日按交集计时，count 只计区间内起点。changes 记录 at、name、kind、address，地址来自接口，不推断 NAT 外地址。保留最近 4096 段和 512 次变化。probes 为当前配置各目标最近 20 次统计及阶段耗时，issues 为推测及目标证据。speeds 为区间内最近 64 次测速，downBytes、upBytes 只计 HTTP 载荷，上传按 HTTP 传输层从请求体读取的字节计，失败时不代表对端已接收。running 表示测速中。探测及信号为实时值。

配置默认 {}，enabled 开启探测。interval 10–3600 秒，timeout 1–8 秒，fail 和 recover 各 1–10 次。targets 最多 8 项，每项 id 为 1–24 位英文数字或下划线短横线，kind 为 icmp、tcp、dns、http。url 分别填 IP、IP:端口、DNS 服务器 IP:端口、HTTP(S) 地址。DNS 另填 domain，单次 UDP A 查询，只接受查询名称或其 CNAME 链指向的 A 记录，截断、循环和无关答案计失败。HTTP 可填 proxy.url 指定 HTTP 正向代理。direct 仅表示未显式指定代理，无法排除透明代理，代理失败也可能来自目标。只使用明确目标，HTTP 主机名使用系统 DNS，禁止重定向、URL 用户信息和片段。HTTP GET 要求 2xx 且最多 64 KiB。ICMP 需要原始套接字权限。lossPct 为探测失败率，jitter 为连续成功 RTT 绝对差均值。共享信号和事件遵循 CONTRACTS.md。

speed.enabled 独立授权 quality.speed 写入 {revision}，网关在管理锁内核验并移除版本，领域方法接收 {}，立即返回 {running:true}，禁用或冷却时返回 speed_disabled 或 speed_busy。speed.minutes 为 0 仅手动或 60–10080 定时，手动间隔至少 300 秒。speed.download.url 支持 GET 和 HEAD，speed.upload.url 接受 POST，均使用 HTTP(S)。每方向最多 4 MiB，整次最多 30 秒，空载与传输中 HEAD 估算响应时间，缺测为 null。测速不会扣减 WAN 计数。

summary.wan 取 up、down 或空串。probes 每项包含 id、kind、path、state、ipv6、at、samples、rtt、jitter、lossPct、dns、connect、response。state 为空时尚未达到连续次数。超过两个探测间隔后实时结果失效，下次探测重新计算统计窗口和连续次数。WAN 样本超过 300 秒时省略 wanDown 信号。采样恢复时与保留历史中的同接口同地址族最近地址去重。ipv6 只识别显式 IPv6 目标。rtt 是成功请求总耗时的均值，response 是最近一次从请求开始到首字节的时间。HTTP 代理场景下 DNS 和建连可能只反映代理端点。信号 rtt、jitter、lossPct 按有值的目标等权平均。

issues 为字符串数组，冒号前为类别，后为目标 id 列表或 telemetry。wan 表示接口离线，或显式 IPv4 和 IPv6 直接目标均有失败且没有已确认正常的直接目标。仅测单栈时另一地址族未知，域名目标不作为地址族证据。dns、ipv6 表示该类已确认的直接目标均失败。proxy 表示显式代理请求失败，target 表示仅一个直接目标失败且另有成功目标。latency 表示平均耗时至少 200 ms，loss 表示至少三次探测且失败率达到 10%，congestion 表示抖动至少 50 ms 且伴随失败。各项可能同时出现，无法据此确定根因。

speeds 每项含 at、ok、down、up、idle、loaded、downBytes、upBytes。速率单位为 Mbps，延迟单位为 ms。loaded 取上下行传输期间成功完成的 HEAD 中较慢的一次。上传从首次读取请求体计时到请求写完，不含等待服务端应答的时间。仅在完整写入且响应成功时报告上传速率。短传输可能来不及完成 HEAD，结果仅反映到指定服务的短时吞吐。

隐私模式隐藏配置和测速操作，不读取配置。删除目标导致位置变化后必须重填掩码地址，HTTP 目标可关闭代理改为直连。

有效样本以各出口的 known 和 up 判定，其他计量缺项不影响 WAN 状态。每个接口的 IPv4 和 IPv6 首次地址只建立历史基线，以后地址变化才发布 wan.ip。时钟回拨后从当前时间重建观测基线，裁去重叠的未来覆盖。

同名 WAN 在有效采样中短暂变为未知时，最多保留上次明确状态 60 秒，供 netifd 确认接口转换。未知样本不续期，不延用旧 uptime，不补算未知时段覆盖。再次明确时按确认时间记录断开或恢复，只有已确认离线后恢复才跨未知时段记录重拨。接口不再被选中、采样无效、时钟回拨或重启都会清除该转换依据。其他已知在线出口仍可独立证明整体在线。

修改代理路径时，若 HTTP 目标 URL 不变，必须重新输入该地址，并在本次请求的目标对象中将 secret 设为同一明文 URL。平台会先解开掩码，模块据此字段确认用户重填了地址，校验后立即移除 secret。隐私模式同时隐藏探测目标标识。

快照以 lastSpeed 保存最近一次启动时间，包括未完成的测速。禁用、变更测速配置或关闭服务会取消在途测速，不计失败，不发完成通知。测速设置独立于探测窗口。

采样结束时间用于 WAN 历史。探测结果以运行时当前时间判断是否过期，晚到的采样不会覆盖较新的探测结果。quality.redials 按最近一小时 (t−3600,t] 的事件统计，各出口在同一秒内分别计数。快照的 redials 按秒合并为 at、count，最多 3600 项，独立于 512 条事件明细。旧快照仅从仍保留的明细恢复已有计数。

区间在线率按有观测覆盖的秒数加权。每日在线率至少有两天有效数据、测速至少有两次上下行均成功的记录时，分别显示趋势。无覆盖的日期和未完成的测速标记为缺测，不按零值绘制。测速按记录顺序排列，柱间距不表示时间间隔。自动刷新保留历史展开状态和编辑草稿，保存失败可直接重试。

实时 WAN 和探测信号、最近一小时重拨均按运行时钟判断。重启时剔除晚于新基线的接口地址。下载至少收到 64 KiB、上传完整发送 4 MiB 且两端响应成功才算测速完成。下载不足时保留实际载荷，下载速率为空，不进入成功趋势。测速仍是短时估算。summary.lastSpeed 为最近启动的 Unix 秒，零表示无记录，与所选区间无关。

summary 另返回 probeHistory、probeEvents、probeOldest。实时 probes 和 issues 不受查询区间影响。快照保留最近 2048 次单目标观测，同轮一起淘汰，旧快照不补数据。probeOldest 为最早保留的观测时间，无记录时为 0。快照只含观测时间、标识、协议、路径、状态、实测时延与诊断标记，不含地址、域名或代理凭据。

probeHistory 先按 [from,to) 选取原始观测，再按时间分至最多 96 个等宽时段（末段可短），每个时段按目标标识、协议和路径分组。每项含 from、to、id、kind、path、samples、rtt、jitter、lossPct。rtt 为成功观测平均毫秒，jitter 为同一时间桶内同一目标连续成功观测的 RTT 绝对差均值，不跨桶配对，无有效样本对时为 null，失败率按失败次数占比。无样本的时段不返回行，缺失时延为 null。相同标识、协议与路径会合并，更换目标地址时建议更换标识。

probeEvents 按时间记录 at、id、kind、path、state、event、issues。down 和 recovered 表示达到阈值的离线和恢复，observed 表示查询起点仍有异常或诊断依据变化，不能据此推断准确的故障开始时间。issues 是当轮受影响目标的诊断类别，沿用实时窗口的推测条件。配置变更、重启或采样间断后重新确认，不把失去覆盖当作恢复。接口离线历史仍取 changes 和 days。

测速启动后页面以两秒间隔检查状态，最多 18 次，退出页面即停止。配置冲突时保留草稿，用户可明确放弃草稿并重读配置。表单保存和手动测速均显式携带该表单读取或保存时取得的 revision。缺少版本或收到 config_changed 时暂停两项操作，重新读取前不自动重试。

恢复测速快照时，下载不足 64 KiB 或上传未满 4 MiB 将清除相应方向的速率，保留实际载荷。任一方向缺少有效速率时按未完成处理。历史查询等待质量状态锁时响应取消与超时。
