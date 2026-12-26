# ARM64 大响应传输回归

## 复现

在 `4b2e3d0` 的独立归档根目录加入本组脚本。将已校验的 ImmortalWrt 25.12.2 armsr/armv8 generic 内核和 ext4 根镜像压缩包按原名放进本地 `.work/vm/`。脚本复用 `tests/router-lifecycle.py` 的 SHA-256 清单，在启动前重新校验两个文件。测试全程离线，依赖本机 Go、Python 3 和 qemu-system-aarch64。本次使用 Go 1.26.12、Python 3.9.6、QEMU 10.2.2 和 macOS ARM64 HVF。

```sh
export GOMAXPROCS=2 GOCACHE="$PWD/.work/go-cache"
python3 tests/router-transport.py --current .work/vm/upgrade4.apk
```

可用 `--ram 128` 或 `--ram 256` 单独运行，`--count 500` 只生成一组业务数据。两档按顺序启动，每台客机使用独立临时系统盘，输入盘只读，两个用户态网络均设置 `restrict=on`，仅通过动态分配的宿主回环端口访问客机 HTTP。退出时关闭客机并删除临时盘。未提供远程目标或下载选项。禁止使用 Python 优化模式。

本次安装的中间包为 `luci-app-wrtflow 2.0.0-r1 aarch64_generic`，`upgrade4.apk` 的 SHA-256 为 `35679321f8e7661e001664454bc06ac239393a6a632dc1af4557bd1bf6e6aa55`。LuCI 控制器和 rpcd 插件来自该包。测试先核实 procd 服务运行，再停止服务并检查进程及套接字已清理。每档数据单独运行从归档交叉编译的 `TestBrowserFixture`，仅在客机内将私有读写套接字链接至安装包约定路径。

## 证据口径

- 设备、35 天历史和后续 5 秒采样来自 `daemon/browser_fixture_test.go` 的合成计数。历史压缩、设备归组、报表计算、Go API、Unix socket、rpcd、ubus、uhttpd 与 LuCI 会话实际运行。没有接入真实设备或 nft 流量。
- 客机缺少 `ucode-mod-socket`。通过已登录会话分别请求 `/ubus/` 的 `wrtflow.read` 和 LuCI `/api`，仪表盘另外请求 LuCI `/data`。每档共 9 次，校验状态、JSON 和所有预期设备键，拒绝缺项、重复或多余设备。小时仪表盘目标为 WAN，分析报表使用 UTC 最近一小时，分别选择空列表和前六个设备。
- 日志中 `rawBytes` 是客机另一次 `wrtflow api` 请求的 JSON 字节数，扣除结尾换行。`bytes` 为 LuCI HTTP 正文字节数或解包后的 ubus response 字节数，不含 JSON-RPC 外壳。各请求独立取样，跨采样边界数字可能变化。`ms` 为单次宿主观测耗时，不代表吞吐或分位数。
- `kib` 中 preview 是本档进程的 VmHWM，rpcd、ubusd、uhttpd 是常驻进程截至取样时的 VmHWM，MemAvailable 是当时的可用内存。各峰值不能相加，未覆盖所有瞬时子进程。128 和 256 MiB 默认分别设置 `GOMEMLIMIT=24MiB` 和 `52MiB`，可用 `--budget 52` 覆盖。夹具仍使用 standard 配置。软预算会影响历史读数上限和报表分辨率，不能视作完整 lite 档，也不能将跨档响应差异直接归因于传输。
- 最后一档业务退出后，`tests/router-transport-size.go` 在客机私有 Unix socket 上生成已知长度的 ASCII JSON。先核对客机直接读取字节数，再对 LuCI 和认证 ubus 解包结果逐字节比对。首次失败即停止该客机的定长对照并返回非零。该对照仅测传输，不计入业务请求。结构化 JSON 的转义和封装开销不同，不能据此推导任意响应的精确字节上限。

## 实测结果

两档合计 72 次业务读取全部通过。下表列出本次 LuCI 正文大小，单位为字节。除专列的 `/data` 外均取自 `/api`。最后一列为每次夹具进程的峰值 RSS。

| 客机 MiB | 终端 | 仪表盘 | /data | 设备清单 | 分析 | 分析六设备 | 峰值 KiB |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 128 | 10 | 9980 | 14552 | 5059 | 23788 | 87682 | 16436 |
| 128 | 80 | 22338 | 29559 | 40268 | 45479 | 46972 | 26252 |
| 128 | 200 | 50990 | 68051 | 100610 | 81141 | 82751 | 25456 |
| 128 | 500 | 124064 | 165725 | 251621 | 122918 | 124525 | 25740 |
| 256 | 10 | 9979 | 14551 | 5059 | 23816 | 87749 | 17300 |
| 256 | 80 | 27783 | 38095 | 40268 | 56453 | 120385 | 33984 |
| 256 | 200 | 52319 | 69380 | 100610 | 81085 | 82598 | 47552 |
| 256 | 500 | 124063 | 165724 | 251621 | 141045 | 142649 | 45952 |

500 台时，128 MiB 客机的 rpcd、ubusd、uhttpd 峰值分别为 2096、952、2272 KiB，256 MiB 客机分别为 2844、1096、2484 KiB。128 MiB 的一次 `/data` 读取耗时 1782.3 ms，256 MiB 对应请求为 15.7 ms。请求成功不能说明低内存下延迟稳定。

**定长对照在两档均失败，完整命令退出码为 1。** 16、256、512、768、1000、1023 KiB 的 LuCI 和认证 ubus 结果全部逐字节匹配。1024 KiB 时，客机 `wrtflow api` 仍能读出 1048576 字节，LuCI `/api` 在 22 秒超时，紧接着 `pidof rpcd` 有结果，`ubus -t 2 list wrtflow` 返回 `Command failed: Not found`。两档此时可用内存分别为 21676、128976 KiB。脚本在此停止，未对 1024 KiB 再发认证 ubus 请求。另一次独立初测在 128 MiB 客机直接走认证 ubus 读取 1032 KiB 时超时。

现有证据将失败范围缩小到 Unix socket 直接读取之后的转发路径，不能确定是哪一个进程或哪项内部限制导致。未测试安装 ucode socket 扩展的路径。`daemon/api.go` 的 2 MiB 上限不足以保证缺少该扩展时可完整传输。建议为 rpcd 路径按封装后的实际大小预留余量，大集合分页或分块，超限时明确返回错误，并核实后续小请求仍然可用。未改动产品代码。

只复验业务或单独比较内存预算可运行以下命令。

```sh
python3 tests/router-transport.py --workload-only
python3 tests/router-transport.py --ram 128 --budget 52 --count 200 --workload-only
```

在 128 MiB 客机单独用 52 MiB 软预算运行 200 台时，直接查询仪表盘得到 52319 字节，随后认证 ubus、LuCI `/api` 和 `/data` 均返回 `unavailable`。后两者 HTTP 状态仍为 200。内核报告 `Killed process 3843 (preview)`，匿名 RSS 为 39424 KiB。早期未设软预算时，200 台夹具在就绪前即被终止，匿名 RSS 为 43008 KiB。两次都属于夹具内存不足，不能用来判定传输上限。合成历史集中构造与生产长期采样的内存曲线不同，建议单独评估小内存设备的缺省档位。
