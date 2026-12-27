# WRTFlow 2 安装、升级与回滚

首次安装直接从第 1 节开始；如果路由器里已经有历史数据，先按第 2 节做好停机快照，再原位覆盖安装。只想换外接盘或改历史目录请看第 5 节；遇到 `legacy_empty_recovery_required` 报错时，先停掉服务，直接跳到第 6 节处理。

**升级前一定先把旧包、原始历史目录和配套私有状态留好，等完成两次重启核验后再决定要不要清理。** 本文所有命令都在路由器本机的 root Shell 里运行，示例中的路径、包名和校验值记得按实际情况替换。哪一步报错就立刻停下查清楚，别硬往下跑。另外，停机期间不会采样，历史数据里会留出一段空档。

### 从 2.0.x 升级到 2.1.0

升级前按第 2 节备份，尤其要保留 `/etc/wrtflow.d/` 下的模块配置和状态。内置流量备份不含测速历史。安装同架构的 `2.1.0-r2` 后重新登录 LuCI，打开 **网络质量**，选取包含升级前测速日期的时段，核对时间、速率及来源。页面分别显示“旧版记录”和“Ookla”，对应接口的 `legacy` 和 `ookla`。

启动时服务会从 `/etc/wrtflow.d/quality.json` 清理旧测速设置和计划，保留主动探测配置。如果事件提示清理失败，请检查存储空间和权限。需要新测速时，在页面按[使用指南](USER_GUIDE.md#使用-ookla-speedtest-cli-测速)单独安装并授权官方 CLI。如需[定时测速](USER_GUIDE.md#定时测速)，请重新设置计划并授权。回退时请恢复同版本的配置和状态副本，旧版无法读取新测速记录，恢复前请另存升级后的状态副本。

### 从 2.0.2 升级到 2.0.3

本次更新调整流量图的事件显示，配置与历史格式不变。备份后安装同架构的 `2.0.3-r1`，刷新 LuCI 页面即可。需要回退时按下文恢复原包。

### 从 2.0.1 升级到 2.0.2

按第 2 节保留停机快照和旧包后，原位安装同架构的 `2.0.2-r1`。配置与原始历史格式保持兼容。安装后刷新浏览器并重新登录 LuCI，检查原有时间窗和新增采样。无需重拨或重启路由器。

`2.0.1-r1` 没有独立的 IP 层对账数据。新版本只统计升级后的有效样本，不补算旧区间。回退至 `2.0.1-r1` 后仍能读取原始流量，回退期间不再新增 IP 对账数据。

安装过本地构建 `2.0.1-r2` 至 `2.0.1-r4` 的用户也可以原位升级。若 PPPoE 长度包含出站填充，r3 可能连续缺少 IP 对账。r4 和正式版 `2.0.2-r1` 已处理这种情况，已有缺口保持原样。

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

首次安装时查不到已装的 `luci-app-wrtflow` 很正常。选包时要认准固件实际用的包管理器和完整架构名（例如 `aarch64_generic` 或 `x86_64`）：APK 固件用 `luci-app-wrtflow-版本.架构.apk`，IPK 固件用 `luci-app-wrtflow_版本_架构.ipk`。千万别混用格式、强制跨架构安装，也不要跳过依赖。

插件依赖 `luci-base`、`luci-mod-status`、`ucode-mod-fs`、`nftables-json`、`kmod-nft-core`、`rpcd` 和 `ucode-mod-ubus`，请从与当前固件和内核匹配的软件源补齐。动手前先看一眼磁盘剩余空间，确保放得下安装包、解包文件和历史副本。

把可信来源的安装包传到 `/tmp/`。下面以 `2.1.0-r2` 为例（APK 示例会自动读取本机架构，IPK 示例按 x86-64 演示），实际操作时核对好包名和版本。SHA-256 校验值要从可信发布页或自己的构建记录里单独核对。升级前也顺手把当前在跑的旧版本安装包和校验值备一份到路由器外面，方便真要回退时直接用。

## 2. 升级或恢复前做停机快照

1. 先记下当前版本号、服务是否开了自启、现在是不是在运行、系统时区，以及历史目录和备份路径。挑一段已经结束且还在保留期内的历史记录，记下起止 Unix 秒数、上下行字节数和覆盖秒数，锁定同一个 WAN 或设备口径，升级完拿来对账。
2. 如果已经在跑 2.x，先去 **系统设置 → 备份与恢复** 点一次 **立即备份**，等任务跑完后记下文件名、时间和大小，再另存一份到可靠的地方。停机前顺手查一下 `storage.status` 返回的 `backups` 清单：`manual` 对应备份目标目录，`scheduled` 在目标目录下的 `scheduled/wrtflow`；如果备份目标和活动历史目录分开了，`local` 还会列出活动历史目录里的备份。以前改过备份目录的话，原目录也要单独看一眼——切换目录只会刷新清单，不会自动搬走旧文件，别因为清单暂时是空的就把原目录删了。如果服务现在已经出故障了，就别反复拉起折腾，先保护现场。
3. SSH 登上来检查路径和服务。先对照部署记录或原配置核实历史根目录，用外接盘的还要按第 5 节确认实际挂载的卷。把下面脚本里的 `EXPECTED` 改成核实好的绝对路径；只有确定 `main` 节确实没配 `history` 项、且原实例一直用默认目录时，才能填 `/usr/lib/wrtflow`。如果路径拿不准，立刻停下来查清楚。

下面的查询里，服务没启用或者 `mount` 这类可选项没配时，没有输出是正常的。`checked_history` 只在当前 Shell 会话里有效，第 2、6 节都会用到，重新登录 SSH 后需要重新核实并再执行一遍。它会先检查 UCI 节类型和完整输出，把“没配置走默认”和“读取失败”区分开；只要中间任何一步报错就别继续，千万别手动给 `H` 填个默认值糊弄过去。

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

4. 等正在跑的任务结束，执行 `/etc/init.d/wrtflow stop`，再用 `/etc/init.d/wrtflow running` 和 `pidof wrtflow` 确认守护进程已经彻底退出。别强杀进程，也别在停机完成前拔盘。顺手看一眼停机日志——如果最后一次保存失败了，内存里新采的数据可能还没来得及写盘。
5. 在一块独立的、已挂载且仅管理员可读的存储介质上打一份新快照。下面例子假设 `/mnt/rescue` 是独立挂载点，而且不在历史目录里面，执行前先人工核对卷是不是对的。脚本会在停机后重新核对路径；如果目录意外为空或不见了，先查挂载，千万别自己建个空目录顶上去。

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

等命令成功跑完、打印出快照目录路径后再往下走；要是发现原路径带符号链接或目录缺失，先查明原因。把快照目录路径记下来，放到另一台可信设备上复核校验值，历史根目录之外的手动和定时备份也要一并拷走。快照里带着隐藏文件，可能包含设备标识、私有地址、令牌和密码，务必加密保管。别图省事只拷 `*.wfg`，那样会漏掉迁移凭证和未完成的恢复事务；内置的 WFB1 备份也只包含流量历史，不含 UCI 配置、设备档案等模块状态或凭据。

## 3. 首次安装或原位覆盖

覆盖升级直接安装即可，不要先卸载旧包，也别动旧数据。升级前脚本会尝试停服，升级后脚本会刷新 LuCI 缓存、尝试重载 rpcd，然后按原来的自启状态决定要不要拉起服务（原本开着自启就会直接启动）。如果你想在首次启动前先核对一遍配置，记下原来的自启状态，在第 2 节确认停机后先跑 `/etc/init.d/wrtflow disable`，核实已经禁用再装。

**注意：首次安装分支会主动开启自启并直接启动服务**，提前执行 disable 拦不住这个分支。如果机器上还有残留配置、旧数据，或者外接盘没挂好，先处理干净再装；拿不准会不会走覆盖升级分支、或者现在不适合立刻启动服务，就别在运行中的路由器上直接安装。

**APK 固件：** 下面的 `--allow-untrusted` 只适用于已经核验过来源和校验值的本地未签名包，受信任的签名包把这项去掉就行。先用 `-s` 跑一遍预演，看到意外删除或异常依赖变动就立刻停手。

```sh
(
    set -eu
    cd /tmp
    PKG="luci-app-wrtflow-2.1.0-r2.$(cat /etc/apk/arch).apk"
    SHA='替换为该文件的64位十六进制SHA256'
    printf '%s  %s\n' "$SHA" "$PKG" | sha256sum -c -
    apk --no-network add -s --allow-untrusted "./$PKG"
)
```

预演没问题后，在同一个可信目录复核同一个文件再正式安装（下面记得替换校验值）：

```sh
(
    set -eu
    cd /tmp
    PKG="luci-app-wrtflow-2.1.0-r2.$(cat /etc/apk/arch).apk"
    SHA='替换为该文件的64位十六进制SHA256'
    printf '%s  %s\n' "$SHA" "$PKG" | sha256sum -c -
    apk --no-network add --allow-untrusted "./$PKG"
)
```

**opkg 固件：** 选与 `opkg print-architecture` 匹配的 IPK 安装。

```sh
(
    set -eu
    cd /tmp
    PKG='luci-app-wrtflow_2.1.0-r2_x86_64.ipk'
    SHA='替换为该文件的64位十六进制SHA256'
    printf '%s  %s\n' "$SHA" "$PKG" | sha256sum -c -
    opkg install "./$PKG"
)
```

装完检查 `/etc/config/wrtflow`，对照可能生成的 `wrtflow.apk-new` 或 `wrtflow-opkg`，把需要的新字段手动合并进去，保留原有的网络名、转发规则和历史路径。先核实历史路径、挂载和当前运行状态，需要运行且还没启动时再执行 `/etc/init.d/wrtflow start`；等走完第 7 节的验证，再按原来的设置跑 `/etc/init.d/wrtflow enable`（原本停用的继续保持停用即可）。

## 4. 确认旧数据迁移到了哪里

设 `H` 为 UCI 配置的历史根目录。全新建的纯 v2 历史会直接放在 `H` 下；如果检测到 1.x 的旧分段，服务会校验整套旧文件，在独立子目录里建立活动副本，旧文件原样保留不动。首次迁移如果碰上有效的待恢复日志，也会按这笔事务建副本。注意：不要把旧目录和新活动目录里的字节数加起来算。

| 位置 | 用途 |
|---|---|
| `/etc/config/wrtflow` | UCI 主配置及 relay 规则 |
| `/etc/wrtflow.d/` | 模块配置和 `state/` 私有状态 |
| `/etc/wrtflow.d/state/migration-*.json` | 绑定历史根目录的本机迁移凭证 |
| `$H/.wrtflow-v2/origin.json` | 初始来源和迁移副本记录 |
| `$H/.wrtflow-v2/wrtflow/` | 迁移后的活动历史，内含 `.migration-id` |
| 活动目录下的 `.restore.wfb` | 已授权但尚未完成的恢复日志 |

**UCI 里继续指向原根目录 `H` 就行**，千万别手动改成下面那个隐藏的活动子目录。迁移期间磁盘要同时装得下旧原件、活动副本和临时文件；如果做恢复，还得留出备份副本、解包空间和恢复前回退备份的空间。另外，历史写入本身会检查至少 12 MiB 的剩余空间余量，规划磁盘时别只按在线配额来算。私有目录建议归属 root、权限设为 `0700`，私有文件设为 `0600`。

结合第 7 节的输出核对 `path`、`legacyBytes`、`legacyChanged` 以及迁移信号。如果之前回滚到旧版并继续采过数据，再升级时就可能分叉出两条不同的时间线——先把两边都留着，核对完缺口再选一份可信备份，千万别手动拼接日档、小时档和五分钟分片。同一时间段计数打架、重叠部分对不上或缺少来源文件，都可能触发加载保护而拒绝启动；碰上这类情况先暂停清理，把所有来源文件和日志原样留好。

### 2.x 的私有状态

从 `2.0.0-r2` 起，`/etc/wrtflow.d/` 下的 `state/devices.state.gz` 和 `state/quality.state.gz` 依然保留 r1 能读懂的基础字段；地址连续观测、最近在线证据等新增数据写进 `devices-extra.state.gz`，探测序列、公网变化标记和重拨分类写进 `quality-extra.state.gz`。没有这些扩展数据时，对应文件不存在也很正常。

主文件和扩展文件各自的 JSON 上限都是 1 MiB，扩展文件通过主状态 JSON 的 SHA-256 来校验配对关系。如果扩展文件缺失、损坏或对不上号，通过校验的基础档案和观测仍可照常使用，只是新增细节会暂时缺失。切回 r1 写回主状态后，原来的扩展文件就会不再匹配。**请按快照整套保留私有目录**，别跨日期混拼文件、手改摘要，也别图省事删掉扩展文件来“解故障”。

## 5. 使用外接盘或更换历史路径

动手前先跑 `cat /proc/self/mountinfo` 和 `df -h /mnt/data`，再核对卷标或 UUID，确认目标盘可写、而且重启后也能自动挂回来。光看到一个空挂载目录并不能证明磁盘在线——服务虽然会检查实际挂载点和运行期间的目录身份，但跨重启后是不是同一块盘，仍需要管理员自己核对。

- 专用目录必须建在 `/mnt/`、`/usr/lib/`、`/etc/` 或 `/tmp/` 下，以 `/wrtflow` 结尾，不能用符号链接或路径回退。`/tmp` 重启就会清空，不适合存长期历史。
- 如果 `/mnt/data/wrtflow` 的直接父目录本身已经挂载，挂载点可以留空；但如果 `/mnt/data/archive` 只是普通子目录、历史放在 `/mnt/data/archive/wrtflow`，挂载点就要填 `/mnt/data`。存在嵌套挂载时，填实际覆盖目标的最深那一层挂载点；非 `/mnt/` 路径直接留空。
- 如果只是想换备份目录，去 **系统设置 → 存储策略** 改备份目录和备份挂载点就行，留空则默认跟着活动历史目录走。手动和定时备份目录会分别校验，定时文件存放在目标下的 `scheduled/wrtflow/`。改完先跑一次手动备份确认成功，再检查定时任务。
- 历史根目录通过 LuCI 的 **采集与历史目录** 或 UCI 修改。下面说明针对 2.x 配置，降级前请先看第 8 节的旧版限制。默认逻辑网络是 `wan`、`lan`，初始保留策略为 `days=3650`、`limit=16`（容量单位 MiB）。一旦在应用内保存过存储策略，天数和容量上限就以持久化的模块配置为准。

**换路径不会自动搬数据**，已迁移好的凭证也是和原路径绑定的。稳妥的做法是：先在旧实例把 WFB1 备份存到一个新旧实例都能访问的独立备份目录，再完成第 2 节的停机快照。停掉服务，确认新历史目录是专用的、空的且没有旧迁移记录，然后把下面示例里的路径改成你的实际路径再执行。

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

如果这个路径以前用过，先查一下有没有绑定它的私有凭证，千万别为了启动空目录把旧凭证删掉。启动后先核对新的活动路径对不对，再通过 **备份与恢复 → 恢复所选备份** 把确认好的备份恢复进去。恢复会直接替换现有历史，最好安排在维护窗口操作，顺便明确备份之后到恢复之前这段新增数据的取舍。确认恢复稳妥前，旧盘和原路径配置都先留着。以后要改回非外接盘路径时，记得用 `uci delete wrtflow.main.mount` 删掉旧挂载项，再提交并重启服务。

## 6. 旧版空迁移凭证的离线恢复

这一节只针对 `migration.recoveryRequired=1`、且 `system.migration` 事件提示“旧凭证无法确认空目录成因”的实例。旧版可能本来就是正常清空了历史，也可能中途丢了分段；在凭证不足以判断前，服务会停住保护现场。**手里没有可信备份、原盘身份说不清，或者目录里已经有未完成事务时，立刻停手。** 别去手动改凭证里的代次或空目录标记，也别直接从旧根目录往里回填文件。

1. 先按第 2 节停机并打一份独立快照，顺便核对系统时间、实际挂载、历史配额和可用空间。检查原路径、`origin.json`、`.migration-id` 和本机私有状态确实来自同一套安装。如果目录里已经存在恢复日志，先查明那笔未完的事务，不要执行下面的发布脚本。在当前 Shell 重新执行第 2 节的 `EXPECTED` 和 `checked_history` 定义。下例默认沿用第 2 节的独立挂载点 `/mnt/rescue`，有变动的话挂载检查和路径要一并改掉。把下面的 `D` 换成这次停机快照的实际目录，核对卷身份和单独保存的校验记录。保持在同一个 Shell 里操作，发布前还会再校验一次；环境里必须有 `cmp` 命令，缺少时停下来补齐，不要跳过比对。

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

2. 挑一份来源可信、时间范围正确且没超过当前配额的 WFB1 备份，用独立保管的整文件 SHA-256 校验（填 64 位小写十六进制值）。文件内部校验只能查出内容有没有损坏，证明不了来源可信。恢复会直接用所选备份替换活动数据。
3. 确认目录仅由管理员操作且服务保持停止后，再执行下面这段脚本。它会先写临时文件并落盘同步，再用同目录硬链接原子发布，目标已存在时会直接拒绝替换。这要求文件系统支持硬链接和 Unix 权限所有权；如果不支持，保留现场，改到支持安全无覆盖发布的离线环境里处理，别改成强制覆盖命令。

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

4. 只有上面的脚本完全跑通了，才执行 `/etc/init.d/wrtflow start`，再按第 7 节检查。服务启动后会自动校验日志、解包试加载，没问题才安装历史、更新私有凭证，并清理掉已经消费完的活动日志。要是中途断了或校验失败，把日志、临时文件和原备份都留着，先查日志和剩余空间——别再投放第二份，也别把副本放进 `$H/.restore.wfb`。
5. 确认恢复提示消失、升级前记下的固定区间能正常查到，再重启一次服务复核一遍。同一份备份里超出当前保留期的老记录可能查不到，这属于正常淘汰。

## 7. 验证与故障保护

重新登录 LuCI，打开 **状态 → 流量监测**。三项权限分别是：只读查看 `luci-app-wrtflow`、应用管理 `luci-app-wrtflow-manage`、修改 UCI 设置 `luci-app-wrtflow-config`。等至少跑完两个采样周期，在路由器本机跑下面这组只读检查（输出可能带私有路径和设备标识，往外贴前记得脱敏）。

```sh
/etc/init.d/wrtflow status
logread | grep -i wrtflow | tail -n 40
printf '%s\n' '{"version":1,"method":"system.status","args":{}}' | /usr/sbin/wrtflow api
printf '%s\n' '{"version":1,"method":"storage.status","args":{}}' | /usr/sbin/wrtflow api
/usr/sbin/wrtflow query -600 0 wan
```

- 进程跑起来后，重点看返回里的错误信息、`clockStable`、`signals`、`path`、`problem`、`backupProblem`、`stateProblem` 和 `lastSave`。采到新样本后，等一次正常存盘，确认保存时间确实往前走了。磁盘最早记录看 `earliest`，内存最早记录看 `memoryEarliest`，触发配额淘汰后这两者可能不同。
- 从 r2 开始，`system.status.timeSync` 反映内核上报的校时状态，`clockStable` 反映采样时钟能不能安全拿来算增量，两项分开核对。重启服务后出现 `system.start` 很正常，只有确认内核启动身份真的变了，才会记录 `system.reboot`。
- 用 `/usr/sbin/wrtflow query FROM TO wan`（把 `FROM`、`TO` 换成升级前记下的起止秒数）复查那段固定历史，比对 `total.down`、`total.up`、`covered` 和已知峰值时段。查询区间含起点、不含终点，单次最多查 93 天，切在聚合桶中间时边界会按比例估算。核对完执行 `/etc/init.d/wrtflow restart`，再复查一遍同一区间。
- 备份或恢复显示“已接收”后，要按 `jobs` 里对应的 `jobId` 看终态，只有 `ok` 才算成功。结果缺失、超时或配置中途变过时，先刷新清单核对实际文件，别重复提交。调管理 API 时，先重读 `storage.status` 核对目标，再把当前的 `revision` 传进参数；恢复和删除必须原样回传清单项里的 `name` 和 `ref`，分别加上 `"confirm":"restore"` 或 `"confirm":"delete"`，维护操作则传 `"confirm":"maintain"`。同时看看 `lastBackupSuccess`、`lastBackupFailure` 和 `nextBackup`，普通历史能正常存盘不等于备份也正常。
- 发现掉盘、空间不足、归档冲突、迁移失败或重启后历史突然变空时，立刻暂停写入和清理，先保护现场。依次检查原盘、目录权限和所有权、可用空间以及独立备份。千万别靠删除 `.damaged-*`、分片、迁移目录或恢复日志来绕过校验；停机后还是定不了来源的话，保留快照转离线核查。

## 8. 回滚和卸载

### 先按目标版本准备配置

先按第 2 节保存一份未改动前的停机快照，并一直单独留着。如果打算沿用当前配置降级，先确认挂载和数据安全，在当前版本里按下面表格改好兼容项，保存后重读核对，再停机换包。如果当前服务已经起不来或不适合运行，直接换用与目标版本配套的完整快照更稳妥。

| 回退目标 | 换包前需要核对 |
| --- | --- |
| 从 2.0.0-r3 回到 r2 或 r1 | 清空 `traffic.pppoeCarriers` 并保存，重读确认该字段已省略；顺手核对 `wans` 还是预期的逻辑网络。切换计量来源会重建基线，已写入的 WAN 历史不回算，记下切换时刻方便分段对账。再检查 `counterLimits` 与 `localCIDRs` 的直接键——旧版可能把 `secret`、`token` 这类接口名（含大小写变体）误认成凭据字段，导致计量配置读不出来，碰上这种情况直接恢复目标版本的原配置 |
| 从 r2 或 r3 回到 2.0.0-r1 | 还要移除 `quality` 里的 `publicip` 目标，以及 `alerts` 里包含 `quality.publicIPChanged` 或 `quality.pppoeRedials` 的规则，或直接用回原 r1 配置。光关掉探测、停用规则或静默通知，仍会留下旧版不认识的类型，旧版可能直接拒掉整个模块并退回默认值。留好原设置副本，别拿接口变化或估计重拨顶替确认重拨事件。另外，r1 读配置时可能露出 MQTT 用户名，关掉 MQTT 不会删凭据；先核对读取权限，需要的话在原代理清理完再删认证信息，或恢复原版配置 |
| 回到 1.1.0-r3 | 用回原版 UCI 和原版历史，按下面步骤核对保留期、挂载和安装钩子（这里的 r3 是 1.x 的修订号） |

**已验证的回退范围：** 我们在 ARM64 和 x86-64 隔离虚拟机中，分别测试了从 r1、r2 升级到 r3、重启插件后再退回对应旧包，核对历史、设备档案和地址观测证据均正常（r1 不展示 r2 新增的连续观测细节）。这些验证基于兼容配置，并不意味着任意一套 r3 配置都能直接交给旧版运行。

### 停机换包与复查

**回滚前先给当前版本单独存一份快照。** 按第 2 节停服并确认进程退出，再执行 `/etc/init.d/wrtflow disable` 并核实自启已关闭。把当前快照和原版本快照分开保管。先找一个独立空目录，把原版本的配置和数据解出来核对一遍，确认妥当再决定降级。

下面的第 2、3 条只适用于退回 1.x；退回 2.x 的旧包时，按目标包自己的挂载和容量要求核对即可。

1. 进入原版本快照目录，跑 `sha256sum -c SHA256SUMS`，核对 `history-path`，再用 `tar -tf` 分别查一遍两个归档里的成员列表。确认没有多余或异常文件后，用 `tar -xpf config.tar -C 配置暂存目录` 和 `tar -xpf history.tar -C 历史暂存目录` 分别解包到新建的空目录里，核对权限、隐藏文件、网络名、relay 规则和历史路径。
2. **原版 1.1.0-r3 只认 `days=1–90` 天和 `limit=1–128` MiB**（默认分别是 90 和 16），优先用当年随旧历史一起留存的原版 `etc/config/wrtflow`。2.x 默认的 `days=3650` 会导致旧服务直接拒绝启动。调短保留期或调低容量上限会清理历史，务必保留未修改的独立副本，别拿唯一原件试运行。
3. **原版 1.1.0-r3 不读 `mount` 项，历史目录缺失时还会自动新建。** 外接盘没挂上时，数据会被写进底层文件系统，等盘上线后这些记录反倒被盖住看不见。降级前务必按第 5 节确认真实挂载点和卷身份，整个过程保持挂载稳定。
4. 核验旧包的来源、校验值、架构、依赖和安装钩子。原版 1.1.0-r3 的 APK 覆盖分支会先尝试停服，换完包也只在自启启用时才拉起；首次安装分支则会直接开启自启并启动服务，所以**千万别先卸载再安装**。原版打包脚本只生成 APK，如果手里另有匹配且核验过的旧 IPK，也要确认其维护脚本走的是停机覆盖分支。只要没法保证换包期间服务全程保持停止，就改在离线环境处理。

按固件和旧包格式二选一执行，记得替换文件名（APK 的 `--allow-untrusted` 同样只用于已独立核验过的可信未签名包）：

```sh
apk --no-network add --allow-untrusted /tmp/已核验的旧版本.apk
```

```sh
opkg --force-downgrade install /tmp/已核验的旧版本.ipk
```

换完包先确认实际版本对不对、服务是否保持停止、自启是否依然关闭。如果降级被拒、版本不符或服务意外拉起，立刻停服并保护现场，查明原因后再往下走。别忽略依赖，也别在服务运行中直接替换数据。

保持停机状态，把换包前的配置和历史另存留底，再核实目标盘和包管理器留下的配置差异。退回 1.x 时，把刚才暂存的原版 UCI 和完整旧历史放回原路径，绝不能指向 v2 的活动子目录。退回 2.x 且沿用当前数据时，确认前面准备的兼容配置依然生效，保留完整历史和私有目录；如果打算恢复另一套 2.x 快照，则要把配套的 UCI、`etc/wrtflow.d` 私有状态和完整历史根目录整套一起恢复。不要混拷不同时期的分段，也不要改名或覆盖挂载点本身。回滚后新采集的数据不会自动与旧分支合并。

启动前最后核对一遍生效的 UCI、实际挂载和卷身份。确认无误后手动执行 `/etc/init.d/wrtflow start`，用旧版本支持的查询核对固定区间。**旧版外接盘实例默认保持禁用自启**，每次路由器重启后先确认正确的盘已经挂上，再手动拉起服务；只有验证过启动顺序，确保没挂盘或卷身份不对时能拦住服务启动，才按原设置恢复自启。运行中万一掉盘，立刻停服，分别检查底层目录和原盘并各自保全数据。

**如果只是要卸载程序：** 先做好独立备份，依次执行 `/etc/init.d/wrtflow stop` 和 `/etc/init.d/wrtflow disable`，再运行 `apk del luci-app-wrtflow` 或 `opkg remove luci-app-wrtflow`，确认服务退出、LuCI 菜单移除。卸载脚本不会主动删掉历史和私有状态，UCI 配置文件是否保留取决于包管理器及本地改动。设备退役或转手前，记得另行检查残留的备份、历史和凭据，按需彻底清理。

更多日常操作和接口细节见[用户指南](USER_GUIDE.md)、[接口指南](API.md)和[存储契约](contracts/storage.md)。
