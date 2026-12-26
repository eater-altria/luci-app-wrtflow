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

将可信来源的包上传到 `/tmp/`。下文以 2.0.0-r3 为目标版本。APK 示例读取本机架构，IPK 示例使用 x86-64。请核对实际包名和版本。请从可信发布记录或自己的构建记录独立取得 SHA-256。升级前也要备好可用的原版本包和校验值，放到路由器之外。

## 2. 升级或恢复前做停机快照

1. 记录原版本、服务是否自启、是否正在运行、时区、历史和备份路径。保留一段已结束且仍在保留期内的记录，记下起止 Unix 秒、上下行字节和覆盖秒数。选择同一个 WAN 或设备口径，便于之后对账。
2. 已运行 2.x 时，在 **系统设置 → 备份与恢复** 点 **立即备份**，等对应任务成功，记录文件名、时间和大小。另存可信副本。停机前查看 `storage.status` 返回的 `backups` 清单。`manual` 来自备份目标目录，`scheduled` 来自该目标下的 `scheduled/wrtflow`。目标与活动历史分开时，`local` 还会列出活动历史目录里的备份。改过目录的实例还要单独核查原目标。切换目录会刷新清单，旧文件不会自动搬迁。不要因清单暂时为空就删除原目录。若当前服务已经故障，不要为此反复启动，先保全现场。
3. 通过 SSH 检查路径和服务。先从已核实的部署记录或原配置确认历史根目录，外接盘还要按第 5 节核对实际卷。将下面的 `EXPECTED` 改为该绝对路径。只有确认 `main` 节没有 `history` 项且原实例确实使用默认目录，才可按缺省值填写 `/usr/lib/wrtflow`。无法独立确认时停止操作。

下方查询中，停用的服务或未配置的可选项（如 `mount`）可能没有输出。下面的函数仅在当前 Shell 有效。第 2、6 节都要用到，重新登录后需重新核实并执行此段。函数先检查 UCI 节类型和完整输出，再区分缺省与读取失败。任一检查失败时不要继续，也不要手工给 `H` 赋默认值。

```sh
EXPECTED='替换为已核实的历史根目录'
checked_history() (
    set -eu
    kind="$(uci -q get wrtflow.main)"
    test "$kind" = monitor
    section="$(uci -q show wrtflow.main)"
    count="$(printf '%s\n' "$section" | awk '
        NR == 1 && $0 != "wrtflow.main=monitor" {exit 1}
        /^wrtflow[.]main[.]history=/ {n++}
        END {print n+0}')"
    case "$count" in
        1) path="$(uci -q get wrtflow.main.history)" ;;
        0) path="/usr/lib/wrtflow" ;;
        *) exit 1 ;;
    esac
    case "$path" in
        /mnt/*/wrtflow|/mnt/wrtflow|/usr/lib/*/wrtflow|/usr/lib/wrtflow|/etc/*/wrtflow|/etc/wrtflow|/tmp/*/wrtflow|/tmp/wrtflow) ;;
        *) exit 1 ;;
    esac
    test "$path" = "$EXPECTED"
    test "$(cd "$path" && pwd -P)" = "$path"
    printf '%s\n' "$path"
)
```

```sh
/etc/init.d/wrtflow enabled && echo enabled
/etc/init.d/wrtflow status
uci -q get wrtflow.main.wan
uci -q get wrtflow.main.lan
uci -q get wrtflow.main.mount
(
    set -eu
    H="$(checked_history)"
    printf 'history=%s\n' "$H"
    ls -la "$H"
    df -h /etc "$H"
)
```

