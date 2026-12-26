# 历史存储接口

平台在采集锁内调用 `h.snapshot() *History`，锁外只读查询。保存使用下文的 checkpoint。快照复制实体、帧头与峰值索引，共享不可变计数和峰值数组。平台串行调用同一 Store 的方法，恢复时暂停采集和保存，成功后替换历史。管理写入、路径配置、恢复二次确认、手动和定时触发由平台负责。备份前先保存快照。仅恢复历史，不包含配置或凭据。

- `h.setBudget(readings, frames int)` 限制值数与帧数，非正值采用默认值。按最老数据优先降精度，仍超限时淘汰，limited 标记预算压力。保留天数是额外上限。UTC 分层以 1 小时、24 小时、90 天、365 天和 1825 天为界，依次采用原始采样、分钟、15 分钟、小时、天和自然月。断点和覆盖变化保留独立帧。
- `h.peak(from, to int64, key string) (down, up float64, downAt, upAt int64)` 返回两个方向的实测峰值 B/s 和采样起始 Unix 秒，含 devices 同时刻合计。仅返回落在半开区间内的已保存峰值。部分聚合桶无法还原次峰，旧档无峰值，缺失时间为 0。覆盖秒见 query 的 Covered、ClientSeconds 和 Series 第五列。
- `s.maintain(h *History, now int64) error` 保存并整理过期与超额分段。load、save 保持原签名。历史目录须为 validStorage 认可的专用路径，/mnt 下必须有实际挂载。损坏分段跳过并告警。
- `s.backup(dest string, now int64) (string, error)` 接收目录，空串采用历史目录。外部路径采用 validStorage 规则，例如 /mnt/unraid/wrtflow。返回生成的绝对文件路径。备份和回退文件独立于在线分段配额，需另行保管。校验用于检测损坏，不能认证来源。
- `s.restore(path string, now int64) (*History, error)` 接收上述完整路径，拒绝路径穿越和符号链接。平台只允许用户已配置的可信目录。校验通过后先在历史目录备份原分段，恢复中断由下次 load 继续。沿用最近 load 或 save 的保留期和预算。恢复后可重新选择原备份回退。

## 增量保存边界

平台串行执行保存操作。取得采集写锁后调用 `frozen := h.checkpoint()`，释放锁后调用 `s.save(frozen, now, compact)` 或 `s.maintain(frozen, now)`。前一次保存返回后才能取下一次保存快照。查询仍调用 `snapshot()`。同步独占历史时也可以直接保存原实例。降采样保留已提交和正在保存的边界。回拨时保留同小时内互不重叠的数据，冲突返回错误，冲突段不推进水位。

峰值时间戳非零表示实测样本，截断聚合桶时可能缺失区间内的次峰。图表对超过两天的粗粒度帧按 UTC 自然月分桶，Step 至少为 Resolution。

## 内存与写入统计

历史值数还受 Go 运行时内存软限制约束。按每个值和峰值共 64 字节估算，最多分配软限制的四分之一，其余留给帧头、实体、并发快照、编解码和垃圾回收。该估算不能保证进程 RSS 上限。单日临时聚合超过 32768 个值或 4096 帧时保留小时分段，继续执行过期与配额清理。

`s.writtenBytes` 累计本进程成功替换的历史分段压缩字节，包含重复写入同一小时的成本。平台读取时需和 Store 写入串行。该指标不含文件系统元数据、备份、恢复和底层闪存写放大。

## 保存回执与极限预算

调用方继续在采集写锁内取 `frozen := h.checkpoint()`，锁外串行执行 `s.save(frozen, now, compact)` 或 `s.maintain(frozen, now)`。方法返回前自动回执，每个已同步小时推进 durable，失败释放本次 pending，已替换但目录同步未确认的分段保留单独的重试边界。如果取出快照后取消且未调用这两个方法，调用 `frozen.cancelCheckpoint()`。同一时刻仅允许一份保存快照在途。

未提交的整点边界在降采样时单独保留，历史预算之外最多暂存 8 个待提交边界帧，每帧至多 maxEntities + 1 个值。连续断盘、覆盖频繁变化或更小预算仍可能触发淘汰，limited 表示容量压力。原始采样本身跨整点时按整数前缀比例估算两侧字节，聚合桶内部的查询同样是估算值。

## 冷启动挂载

平台在首次 load 前设置 `Store.mountPoint`，在外置备份或恢复前设置 `Store.backupMountPoint`，两者均为持久化配置中的绝对挂载点。非 /mnt 路径留空。/mnt 下留空默认要求 wrtflow 的直接父目录是挂载点。若 /mnt/data/usb/wrtflow 属于 /mnt/data 卷内的普通子目录，显式填写 /mnt/data。若 usb 是独立卷，填写 /mnt/data/usb 或留空。选择的挂载点必须是实际覆盖目标路径的最深挂载点。运行中更换卷需重建 Store，重启后按配置路径校验，不验证卷 UUID。
