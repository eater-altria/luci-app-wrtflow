# analytics.report

只读，无独立配置、采集或快照。输入为对象，必填 from、to（Unix 秒，左闭右开，1970 至 2100，最多 366 天加两小时）和 zone（浏览器 IANA 时区）。可选 compare 为同限制的 {from,to}。浏览器按本地日、周、月平移起点与末秒，短月截到月末，若区间折叠则改用等时长，允许自选。两期时长不同或任一期覆盖不完整时，页面提示合计不可直接比较，展示按实际覆盖时间计算的均速变化。keys 可附加最多六个不同的逻辑设备或接口键。step 为曲线最小秒数，默认自动，最多 86400，实际取指定值、自动值与 WAN 及所选曲线源帧跨度中的最大值并保证最多 240 点。billDay 为 1 到 31，默认 1，短月取最后一天。账期从当地账单日第一个有效时刻开始，午夜重复时取首次。

返回 current、可选 previous（WAN 摘要），各含 from、to、covered、resolution（最长 WAN 源帧秒数）、bytes、average、peak、measured、p95、windows、utilPct。方向 down、up 和合计 total 独立计算。平均速率按覆盖秒数，peak 取相交源帧均速的最大值。95 分位使用 Unix 对齐的完整 900 秒窗口，剔除缺测与边缘窗口，至少 20 窗，升序取第 ceil(0.95 N) 个。利用率按已设方向带宽计算并封顶 100%。无数据为空。长帧按整数前缀差分配。

本期与对比期 WAN 摘要以及本期各条曲线均返回 peak 和 measured。measured 按方向给出存储索引中保留的实测峰值 down、up（B/s）及对应采样起始秒 downAt、upAt。时间须落在查询区间内。部分聚合桶可能无法还原次峰，缺失方向省略，旧档或无有效索引时整个 measured 为 null。方向峰值可能发生在不同时间，不提供实测合计。多 MAC 曲线标记 merged 为真，只提供同一源帧内成员求和后计算的聚合峰值 peak。页面切换区间会立即请求新报告，迟到的旧结果不参与渲染或导出。

返回 step、lines（WAN 与所选键，points 为 [起,止,下,上,覆盖秒]，零覆盖时忽略数值）、events、calendar（本地日期映射）、heat（周一零点起 168 格，重复小时合并，跳时无覆盖），两种热力格均含 down、up、covered。billing 含当前账期 from、to、截至 now 的 covered、bytes 及 estimate，至少一天覆盖且覆盖率达 80% 才按覆盖均速线性估算全期。

devices、groups、interfaces 按本期合计降序，含 key、name、bytes、covered、live（最近 30 秒内最新有效样本的速率，样本须完整落在本期），终端及组按同维度已测合计计算 sharePct。只列出本期有采样记录的接口和终端，以及生命周期或历史发现时间与本期终端采集覆盖相交的已知终端。终端采集有效时稀疏缺项计空闲。按发布顺序首次归属去重，缺目录时按原始键与未分组回退，fallback 标记。浏览器导出报告 JSON 与排行 CSV，两者均省略 live。请求期间禁用导出，失败后清除旧报告。隐私模式屏蔽导出，同一页面内按键保持匿名编号。目录及成员各限 4096，历史沿用存储上限。非法参数返回 invalid_arguments，超限返回 analytics_limit，缺历史服务返回 analytics_unavailable，支持上下文取消。
