# I01 页面与图表扩展

构建时扫描 web/features 下的同名 JS 和可选 CSS。支持 devices、analytics、quality、services、alerts、diagnostics、settings、integrations。入口导出 mount(root, ctx)，可异步返回清理函数。devices 位于原终端页，其他模块独占内容区。模块在 root 内查询元素，使用独立 CSS 前缀。页面离开时 signal 中止，root 移除，迟到的清理函数仍会执行。

ctx 沿用 CONTRACTS.md。read、write、config、save 由 connect(signal) 提供。refresh(fn) 注册无参数刷新函数，返回退订函数。刷新时从 ctx 重新读取 from、to、now、target、data、bits、privacy。data 是原始 Result，未就绪时为 null。隐私模式下模块自行遮蔽身份信息，禁止在消息、导出和图表中暴露原始身份。切换时段不会重建表单。go(view,target?) 接受原始键。toast(text) 仅显示文本。

devices 可调用 ctx.updateDevices({names,visible,pinned})。names 为原始键到别名的对象或 Map，visible 为允许显示的原始键数组或 null，pinned 为有序键数组。仅更新提供的字段。搜索与筛选取交集，置顶优先于列排序。过滤只影响列表，不改变历史总量。离开页面后清空筛选和置顶。

外壳以 system.summary 和 {zone} 读取概览。today、month 含 down、up、covered，online 为在线数，downMbps、upMbps 为带宽，signals 为信号表，events 含 at、kind、key、message、level，issues 含 level、message，activeAlerts 为告警数。缺测显示破折号。

从 web/chart.js 导入 multiChart(root, {lines,events,bits,metric,onSelect})，调用返回值释放监听和容器。每条线提供 key、name、color 和按时间升序的 points。点为 [开始秒,结束秒,下载字节,上传字节,覆盖秒]。speed 按覆盖秒显示双向合计速率，bytes 显示合计流量。零覆盖或时间间隙断线。事件传入 at、kind、message。点击曲线或图例调用 onSelect(key)。调用方负责脱敏名称和事件。

## 隐私与时段切换

隐私开关在本页或其他标签页发生变化时，外壳同步中止并移除旧功能页面，随后使用新上下文重新挂载。未保存的编辑随旧页面一起清除。隐私模式下 writable 为 false，write 和 save 拒绝提交。关闭隐私后按新会话重新判断权限。

周期刷新仍串行执行。分析页显式切换时段时，新读取可抢占原读取，旧请求失效，页面挂载信号和编辑表单保持有效。模块应在刷新中重新读取 ctx.from 和 ctx.to，并通过请求序号避免旧回调更新界面。

分析页最多查询 366 天加 2 小时，其他页面最多查询 93 天。从分析页进入其他页面时，超过上限的自定义时段保留原结束时间，开始时间调整到 93 天前，页面显示提示。

## 设备历史刷新

设备页的 ctx.from 和 ctx.to 取当前主图返回的 data.from 和 data.to，ctx.now 仍表示当前时间。设备更新、合并或拆分成功后调用 ctx.invalidateHistory()。方法同步返回 undefined，调用方无需等待。外壳重新请求 /data，更新图表、列表与导出数据，再通知已注册的刷新回调。暂停时重读原画面的绝对区间，自定时段沿用用户输入，保留筛选和暂停状态。页面卸载后旧回调失效。仅在写入成功后触发失效，避免在每次读取后循环触发。

## 跨标签页写入与导出

设备写入开始时，外壳通知同源标签页，让设备和分析页面立即停止导出，并关闭已打开的旧导出对话框。订阅方通过 `ctx.watchHistory(fn)` 注册失效通知，卸载时执行返回的注销函数。读取前保存 `ctx.historyRevision`，渲染结果和下载前都调用 `ctx.historyCurrent(version)`，仅当前页面、没有待确认的写入且版本一致时可用。该版本只用于浏览器页面，不能用作配置或设备的服务端版本。

设备写入开始后，分析页撤下已展示的摘要、排行、曲线和热力图，显示核对提示，保留编辑中的表单。核对期间，读取结果即使成功返回也不能发布、缓存为暂停时可回放的报告或用于导出。收到成功回执后，按原时段重读，暂停和自定区间保持不变。写入结果未知时只读核对设备版本，批量写入逐页检查目录是否一致。无法确认时继续显示提示并暂停导出。

外壳通过 localStorage 和 BroadcastChannel 分别通知同源标签页。共享标记只含随机操作标识和期限，不含 MAC、名称或配置。完成令牌与待处理标记分别写入和清理。配额耗尽时仍尝试删除本次标记，释放空间后再尝试保存完成令牌。同一操作的确认优先于滞留的待处理标记，不解除其他操作的保护。重新加载时清理超过一分钟的标记，已打开的页面不能靠超时解除保护。

本地存储不可用时，广播仅覆盖当时已打开并能接收消息的标签页。只有完成消息到达时，接收方也要重新读取历史。广播不可用时依赖存储通知，两者都不可用时保护范围限于当前标签页。
