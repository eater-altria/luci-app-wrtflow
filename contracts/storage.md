# 历史存储接口

平台在采集锁内调用 `h.snapshot() *History`，锁外只读查询和保存。快照复制实体、帧头与峰值索引，共享不可变计数和峰值数组。平台串行调用同一 Store 的方法，恢复时暂停采集和保存，成功后替换历史。管理写入、路径配置、恢复二次确认、手动和定时触发由平台负责。备份前先保存快照。仅恢复历史，不包含配置或凭据。

- `h.setBudget(readings, frames int)` 限制值数与帧数，非正值采用默认值。按最老数据优先降精度，仍超限时淘汰，limited 标记预算压力。保留天数是额外上限。UTC 分层以 1 小时、24 小时、90 天、365 天和 1825 天为界，依次采用原始采样、分钟、15 分钟、小时、天和自然月。断点和覆盖变化保留独立帧。
- `h.peak(from, to int64, key string) (down, up float64, downAt, upAt int64)` 返回两个方向的实测峰值 B/s 和采样起始 Unix 秒，含 devices 同时刻合计。仅返回落在半开区间内的已保存峰值。部分聚合桶无法还原次峰，旧档无峰值，缺失时间为 0。覆盖秒见 query 的 Covered、ClientSeconds 和 Series 第五列。
- `s.maintain(h *History, now int64) error` 保存并整理过期与超额分段。load、save 保持原签名。历史目录须为 validStorage 认可的专用路径，/mnt 下必须有实际挂载。损坏分段跳过并告警。
- `s.backup(dest string, now int64) (string, error)` 接收目录，空串采用历史目录。外部路径采用 validStorage 规则，例如 /mnt/unraid/wrtflow。返回生成的绝对文件路径。备份和回退文件独立于在线分段配额，需另行保管。校验用于检测损坏，不能认证来源。
- `s.restore(path string, now int64) (*History, error)` 接收上述完整路径，拒绝路径穿越和符号链接。平台只允许用户已配置的可信目录。校验通过后先在历史目录备份原分段，恢复中断由下次 load 继续。沿用最近 load 或 save 的保留期和预算。恢复后可重新选择原备份回退。

## 增量保存边界

平台串行执行保存操作。取得采集写锁后调用 `frozen := h.checkpoint()`，释放锁后调用 `s.save(frozen, now, compact)` 或 `s.maintain(frozen, now)`。前一次保存返回后才能取下一次保存快照。查询仍调用 `snapshot()`。同步独占历史时也可以直接保存原实例。降采样保留已提交和正在保存的边界。回拨时保留同小时内互不重叠的数据，冲突返回错误，冲突段不推进水位。

峰值时间戳非零表示实测样本，截断聚合桶时可能缺失区间内的次峰。图表对超过两天的粗粒度帧按 UTC 自然月分桶，Step 至少为 Resolution。
