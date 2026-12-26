# WRTFlow 2 安装、升级与回滚

首次安装从第 1 节开始。已有数据时，先做第 2 节的停机快照，再覆盖安装。只想换盘请看第 5 节。遇到 `legacy_empty_recovery_required` 时，先停止服务，直接看第 6 节。

**保留旧包、原始历史目录和配套私有状态，直到完成两次启动核验。** 本文命令用于路由器本机的 root Shell。示例路径、包名和校验值要按实际情况替换。遇到失败立即停下，先查明原因。停机期间没有采样，历史中会出现空档。

## 1. 确认固件和安装包

```sh
cat /etc/openwrt_release
date
df -h / /tmp
if command -v apk >/dev/null; then
    apk --version
    cat /etc/apk/arch
    apk info -e luci-app-wrtflow
elif command -v opkg >/dev/null; then
    opkg print-architecture
    opkg status luci-app-wrtflow
fi
```

首次安装时查不到已装包属正常。按固件实际使用的包管理器选择文件。APK 使用 `luci-app-wrtflow-版本.架构.apk`，IPK 使用 `luci-app-wrtflow_版本_架构.ipk`。按完整架构名匹配，例如 `aarch64_generic` 或 `x86_64`。不要混用格式、强制跨架构安装或跳过依赖。

包依赖 `luci-base`、`luci-mod-status`、`ucode-mod-fs`、`nftables-json`、`kmod-nft-core`、`rpcd` 和 `ucode-mod-ubus`。从与当前固件、内核匹配的源补齐依赖。先确认有足够空间存放安装包、解包内容和历史副本。

将可信来源的包上传到 `/tmp/`。下文示例使用构建脚本默认版本和 x86-64 文件名，实际版本以手头的包为准。请从可信发布记录或自己的构建记录独立取得 SHA-256。升级前也要备好可用的原版本包和校验值，放到路由器之外。

## 2. 升级或恢复前做停机快照

1. 记录原版本、服务是否自启、是否正在运行、时区、历史和备份路径。保留一段已结束且仍在保留期内的记录，记下起止 Unix 秒、上下行字节和覆盖秒数。选择同一个 WAN 或设备口径，便于之后对账。
2. 已运行 2.x 时，在 **系统设置 → 备份与恢复** 点 **立即备份**，等对应任务成功，记录文件名、时间和大小。另存可信副本。若当前服务已经故障，不要为此反复启动，先保全现场。
3. 通过 SSH 检查路径和服务。未设置 `history` 时采用默认值。若历史位于外接盘，先按第 5 节核对实际挂载。

```sh
/etc/init.d/wrtflow enabled && echo enabled
/etc/init.d/wrtflow status
uci -q get wrtflow.main.wan
uci -q get wrtflow.main.lan
H="$(uci -q get wrtflow.main.history || echo /usr/lib/wrtflow)"
printf 'history=%s\n' "$H"
uci -q get wrtflow.main.mount
ls -la "$H"
df -h /etc "$H"
```

4. 等待正在进行的任务结束，执行 `/etc/init.d/wrtflow stop`。用 `/etc/init.d/wrtflow running` 和 `pidof wrtflow` 确认守护进程已经退出。不要强杀或在停机完成前拔盘。检查停机日志，最后一次保存失败时，内存中新采集的数据可能尚未落盘。
5. 在独立、已挂载且仅管理员可读的介质上创建一个新快照。以下示例假定 `/mnt/rescue` 是独立挂载点，且不在历史目录内。先人工核对卷身份。沿用上面的 `H`，确认它是预期的绝对路径且没有符号链接。若目录意外为空或不存在，先排查挂载，不要创建空目录替代原卷。