4. 等待正在进行的任务结束，执行 `/etc/init.d/wrtflow stop`。用 `/etc/init.d/wrtflow running` 和 `pidof wrtflow` 确认守护进程已经退出。不要强杀或在停机完成前拔盘。检查停机日志，最后一次保存失败时，内存中新采集的数据可能尚未落盘。
5. 在独立、已挂载且仅管理员可读的介质上创建一个新快照。以下示例假定 `/mnt/rescue` 是独立挂载点，且不在历史目录内。先人工核对卷身份。下方命令会在停机后重新核对路径。若目录意外为空或不存在，先排查挂载，不要创建空目录替代原卷。

```sh
(
    set -eu
    umask 077
    H="$(checked_history)"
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

覆盖升级时保留原包和数据，不先卸载。升级前脚本尝试停止服务，升级后脚本刷新 LuCI 缓存、尝试重新加载 rpcd，再检查自启状态，已启用时即启动服务。为在首次启动前核对配置，记下原自启状态，在第 2 节确认停机后执行 `/etc/init.d/wrtflow disable`，核实已禁用。

**首次安装脚本会主动启用并启动服务。** 预先禁用无法阻止这一分支。若有残留配置、旧数据或挂载尚未就绪，先解决这些问题。无法确认走覆盖升级分支或无法安全立即启动时，不要在运行中的系统上执行安装。

**APK 固件**。下面的 `--allow-untrusted` 仅用于已核验且来源可信的未签名本地包。已受信任的签名包可去掉该选项。预演出现意外删除或依赖变更时不要继续。

```sh
(
    set -eu
    cd /tmp
    PKG="luci-app-wrtflow-2.0.0-r3.$(cat /etc/apk/arch).apk"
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
    PKG="luci-app-wrtflow-2.0.0-r3.$(cat /etc/apk/arch).apk"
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
    PKG='luci-app-wrtflow_2.0.0-r3_x86_64.ipk'
    SHA='替换为该文件的64位十六进制SHA256'
    printf '%s  %s\n' "$SHA" "$PKG" | sha256sum -c -
    opkg install "./$PKG"
)
```

检查 `/etc/config/wrtflow`，对照可能生成的 `wrtflow.apk-new` 或 `wrtflow-opkg`，手工合并所需字段。保留原有网络名、转发规则和历史路径。先核实历史路径、挂载和实际运行状态。需要运行且尚未启动时执行 `/etc/init.d/wrtflow start`，通过第 7 节验证后再按原设置执行 `/etc/init.d/wrtflow enable`。原本停用的实例可继续停用。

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

### 2.x 的私有状态

从 2.0.0-r2 起，`/etc/wrtflow.d/` 下的 `state/devices.state.gz` 和 `state/quality.state.gz` 保留 r1 可读的基础字段。地址连续观测、最近在线证据等写入 `devices-extra.state.gz`，探测序列、公网变化标记及重拨分类等写入 `quality-extra.state.gz`。没有扩展证据时可以没有对应文件。

主文件与扩展文件各自的 JSON 上限为 1 MiB。扩展用主状态 JSON 的 SHA-256 核对配对关系。缺失、损坏或不匹配时，仍可使用通过校验的基础档案和观测，新增细节可能缺失。r1 写回主状态后，原扩展可能不再匹配。**按快照整套保留私有目录**，不要跨日期拼接、手改摘要或删除扩展来处理故障。

## 5. 使用外接盘或更换历史路径

先检查 `cat /proc/self/mountinfo`、`df -h /mnt/data` 和卷标或 UUID，确认目标可写、挂载能在重启后恢复。空挂载目录本身不能证明磁盘在线。服务检查实际挂载点及运行期间的目录身份，跨重启仍需管理员核对卷身份。

- 专用目录应位于 `/mnt/`、`/usr/lib/`、`/etc/` 或 `/tmp/` 下，以 `/wrtflow` 结尾，不使用符号链接或路径回退。`/tmp` 不适合持久历史。
- `/mnt/data/wrtflow` 的直接父目录已挂载时，挂载点可留空。若 `/mnt/data/archive` 是普通子目录，历史为 `/mnt/data/archive/wrtflow`，挂载点填 `/mnt/data`。存在嵌套挂载时使用实际覆盖目标的最深挂载点。非 `/mnt/` 路径留空。
- 仅更换备份位置时，在 **系统设置 → 存储策略** 设置备份目录和备份挂载点。留空则跟随活动历史目录。手动与定时目录分别校验，定时文件位于目标下的 `scheduled/wrtflow/`。确认一次手动备份成功，再检查计划任务。
- 历史根目录由 LuCI **采集与历史目录** 或 UCI 管理。以下为 2.x 设置，降级前请按第 8 节检查旧版限制。默认逻辑网络为 `wan`、`lan`。初始 `days=3650`、`limit=16`，容量单位 MiB。保存应用内存储策略后，天数和容量以持久化模块配置为准。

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

1. 完成第 2 节停机和独立快照。确认系统时间、实际挂载、历史配额和空间。检查原路径、`origin.json`、`.migration-id` 与本机私有状态均来自同一套安装。若已存在恢复日志，先查明事务，不执行下面的发布步骤。重新执行第 2 节的 `EXPECTED` 和 `checked_history` 定义。下例沿用第 2 节的独立挂载点 `/mnt/rescue`，如有不同须同时修改挂载检查和路径。将下方 `D` 替换为本次停机快照目录，核对卷身份和独立保存的校验记录。保留同一 Shell，发布前会再次核验。需要有 `cmp` 命令，缺少时停止，不跳过比对。

```sh
D='/mnt/rescue/wrtflow-snapshot.XXXXXX'
recovery_history() (
    set -eu
    test -n "$D"
    awk '$5=="/mnt/rescue"{ok=1} END{exit !ok}' /proc/self/mountinfo
    test "$(cd "$D" && pwd -P)" = "$D"
    sums="$(cd "$D" && sha256sum config.tar history.tar history-path)"
    printf '%s\n' "$sums" | cmp - "$D/SHA256SUMS"
    H="$(checked_history)"
    printf '%s\n' "$H" | cmp - "$D/history-path"
    printf '%s\n' "$H"
)
(
    set -eu
    H="$(recovery_history)"
    ID="$(printf '%s' "$H" | sha256sum | cut -d ' ' -f 1)"
    ls -l "/etc/wrtflow.d/state/migration-$ID.json"
    ls -la "$H/.wrtflow-v2/wrtflow"
)
```

2. 选择来源可信、时间范围正确且未超当前配额的 WFB1 文件。使用独立保管的整文件 SHA-256 校验，填写 64 位小写十六进制值。内部校验只能发现内容损坏，不能证明来源。恢复会用所选历史替换活动数据。
3. 仅在管理员独占目录、服务保持停止时执行。下面用同目录硬链接原子发布已同步的副本，目标已存在时拒绝替换。文件系统必须支持硬链接和 Unix 所有权。若不支持，请保留现场，改用支持安全无覆盖发布的离线维护环境，勿改用强制覆盖命令。

```sh
(
    set -eu
    umask 077
    if /etc/init.d/wrtflow running || pidof wrtflow >/dev/null; then exit 1; fi
    H="$(recovery_history)"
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
    test "${#SHA}" -eq 64
    case "$SHA" in *[!0-9a-f]*) exit 1 ;; esac
    digest="$(sha256sum < "$B")"
    test "${digest%% *}" = "$SHA"
    test "$(dd if="$B" bs=4 count=1 2>/dev/null)" = WFB1
    T="$(mktemp "$A/.offline-recovery.XXXXXX")"
    cat "$B" > "$T"
    chown 0:0 "$T"
    chmod 0600 "$T"
    digest="$(sha256sum < "$T")"
    test "${digest%% *}" = "$SHA"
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
- 从 r2 起，`system.status.timeSync` 反映内核报告的同步状态，`clockStable` 反映采样时钟能否安全计算增量。分别核对两项。重启服务后出现 `system.start` 属正常，只有确认内核启动身份变化时才会记录 `system.reboot`。
- 用 `/usr/sbin/wrtflow query FROM TO wan` 重查升级前记录的固定起止秒，替换两个占位符。比较 `total.down`、`total.up`、`covered` 和已知峰值所在时段。区间含起点、不含终点，单次最多 93 天。聚合桶内部边界可能按比例估算。执行 `/etc/init.d/wrtflow restart` 后再次核对同一区间。
- 备份或恢复显示已接收后，按 `jobs` 中相同 `jobId` 核对终态。只有 `ok` 表示成功。结果缺失、超时或配置已变化时，刷新清单并核对文件，不重复提交。使用管理 API 时，重新读取 `storage.status`，核对目标并在参数中传入当前 `revision`。恢复和删除须原样回传该清单项的 `name`、`ref`，分别加上 `"confirm":"restore"` 或 `"confirm":"delete"`。维护须传 `"confirm":"maintain"`。检查 `lastBackupSuccess`、`lastBackupFailure` 和 `nextBackup`，普通历史保存成功不能证明备份正常。
- 发现挂载丢失、空间不足、归档冲突、迁移失败或重启后历史为空时，暂停写入和清理，先保全现场。检查原卷、目录所有权、可用空间和独立备份。不要删除 `.damaged-*`、分片、迁移目录或日志来绕过校验。若停机后仍不能确定来源，请保留快照并转入离线核验。

