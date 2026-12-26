# J06 旧版升级测试包

仅用于本地隔离测试，禁止发布。运行 `sh tools/legacy-package.sh` 从本地 Git 对象 8339e9c5665723d80cf971588b6779d4198e20be 归档构建。没有完整 Git 历史时可传入原版源码目录，例如 `sh tools/legacy-package.sh /path/to/original`。两种方式均校验构建输入，拒绝混用新版文件。

默认构建 ARM64（`aarch64_generic`）。运行 `ARCH=x86_64 sh tools/legacy-package.sh` 可构建 x86_64 旧包，也可在命令末尾附上原版源码目录。脚本只接受这两个架构，打包前检查 `build/arch`、小端 ELF64 文件头和机器类型。两种包可以共存，校验通过后只替换同架构的测试包，不使用仓库的 build 或 dist 目录。

- `.work/legacy/luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk`
- `.work/legacy/luci-app-wrtflow-1.1.0-r3.x86_64.apk`

需要本机 Go、Node、npm、已安装且匹配旧版锁文件的 esbuild 和 lucide-static，以及 contracts/package.md 所列的 QEMU、Python、bsdtar、cpio 和两份 Alpine 镜像缓存。全程离线，不执行安装、升级或联网下载。原始源码目录和当前源码目录均不作为构建输出目录。

原版命令在 Linux root 环境中执行 tools/package.sh，使用原版 build/root、四个生命周期钩子和五项依赖。本工具在隔离副本中执行原版 tools/build.sh，借用 2.0 的断网临时虚拟机执行原版 tools/package.sh，统一时间戳并校验解包内容。原版发布包和复建包均未签名。工具链和打包时间可能不同，复建包不能沿用发布文件的哈希，也不能证明发布者身份。

升级测试需预先准备对应架构的当前包和 ImmortalWrt 镜像缓存。使用 `--previous` 显式传入旧包路径，避免默认从 `dist/` 读取。

```sh
python3 tests/router-lifecycle.py --arch aarch64_generic --upgrade --reboot --previous .work/legacy/luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk
python3 tests/router-lifecycle.py --arch x86_64 --upgrade --reboot --previous .work/legacy/luci-app-wrtflow-1.1.0-r3.x86_64.apk
```