```sh
(
    set -eu
    umask 077
    test -n "$H"
    test -d "$H"
    test "$(cd "$H" && pwd -P)" = "$H"
    if pidof wrtflow >/dev/null; then exit 1; fi
    awk '$5=="/mnt/rescue"{ok=1} END{exit !ok}' /proc/self/mountinfo
    D="$(mktemp -d /mnt/rescue/wrtflow-snapshot.XXXXXX)"
    printf '%s\n' "$H" > "$D/history-path"
    set -- etc/config/wrtflow
    if [ -d /etc/wrtflow.d ]; then set -- "$@" etc/wrtflow.d; fi
    tar -cf "$D/config.tar" -C / "$@"
    tar -cf "$D/history.tar" -C "$H" .
    cd "$D"
    tar -tf config.tar >/dev/null
    tar -tf history.tar >/dev/null
    sha256sum config.tar history.tar history-path > SHA256SUMS
    sync
    sha256sum -c SHA256SUMS
    pwd
)
```

仅在命令成功且输出快照目录后继续。若原路径含符号链接或缺失，先查明原因。记录输出目录，在另一台可信设备上复核校验值。另行复制历史根目录之外的手动和定时备份。快照包括隐藏文件，可能包含设备标识、私有地址、令牌和密码，应加密保管。只复制 `*.wfg` 会遗漏迁移凭证和未完成的恢复事务。WFB1 备份仅含历史，不含 UCI、设备档案等模块状态或凭据。

## 3. 首次安装或原位覆盖

已有安装时保留原包和数据，直接安装新包。升级脚本会停止服务，在已启用自启时重新启动。若要先核对配置再启动，记录原启用状态，在第 2 节停机后执行 `/etc/init.d/wrtflow disable`。首次安装脚本会启用并启动服务。

**APK 固件**。下面的 `--allow-untrusted` 仅用于已核验且来源可信的未签名本地包。已受信任的签名包可去掉该选项。预演出现意外删除或依赖变更时不要继续。

```sh
(
    set -eu
    cd /tmp
    PKG="luci-app-wrtflow-2.0.0-r1.$(cat /etc/apk/arch).apk"
    SHA='替换为该文件的64位十六进制SHA256'
    printf '%s  %s\n' "$SHA" "$PKG" | sha256sum -c -
    apk --no-network add -s --allow-untrusted "./$PKG"
)
```

确认预演无误后，在同一可信目录复核同一文件，执行安装。下面的示例需替换校验值。

```sh
(
    set -eu
    cd /tmp
    PKG="luci-app-wrtflow-2.0.0-r1.$(cat /etc/apk/arch).apk"
    SHA='替换为该文件的64位十六进制SHA256'
    printf '%s  %s\n' "$SHA" "$PKG" | sha256sum -c -
    apk --no-network add --allow-untrusted "./$PKG"
)
```

**opkg 固件**。使用与 `opkg print-architecture` 匹配的 IPK。

```sh
(
    set -eu
    cd /tmp
    PKG='luci-app-wrtflow_2.0.0-r1_x86_64.ipk'
    SHA='替换为该文件的64位十六进制SHA256'
    printf '%s  %s\n' "$SHA" "$PKG" | sha256sum -c -
    opkg install "./$PKG"
)
```

检查 `/etc/config/wrtflow`，对照可能生成的 `wrtflow.apk-new` 或 `wrtflow-opkg`，手工合并所需字段。保留原有网络名、转发规则和历史路径。若此前临时禁用了自启，按原设置执行 `/etc/init.d/wrtflow enable`。需要运行且尚未启动时执行 `/etc/init.d/wrtflow start`。原本停用的实例可继续停用。

## 4. 确认旧数据迁移到了哪里

设 `H` 为 UCI 指定的历史根目录。正常的纯 v2 历史直接使用该目录。发现 v1 分段时，服务会检查整个来源集合，在独立目录建立活动副本，并保留旧文件。首次迁移发现有效的待恢复日志时，按该事务建立副本。不要把旧目录和新目录中的字节相加。