## 8. 回滚和卸载

### 先按目标版本准备配置

先按第 2 节保存未修改的停机快照。若要沿用当前配置，确认挂载与数据安全后，用当前版本完成下表所列调整，保存并重新读取核对，再停机换包。若当前服务无法安全运行，改用与目标包配套的完整快照。修改前的快照始终单独保留。

| 回退目标 | 在换包前核对 |
| --- | --- |
| 从 2.0.0-r3 回到 r2 或 r1 | 清空 `traffic.pppoeCarriers` 并保存，确认重读时该字段已省略。核对 `wans` 仍为预期的逻辑网络。改计量来源会重建基线，已写入的 WAN 历史不回算，记录切换时刻便于分段核对。再检查 `counterLimits` 与 `localCIDRs` 的直接键。旧版可能把 `secret`、`token` 等接口名及其大小写变体当成凭据字段，导致计量配置无法读取。遇到这种情况恢复目标版本原配置 |
| 从 r2 或 r3 回到 2.0.0-r1 | 另行移除 `quality` 中的 `publicip` 目标，以及 `alerts` 中含 `quality.publicIPChanged` 或 `quality.pppoeRedials` 的规则，或改用原 r1 配置。仅关闭探测、停用规则或静默通知仍会留下旧版无法识别的类型。旧版可能拒绝整个模块并启用默认值。保留原设置副本，勿用接口变化或估计重拨替代确认事件。r1 读取配置时可能显示 MQTT 用户名。关闭 MQTT 不会删除凭据。先核对读取权限，必要时完成原代理清理后移除认证信息，或恢复原版配置 |
| 回到 1.1.0-r3 | 使用原版 UCI 和原版历史，按下方步骤核对保留期、挂载及安装钩子。这里的 r3 是 1.x 的修订号 |

