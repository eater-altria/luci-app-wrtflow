# I01 页面与图表扩展

构建时扫描 web/features 下的同名 JS 和可选 CSS。支持 devices、analytics、quality、services、alerts、diagnostics、settings、integrations。入口导出 mount(root, ctx)，可异步返回清理函数。devices 位于原终端页，其他模块独占内容区。模块在 root 内查询元素，使用独立 CSS 前缀。页面离开时 signal 中止，root 移除，迟到的清理函数仍会执行。

ctx 沿用 CONTRACTS.md。read、write、config、save 由 connect(signal) 提供。refresh(fn) 注册无参数刷新函数，返回退订函数。刷新时从 ctx 重新读取 from、to、now、target、data、bits、privacy。data 是原始 Result，未就绪时为 null。隐私模式下模块自行遮蔽身份信息，禁止在消息、导出和图表中暴露原始身份。切换时段不会重建表单。go(view,target?) 接受原始键。toast(text) 仅显示文本。

devices 可调用 ctx.updateDevices({names,visible,pinned})。names 为原始键到别名的对象或 Map，visible 为允许显示的原始键数组或 null，pinned 为有序键数组。仅更新提供的字段。搜索与筛选取交集，置顶优先于列排序。过滤只影响列表，不改变历史总量。离开页面后清空筛选和置顶。

外壳以 system.summary 和 {zone} 读取概览。today、month 含 down、up、covered，online 为在线数，downMbps、upMbps 为带宽，signals 为信号表，events 含 at、kind、key、message、level，issues 含 level、message，activeAlerts 为告警数。缺测显示破折号。

从 web/chart.js 导入 multiChart(root, {lines,events,bits,metric,onSelect})，调用返回值释放监听和容器。每条线提供 key、name、color 和按时间升序的 points。点为 [开始秒,结束秒,下载字节,上传字节,覆盖秒]。speed 按覆盖秒显示双向合计速率，bytes 显示合计流量。零覆盖或时间间隙断线。事件传入 at、kind、message。点击曲线或图例调用 onSelect(key)。调用方负责脱敏名称和事件。