| 位置 | 用途 |
|---|---|
| `/etc/config/wrtflow` | UCI 主配置及 relay 规则 |
| `/etc/wrtflow.d/` | 模块配置和 `state/` 私有状态 |
| `/etc/wrtflow.d/state/migration-*.json` | 绑定配置历史路径的本机迁移凭证 |
| `$H/.wrtflow-v2/origin.json` | 初始来源和迁移副本记录 |
| `$H/.wrtflow-v2/wrtflow/` | 迁移后的活动历史，含 `.migration-id` |
| 活动目录的 `.restore.wfb` | 已授权但尚未完成的恢复日志 |

**UCI 继续指向原根目录。** 不要改成隐藏的活动子目录。迁移期间需同时容纳原件、活动副本和临时文件。恢复还需要备份副本、解包空间和恢复前回退备份。历史写入检查至少 12 MiB 的剩余空间预留，不能只按在线配额安排磁盘。私有目录宜由 root 所有，权限 0700，私有文件 0600。

检查第 7 节的 `path`、`legacyBytes`、`legacyChanged` 和迁移信号。旧版回滚后若继续采集，再升级可能出现两条不同时间线。先分别保留，核对缺口后选择可信备份。不要拼接日档、小时档和五分钟分片。相同区间的不同计数、不能完整核对的重叠或缺失来源可能阻止加载。遇到此类问题请暂停清理，保留所有来源及日志。

## 5. 使用外接盘或更换历史路径

先检查 `cat /proc/self/mountinfo`、`df -h /mnt/data` 和卷标或 UUID，确认目标可写、挂载能在重启后恢复。空挂载目录本身不能证明磁盘在线。服务检查实际挂载点及运行期间的目录身份，跨重启仍需管理员核对卷身份。

- 专用目录应位于 `/mnt/`、`/usr/lib/`、`/etc/` 或 `/tmp/` 下，以 `/wrtflow` 结尾，不使用符号链接或路径回退。`/tmp` 不适合持久历史。
- `/mnt/data/wrtflow` 的直接父目录已挂载时，挂载点可留空。若 `/mnt/data/archive` 是普通子目录，历史为 `/mnt/data/archive/wrtflow`，挂载点填 `/mnt/data`。存在嵌套挂载时使用实际覆盖目标的最深挂载点。非 `/mnt/` 路径留空。
- 仅更换备份位置时，在 **系统设置 → 存储策略** 设置备份目录和备份挂载点。留空则跟随活动历史目录。手动与定时目录分别校验，定时文件位于目标下的 `scheduled/wrtflow/`。确认一次手动备份成功，再检查计划任务。
- 历史根目录由 LuCI **采集与历史目录** 或 UCI 管理。默认逻辑网络为 `wan`、`lan`。初始 `days=3650`、`limit=16`，容量单位 MiB。保存应用内存储策略后，天数和容量以持久化模块配置为准。

**换路径不会搬运数据。** 已迁移的凭证与原路径绑定。建议在旧实例先把 WFB1 备份放到新旧实例均可访问的独立备份目录，再完成第 2 节快照。停止服务，确认新历史目录专用、为空且没有旧迁移记录，按实际路径修改以下示例。

```sh
(
    set -eu
    awk '$5=="/mnt/data"{ok=1} END{exit !ok}' /proc/self/mountinfo
    uci set wrtflow.main.history='/mnt/data/archive/wrtflow'
    uci set wrtflow.main.mount='/mnt/data'
    uci commit wrtflow
    /etc/init.d/wrtflow start
)
```

如果曾经配置过此路径，先检查是否存在绑定该路径的私有凭证。切勿删除旧凭证来启动空目录。先核对新活动路径，再通过 **备份与恢复 → 恢复所选备份** 恢复已确认的备份。恢复会替换现有历史，安排在维护窗口，确认备份之后到恢复前新增数据的取舍。恢复前保留旧盘及原路径配置。改回非外接路径时，删除已存在的挂载设置 `uci delete wrtflow.main.mount`，再提交并重启服务。

## 6. 旧版空迁移凭证的离线恢复

仅适用于 `migration.recoveryRequired=1`、事件 `system.migration` 提示旧凭证无法确认空目录成因的实例。旧版可能已经正常清空，也可能遗失分段。凭证不足时服务会保护现场。**没有可信备份、原卷身份不明或已有未完成事务时，停止操作。** 不要编辑凭证的代次或空目录标记，不要从旧根目录直接回填。

