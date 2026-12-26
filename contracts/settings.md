# 系统与存储设置

页面入口为 #settings。页面使用外壳的 ctx，在 #settings 内读取当前运行状态，时段筛选不改变系统配置。所有时间戳均为 Unix 秒，界面按浏览器时区显示。未知值显示为破折号。只读会话允许查看状态和配置，禁止提交。隐私模式隐藏路径、备份名和问题原文，禁止修改存储策略或选择备份。

## 配置与运行状态

通过 ctx.config 和 ctx.save 分别读取、提交 system 和 storage，提交完整的单模块配置。刷新保留未提交的输入。system 包含 profile（lite、standard、advanced）、interval（整数 1–15 秒）、saveMinutes（整数 1–1440 分钟）、downMbps 和 upMbps（0–1000000，允许小数，0 表示未配置）。system.status 接受空对象，返回 started、now、last、clockStable、profile、budgets、issues 等。每种档位的 heapMiB、readings、frames、readers 由服务端提供，分别表示内存预算、读数、帧数与并发读取上限。

storage 包含整数 days（1–36500 天）、limitMiB（1–4096）、backupHours（0–8760 小时，0 停用定时备份）、backupCount（1–32）、backupDir 和可选字符串 backupMount。备份目录留空表示与历史同目录，否则应位于 /mnt/、/tmp/、/etc/ 或 /usr/lib/ 下，以 /wrtflow 结尾，禁止路径回退。历史目录由原 LuCI 设置页维护。

使用 /mnt 下的备份目录时，backupMount 留空要求直接父目录为真实挂载点。若 /mnt/nas 是实际挂载点，archive 是普通子目录，可将 backupDir 设为 /mnt/nas/archive/wrtflow，backupMount 设为 /mnt/nas。页面按完整路径段校验父子关系，服务端核实实际挂载与权限。其他路径以及跟随历史目录时，backupMount 为空字符串。

## 存储任务

storage.status 接受空对象，返回 path、bytes、limit、earliest、estimatedDays、writtenBytes、lastSave、problem、busy、jobId、jobs、lastOp、lastResult、lastAt、nextBackup 和 backups。备份项使用 name、ref、at、bytes、kind，类型为 manual、scheduled 或 local。name 为服务器提供的相对标识，按原值回传。

| 方法 | 参数 | 用途 |
| --- | --- | --- |
| storage.backup | {} | 创建历史备份 |
| storage.restore | {name, ref, confirm:"restore"} | 从所选备份替换历史 |
| storage.delete | {name, ref, confirm:"delete"} | 删除所选备份 |
| storage.maintain | {confirm:"maintain"} | 整理过期与超额历史 |

恢复、删除和清理均需用户确认。恢复与删除都要携带最新清单提供的 ref。提交返回 accepted 为 true 仅表示已接收。页面重新读取状态，核对 jobs 中同一 jobId 的操作、结果和时间。保留最近 8 条管理任务。无法验证的结果保留为待核实，不自动重发写入。备份仅包含历史，不包含配置或凭据。
