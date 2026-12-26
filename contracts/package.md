# J01 离线制包契约

先运行 `ARCH=aarch64_generic sh tools/build.sh`，再用相同 ARCH 运行 `sh tools/package.sh`。默认架构为 aarch64_generic，另支持 x86_64 和既有 ARM64 别名。构建需要 Go、Node 和锁定的前端依赖。制包读取 build/arch 和 build/root，架构不符时拒绝制包。默认生成 dist/luci-app-wrtflow-2.0.0-r3.<arch>.apk，FORMAT=ipk 生成 dist/luci-app-wrtflow_2.0.0-r3_<arch>.ipk，FORMAT=both 生成两者。保留 VERSION 和 APK_TOOL 覆盖。只替换同名成功产物。

两个格式使用相同的 Linux ELF、LuCI 文件、服务脚本和依赖清单。运行时配置和历史数据不随包分发。安装时启用并启动服务，升级和回退时保留启用状态，卸载时停止并禁用。设置 IPKG_INSTROOT 时跳过在线动作。包未签名，离线验证检查结构与内容，不提供发布者身份认证。

## 复现环境

`sh tests/package.sh aarch64_generic` 与 `sh tests/package.sh x86_64` 分别只验证指定的架构。省略参数按前述顺序验证两者。每个架构分两个临时目录独立制包，逐包核对 SHA-256 和完整内容，反向架构必须返回预期的错误码和说明。当前架构未通过时不把暂存结果移入交付目录。`sh tools/verify.sh package` 另补建 ARM64 并生成供客机使用的联合摘要。分开执行时应在第二个架构通过后按该脚本的 packages 函数补做这两步。

两种包都依赖 `luci-base luci-mod-status ucode-mod-fs nftables-json kmod-nft-core rpcd ucode-mod-ubus`。ucode-mod-socket 可选。包中只包含默认 UCI 配置，IPK 通过 conffiles 声明 /etc/config/wrtflow，APK 使用系统对 /etc 的保护规则。

固定源码、工具链、前端依赖及 SOURCE_DATE_EPOCH（默认 1704067200）后，可在同一环境中比较 SHA-256。原生 APK 路径需要独立 Linux 环境中的 root 和完整 apk-tools v3。IPK 仅需 Python 3.9+。没有 apk 或显式设置 APK_VM=1 时，APK 路径使用 Python 3.9+、bsdtar、cpio、find、qemu-system-x86_64。macOS 系统 tar 即 bsdtar。QEMU 使用 TCG，无网卡，不挂载宿主目录，只写临时磁盘。显式执行 `python3 tools/package-fetch.py` 可通过 curl 从下列官方 HTTPS 地址下载镜像到仓库根目录的 .work/。下载和构建共用 tools/package-images.json 中的 SHA-256。已有文件校验通过时直接复用，下载失败或校验不符时保留原文件。也可手动放入文件。默认构建及验证全程离线。

- [Alpine 3.23.8 minirootfs](https://dl-cdn.alpinelinux.org/alpine/v3.23/releases/x86_64/alpine-minirootfs-3.23.8-x86_64.tar.gz)
- [Alpine 3.23.8 virt ISO](https://dl-cdn.alpinelinux.org/alpine/v3.23/releases/x86_64/alpine-virt-3.23.8-x86_64.iso)
- [OpenWrt 24.10.4 rootfs](https://downloads.openwrt.org/releases/24.10.4/targets/x86/64/openwrt-24.10.4-x86-64-rootfs.tar.gz) 仅用于生命周期测试。

运行 `sh tests/package.sh`，依次为两个架构各构建两轮并核对 SHA-256。单独测试某架构时，在完成该架构构建后执行 `ARCH=x86_64 FORMAT=both PACKAGE_TEST=1 sh tools/package.sh`，按需替换 ARCH。测试使用真实 apk 和 chroot 内的 opkg，模拟 rc.common 和 APK 依赖包，使用当前源码生成 1.1.0-r3 旧版本夹具。opkg 对已修改配置显示 resolve_conffiles 提示，测试会检查原配置和新配置副本。ARM64 仅验证包管理事务和 ELF 架构。测试不运行目标守护进程，不覆盖真实 procd、重启或历史数据迁移。

仅通过 `sh tests/package.sh` 或上述 PACKAGE_TEST 入口启动生命周期验证。虚拟机每次启动生成随机标记，APK 和 IPK 测试分别校验对应根目录标记及内核命令行。三个客体脚本在缺少匹配标记时会在任何写入前退出。rc.common 替身单独记录 rpcd reload，不改变 wrtflow 服务状态。