1. 完成第 2 节停机和独立快照。确认系统时间、实际挂载、历史配额和空间。检查原路径、`origin.json`、`.migration-id` 与本机私有状态均来自同一套安装。若已存在恢复日志，先查明事务，不执行下面的发布步骤。可用以下只读命令定位路径对应的私有凭证。若 UCI 无法正常读取，先修复配置，不能凭默认值推断实际路径。

```sh
H="$(uci -q get wrtflow.main.history || echo /usr/lib/wrtflow)"
ID="$(printf '%s' "$H" | sha256sum | cut -d ' ' -f 1)"
ls -l "/etc/wrtflow.d/state/migration-$ID.json"
ls -la "$H/.wrtflow-v2/wrtflow"
```

2. 选择来源可信、时间范围正确且未超当前配额的 WFB1 文件。优先用独立保管的整文件 SHA-256 校验。内部校验只能发现内容损坏，不能证明来源。恢复会用所选历史替换活动数据。
3. 仅在管理员独占目录、服务保持停止时执行。下面用同目录硬链接原子发布已同步的副本，目标已存在时拒绝替换。文件系统必须支持硬链接和 Unix 所有权。若不支持，请保留现场，改用支持安全无覆盖发布的离线维护环境，勿改用强制覆盖命令。

```sh
(
    set -eu
    umask 077
    if /etc/init.d/wrtflow running || pidof wrtflow >/dev/null; then exit 1; fi
    H="$(uci -q get wrtflow.main.history || echo /usr/lib/wrtflow)"
    A="$H/.wrtflow-v2/wrtflow"
    B='/mnt/rescue/替换为确认过的备份文件.wfb'
    SHA='替换为独立保存的整文件SHA256'
    test -f "$B"
    test ! -L "$B"
    ID="$(printf '%s' "$H" | sha256sum | cut -d ' ' -f 1)"
    test -f "/etc/wrtflow.d/state/migration-$ID.json"
    test -f "$H/.wrtflow-v2/origin.json"
    test -f "$A/.migration-id"
    test "$(cd "$A" && pwd -P)" = "$A"
    test ! -e "$A/.restore.wfb"
    test ! -L "$A/.restore.wfb"
    for f in "$A"/*.wfg; do
        if [ -e "$f" ] || [ -L "$f" ]; then exit 1; fi
    done
    printf '%s  %s\n' "$SHA" "$B" | sha256sum -c -
    test "$(dd if="$B" bs=4 count=1 2>/dev/null)" = WFB1
    T="$(mktemp "$A/.offline-recovery.XXXXXX")"
    cat "$B" > "$T"
    chown 0:0 "$T"
    chmod 0600 "$T"
    printf '%s  %s\n' "$SHA" "$T" | sha256sum -c -
    sync
    ln "$T" "$A/.restore.wfb"
    sync
    rm "$T"
    sync
)
```

4. 仅在发布成功后执行 `/etc/init.d/wrtflow start`，按第 7 节检查。服务会校验日志、解包并试加载，然后安装历史、更新私有凭证并清除成功消费的活动日志。若中断或校验失败，保留日志、临时文件及原备份，检查日志和空间。不要再投放第二份，不要把副本放到 `$H/.restore.wfb`。
5. 确认恢复信号消失，固定区间可查，再重启一次核对。同一份备份中超出保留期的记录可能无法查询。

## 7. 验证与故障保护

重新登录 LuCI，打开 **状态 → 流量监测**。读权限为 `luci-app-wrtflow`，应用管理为 `luci-app-wrtflow-manage`，UCI 设置写入为 `luci-app-wrtflow-config`。等待至少两个采样周期，执行本机只读检查。输出可能含私有路径和设备标识，分享前脱敏。