**验证范围。** 在 ARM64 和 x86-64 隔离客机中，分别从 r1、r2 升级到 r3、重启插件并回退到对应旧包，核对历史、档案和地址观测证据。r1 不展示 r2 新增的连续观测细节。该测试使用兼容配置，不能推断任意 r3 配置可直接交给旧版本。

### 停机换包与复查

**回滚前另存当前版本快照。** 按第 2 节停止服务并确认退出，执行 `/etc/init.d/wrtflow disable` 并核实自启已禁用。保存当前快照和原版本快照，分开保管。先在独立空目录检查原版本配置和数据，再决定能否降级。

下列第 2、3 项仅适用于回到 1.x。回到 2.x 时，核对目标包自己的挂载与容量要求。

1. 进入原版本快照目录，运行 `sha256sum -c SHA256SUMS`，核对 `history-path`，用 `tar -tf` 分别检查两个归档。确认仅含预期成员后，用 `tar -xpf config.tar -C 配置暂存目录` 和 `tar -xpf history.tar -C 历史暂存目录` 分别解包到新建的空目录。核对权限、隐藏文件、网络名、relay 和历史路径。
2. **原版 1.1.0-r3 只接受 `days=1–90` 天和 `limit=1–128` MiB**，缺省分别为 90 和 16。优先使用随旧历史保存的原版 `etc/config/wrtflow`。2.x 的 `days=3650` 会导致旧服务拒绝启动。缩短保留期或调低容量可能清理历史，务必保留未经修改的独立副本，不在唯一原件上试运行。
3. **原版 1.1.0-r3 不读取 `mount`，历史目录缺失时会自动创建。** 外接盘未挂载时可能写到底层文件系统，盘上线后这些数据会被遮蔽。降级前按第 5 节核对真实挂载点和卷身份，确保操作期间挂载稳定。
4. 核验旧包的来源、校验值、架构、依赖和安装钩子。原版 1.1.0-r3 的 APK 覆盖升级分支先尝试停服，换包后仅在自启已启用时启动。首次安装分支则会直接启用并启动，**不要先卸载再安装**。原版制包脚本仅生成 APK。IPK 仅适用于另有匹配且已核验的旧 IPK，须确认其维护脚本走停机覆盖分支。无法保证换包期间服务保持停止时，改在离线环境处理。