```sh
/etc/init.d/wrtflow status
logread | grep -i wrtflow | tail -n 40
printf '%s\n' '{"version":1,"method":"system.status","args":{}}' | /usr/sbin/wrtflow api
printf '%s\n' '{"version":1,"method":"storage.status","args":{}}' | /usr/sbin/wrtflow api
/usr/sbin/wrtflow query -600 0 wan
```

- 进程运行后还要检查响应中的错误、`clockStable`、`signals`、`path`、`problem`、`backupProblem`、`stateProblem` 和 `lastSave`。有新样本时，等一次正常保存后再检查保存时间是否推进。磁盘最早记录为 `earliest`，内存最早记录为 `memoryEarliest`，配额淘汰后可能不同。
- 用 `/usr/sbin/wrtflow query FROM TO wan` 重查升级前记录的固定起止秒，替换两个占位符。比较 `total.down`、`total.up`、`covered` 和已知峰值所在时段。区间含起点、不含终点，单次最多 93 天。聚合桶内部边界可能按比例估算。执行 `/etc/init.d/wrtflow restart` 后再次核对同一区间。
- 备份或恢复显示已接收后，按 `jobs` 中相同 `jobId` 核对终态。只有 `ok` 表示成功。结果缺失、超时或配置已变化时，刷新清单并核对文件，不重复提交。若使用管理 API，请重新读取当前配置的 `revision`，恢复与删除还需回传最新清单中的 `name` 和 `ref`。检查 `lastBackupSuccess`、`lastBackupFailure` 和 `nextBackup`，普通历史保存成功不能证明备份正常。
- 发现挂载丢失、空间不足、归档冲突、迁移失败或重启后历史为空时，暂停写入和清理，先保全现场。检查原卷、目录所有权、可用空间和独立备份。不要删除 `.damaged-*`、分片、迁移目录或日志来绕过校验。若停机后仍不能确定来源，请保留快照并转入离线核验。

## 8. 回滚和卸载

**回滚前另存当前版本快照。** 执行 `/etc/init.d/wrtflow stop` 和 `/etc/init.d/wrtflow disable`，避免包脚本在配置核对前启动。确认旧包校验、架构和依赖，使用第 2 节记录的原路径与原版本配套数据。以下仅选择与固件对应的一条命令，替换文件名。

```sh
apk --no-network add --allow-untrusted /tmp/已核验的旧版本.apk
```

```sh
opkg --force-downgrade install /tmp/已核验的旧版本.ipk
```

核对实际包版本和停机状态。如果包管理器拒绝降级，停止处理，保留快照。不要强制忽略依赖。核对原 UCI 网络、relay 和挂载参数。旧版使用完整旧历史副本，不应指向 v2 活动目录。回滚到另一套 2.x 快照时，历史根目录和私有状态必须成套恢复。

需要恢复第 2 节快照时，先进入独立保存的快照目录运行 `sha256sum -c SHA256SUMS`，核对 `history-path`，用 `tar -tf` 检查两个归档的成员。确认仅含预期路径后，分别用 `tar -xpf config.tar -C 配置暂存目录` 和 `tar -xpf history.tar -C 历史暂存目录` 解包到新建的空目录。核对权限，再将现有数据改名留存，把暂存中的 `etc/config/wrtflow`、原有的 `etc/wrtflow.d` 和完整历史放回对应路径。保留隐藏文件，禁止将两个版本的分段混拷。确认挂载后恢复原自启状态，按原版本支持的方式检查服务与历史。回滚期间新增数据不会自动合并。

**仅卸载程序时**，先完成独立备份，执行 `/etc/init.d/wrtflow stop` 和 `/etc/init.d/wrtflow disable`，再选择 `apk del luci-app-wrtflow` 或 `opkg remove luci-app-wrtflow`。确认服务退出、LuCI 菜单移除。卸载脚本不主动清除历史及私有状态，UCI 文件留存取决于包管理器及本地改动。退役设备时另行核对残留备份、历史和凭据，按自己的数据销毁流程处理。

更多操作见[用户指南](USER_GUIDE.md)、[接口指南](API.md)和[存储契约](contracts/storage.md)。