仅选择与固件和旧包对应的一条命令，替换文件名。APK 的 `--allow-untrusted` 仅适用于已独立核验的可信未签名包。

```sh
apk --no-network add --allow-untrusted /tmp/已核验的旧版本.apk
```

```sh
opkg --force-downgrade install /tmp/已核验的旧版本.ipk
```

换包后先检查实际版本、服务已停止且自启仍禁用。若降级被拒绝、版本不符或意外启动，先停服并保全现场，查明原因后再继续。不要忽略依赖或在运行中替换数据。

保持停机，将现有配置和历史另行留存。核实目标卷，检查包管理器留下的配置差异。回到 1.x 时，把暂存的原版 UCI 和完整旧历史放回原路径，不能指向 v2 活动目录。回到 2.x 且沿用当前数据时，确认前面准备的兼容配置仍生效，保留完整历史和私有目录。若选择另一套 2.x 快照，同步恢复配套的 UCI、`etc/wrtflow.d` 私有状态与完整历史根目录。不要混拷分段，也不要改名或覆盖挂载点本身。回滚期间新增数据不会自动合并。

启动前再次检查生效的 UCI、实际挂载和卷身份。确认无误后手动执行 `/etc/init.d/wrtflow start`，用原版本支持的查询核对固定区间。**旧版外接盘实例默认保持禁用自启**，每次重启后先确认正确卷已挂载再手动启动。只有验证了启动顺序且挂载缺失或卷身份不符时能阻止服务启动，才可按原设置恢复自启。运行中若挂载丢失，应立即停服，检查底层目录与原卷，分别保全数据。

**仅卸载程序时**，先完成独立备份，执行 `/etc/init.d/wrtflow stop` 和 `/etc/init.d/wrtflow disable`，再选择 `apk del luci-app-wrtflow` 或 `opkg remove luci-app-wrtflow`。确认服务退出、LuCI 菜单移除。卸载脚本不主动清除历史及私有状态，UCI 文件留存取决于包管理器及本地改动。退役设备时另行核对残留备份、历史和凭据，按自己的数据销毁流程处理。

更多操作见[用户指南](USER_GUIDE.md)、[接口指南](API.md)和[存储契约](contracts/storage.md)。
