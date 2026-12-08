# 三个引擎怎么进 fpk（#9）

> 调研日期：2026-12-08。范围：wayfinder #9。地图 #1 的约束：7zz + unrar + libarchive 三引擎都必需；许可证与包体积不是约束（个人使用）；x86_64 优先，`os_min_version=1.2.0401`；arm64 首版不做但记录可用性/体积；应用名 `easyzip`。
>
> 结论先行。所有“实测”数字都是本机 2026-12-08 对下载到的官方/源码工件计算或解析得到的；没有在 fnOS 上运行过任何二进制（本机是 Windows，无法执行 Linux ELF），运行时行为一律列在“未验证”。

## 1. 结论

**v1（x86_64）推荐：三个引擎全部以“自包含静态二进制”进 fpk，Go 应用 `CGO_ENABLED=0`，libarchive 用子进程 `bsdtar`，不做 cgo 静态链接。**

| 决策 | 内容 | 依据 |
| --- | --- | --- |
| 7zz | 用官方 **7zzs 26.06**（静态版），不用 7zz 动态版 | 官方 7zzs 3,759,224 B，实测无 `PT_INTERP`/`DT_NEEDED`；7zz 动态需 GLIBC_2.14–2.16 |
| unrar | **源码编译 7.23**（`unrarsrc-7.2.7`），用 Zig c++ musl 静态链 | 官方 Linux 二进制是动态 glibc，且包内许可是 40 天试用 EULA，不能随包分发；7.23 是 RARLAB 当前稳定源码，7.30 还是 beta 且没有 `unrarsrc-7.30.2` |
| libarchive | 编译成静态 **bsdtar 3.8.11**，作为子进程调用；**不**用 cgo 把 libarchive 链进 Go | 纯 Go 应用、Windows 上可交叉编译、与另两个引擎调用方式一致；避开静态 glibc 的 iconv/gconv 运行期依赖 |
| 运行时依赖 | 三个二进制全部静态（musl/自带），Go 应用静态（CGO off）→ fpk 不依赖 fnOS 的 glibc 版本 | 实测 ELF：`interp=None`、`needed=[]`、无 `GLIBC_*` 字符串 |
| 体积 | x64 引擎合计 **6,576,792 B（≈6.27 MiB）** | 3,759,224 + 660,984 + 2,156,584 |
| fnOS 声明 | 每个架构一个 fpk；x64 用 `platform=x86`，arm64 用 `platform=arm`；`os_min_version=1.2.0401` | fnOS manifest/FAQ 文档；100zip 先例 |
| 构建主机 | Windows 可以完成：Go 交叉编译 + fnpack 1.3.4 Windows 版 + Zig 重建引擎；打包后需修可执行位 | fnpack 官方文档列 Windows 版；100zip 在 Windows 上用 fixmodes 修 fpk |

**arm64 姿态（首版不做）**：7zzs 26.06（3,105,552 B）和 unrar 7.23（626,008 B）都已拿到静态产物；bsdtar arm64 本次没编，按同一 recipe 用 `aarch64-linux-musl` 预计 ~2.1 MB（未验证）。arm64 仍是一个独立 fpk，`platform=arm`，不要用 `platform=all`。

**需要 lead 决定的事**：① 发布签名证书/私钥有没有（没有就只能 `--nosign` 本地装，不能上架）；② bsdtar 是否补 liblzma（补了 `.tar.xz` 可走 libarchive，不补则按 engine-matrix §8 把 `.tar.xz` 路由给 7zz）；③ 引擎二进制是提交进仓库（推荐，6.6 MB/架构）还是构建时下载；④ arm64 的启动时间。

---

## 2. x86_64 引擎清单（实测）

| 引擎 | 版本 | 产物 | 字节 | sha256 | 许可证 | 链接方式 | glibc 依赖 |
| --- | --- | --- | ---: | --- | --- | --- | --- |
| 7-Zip | 26.06 | `7zzs` | 3,759,224 | `0b58a64e71ebdf53751cd954cad1cc552c6a11ef51336bee6acafbdc54c28c1f` | LGPL-2.1+（部分带 unRAR restriction；另有 BSD-3/BSD-2 片段） | 静态 ELF，`type=EXEC`，无 `PT_INTERP`，`DT_NEEDED=[]` | 无 |
| unrar | 7.23 | `unrar` | 660,984 | `50d969d023b5d7a7bbbd1e4887cdd451ad71418f314c46f2cdfbb19263ec3b1a` | freeware（非开源） | 静态 ELF（musl），无 `PT_INTERP`/`DT_NEEDED` | 无 |
| libarchive / bsdtar | 3.8.11 | `bsdtar` | 2,156,584 | `007855f7198817182f63738cb6c391a0157723ab7af9a8dff2d99460ee67cc94` | BSD-2-Clause（依赖另有许可） | 静态 ELF（musl），无 `PT_INTERP`/`DT_NEEDED` | 无 |
| **合计** | | | **6,576,792** | | | | |

来源工件与校验：

| 输入 | 下载地址 | 归档字节 | sha256 |
| --- | --- | ---: | --- |
| 7-Zip 26.06 Linux x64 | https://github.com/ip7z/7zip/releases/download/26.06/7z2606-linux-x64.tar.xz | 1,575,552 | `2b539cf067b2ad48e1baa5093dbaa8818b73542d1222a0ffde9dc5f2922ea62e` |
| unrar 7.23 源码 | https://www.rarlab.com/rar/unrarsrc-7.2.7.tar.gz | 270,458 | `01d903a7dcf413cb2925696d7796e48e38d471f79bfe7ef3ad2aebf6c12dbefd` |
| libarchive 3.8.11 | https://github.com/libarchive/libarchive/releases/download/v3.8.11/libarchive-3.8.11.tar.xz | 6,754,236 | `a3dc0872b1b39da34dc18ef1b944f0f11ffd37425d70ae04be679279f1cf43d2` |

- 7zzs 的静态性同时有官方 readme 说明：“7zzs … compiled with static system library linking … does not use external shared library (.so) files”（`.scratch/tmp/engine-pkg/7z-x64/readme.txt:25,60-62`）和本机 ELF 解析双重证据。
- unrar 的编译命令（本机，Zig 0.17.1）：`zig c++ -target x86_64-linux-musl -O2 -std=c++11 -D_FILE_OFFSET_BITS=64 -D_LARGEFILE_SOURCE -DRAR_SMP -DUNRAR -static -pthread -s`，按 makefile 的 49 个 `.cpp` 编译；耗时约 22–27 s，仅有 warning，无 error。产物用 `.scratch/tmp/engine-pkg/elfinfo2.py` 验证为 `type=2 (EXEC), machine=62, interp=None, needed=[]`，且不含 `GLIBC`/`GLIBCXX` 字符串。
- bsdtar 的构建：libarchive 3.8.11 的 `libarchive/*.c` 134 个 + `tar/{bsdtar,cmdline,creation_set,read,subst,util,write}.c` + `libarchive_fe/{lafe_err,lafe_explicit_bzero,lafe_setmode,line_reader,passphrase}.c`；静态链 `libz.a`（zlib 1.3.1）、`libbz2.a`（bzip2 1.0.8）、`liblz4.a`（lz4 1.10.0）、`libzstd.a`（zstd 1.5.7），`zigcc -static -s -pthread`。zstd 必须加 `-DZSTD_DISABLE_ASM` 重编，否则静态库引用 `HUF_*_asm` 符号链接失败。**该 bsdtar 不含 xz/lzma**（未链 liblzma），体积是下限。

### 2.1 明确不采用的版本

| 版本 | 字节 | 动态依赖（实测） | 不采用原因 |
| --- | ---: | --- | --- |
| 7-Zip 26.06 `7zz` x64 | 2,878,024 | `PT_INTERP=/lib64/ld-linux-x86-64.so.2`；NEEDED `libpthread/libstdc++/libgcc_s/libc`；符号 `GLIBC_2.14`、`GLIBC_2.16` | 动态版体积只小 ~0.88 MB，却引入 glibc/libstdc++ 依赖；7zzs 已静态且官方支持 |
| 7-Zip 26.06 `7zz` arm64 | 2,465,160 | `PT_INTERP=/lib/ld-linux-aarch64.so.1`；`GLIBC_2.17` | 同上 |
| RARLAB 官方 `unrar` x64（7.23 包） | 441,632 | 动态；`GLIBC_2.14`、`GLIBCXX_3.4.21` | 包内 `license.txt` 是 RAR EULA：40 天试用，且“unlicensed trial version may not be distributed inside of any other software package without written permission”（`.scratch/tmp/engine-pkg/rarlinux-723/rar/license.txt:14-17,25-30`）；不能随 easyzip 分发 |

> 结论：官方 unrar 二进制只适合本机核对，不适合作为 fpk 载荷；必须从源码编。

---

## 3. arm64 现状（首版不做，仅记录）

| 引擎 | 版本 | 产物字节 | sha256 | 状态 |
| --- | --- | ---: | --- | --- |
| 7zzs | 26.06 | 3,105,552 | `265e45b5847392c0cd97a84acb6b3f9933c3e43d698fb5a2979f5e9a80c05758` | 官方 arm64 tarball（1,326,668 B，sha256 `edcc408aacce77da5223728f2eceb5e9f6dc713b8a9df934ad21e2a7f7560627`）；实测静态，`machine=183` |
| unrar | 7.23 | 626,008 | `fcbe1f10ea621e920961664f5f58ce56de3efb0e7344652f9a53f9777da17d6d` | 用同一命令、`-target aarch64-linux-musl` 编出；实测静态，`machine=183` |
| bsdtar | 3.8.11 | 未编 | — | 同一 recipe 换 `aarch64-linux-musl`；预计 ~2.0–2.2 MB，**未验证** |

arm64 已知载荷 3,731,560 B；加上 bsdtar 估计 ~5.8 MB。RARLAB 没有 Linux ARM64 二进制（下载页只有 macOS ARM64），所以 arm64 的 unrar 也只能源码编。

---

## 4. 许可证与随包文件

### 4.1 上游条款（原文核对）

- **7-Zip**：`License.txt` 明确 `7zz/7zzs` 主体是 GNU LGPL，部分代码是 “GNU LGPL with unRAR license restriction”，另有 BSD-3/BSD-2 片段；**二进制分发必须复现本文件的许可信息**（`.scratch/tmp/engine-pkg/7z-x64/License.txt:8-15`）。unRAR restriction 全文在 `:129-141`：不得用 unRAR 源码重建 RAR 压缩算法；修改 unRAR 源码再分发需在文档/源码注释中声明。
- **unrar**：源码 freeware，可用于任何处理 RAR 的软件，但不得开发 RAR 兼容压缩器；**允许随其他软件包分发**；修改源码分发须附该段全文（`.scratch/tmp/engine-pkg/unrarsrc727/unrar/license.txt:13-24`）。我们只改编译参数、没改源码，随包附 `license.txt` 即可。
- **libarchive**：BSD-2-Clause，保留版权声明即可（`COPYING`，3,089 B）。
- 静态链入的依赖：zlib（zlib 许可）、bzip2（BSD 式）、lz4（lib 目录 BSD-2）、zstd（BSD）、musl（MIT）。这些都必须随包附许可。
- Go 二进制：Go runtime 是 BSD-3；发布时把 Go 的 `LICENSE` 一并放进 `licenses/`。

### 4.2 建议随包文件

| 文件 | 来源 | 字节 | 放置 |
| --- | --- | ---: | --- |
| `License.txt` | 7-Zip 26.06 | 6,029 | `app/vendor/7zip/linux-x64/License.txt`（与 7zzs 同目录，满足“binary form must reproduce”） |
| `license.txt` | unrar 7.23 源码 | 1,976 | `app/vendor/unrar/linux-x64/license.txt` |
| `COPYING` | libarchive 3.8.11 | 3,089 | `app/vendor/libarchive/linux-x64/COPYING` |
| `LICENSE` | zlib 1.3.1 | 1,002 | `app/licenses/zlib-LICENSE` |
| `LICENSE` | bzip2 1.0.8 | 1,896 | `app/licenses/bzip2-LICENSE` |
| `LICENSE` | lz4 1.10.0 | 646 | `app/licenses/lz4-LICENSE` |
| `LICENSE` | zstd 1.5.7 | 1,549 | `app/licenses/zstd-LICENSE` |
| `COPYRIGHT` | musl（Zig 自带） | 6,204 | `app/licenses/musl-COPYRIGHT` |
| Go `LICENSE` | Go 工具链 | — | `app/licenses/GO-LICENSE` |
| `NOTICE.md` | 本仓库 | — | `app/licenses/NOTICE.md`，汇总版本/来源/许可证 |

7-Zip 的 LGPL 合规：发布二进制时同时提供对应源码的获取方式。26.06 官方源码包是 `7z2606-src.tar.xz`（1,567,328 B，sha256 `a4e374c8f864f51df48c2cfd0e1413ec3b2ea030deae852d6a655402ebb61ac4`，https://github.com/ip7z/7zip/releases/download/26.06/7z2606-src.tar.xz）。我们不改 7-Zip 源码，只需在 `NOTICE.md` 写明版本、来源 URL、sha256，并保留 `License.txt`；如果以后打补丁，则必须发布修改后的源码。

> 没有找到 fnOS 对许可证文件位置/命名的硬性规定；上面是上游许可证要求 + 参考项目惯例，不是 fnOS 强制约定。

---

## 5. glibc、iconv 与文件名编码

### 5.1 glibc 依赖结论

三个选定的二进制都不依赖 glibc：

- 7zzs x64/arm64：`PT_INTERP=None`、`DT_NEEDED=[]`、无 `GLIBC_*` 字符串（本机 `elfinfo2.py`）。
- unrar x64/arm64：Zig musl 静态链接，同上。
- bsdtar x64：Zig musl 静态链接，同上。
- Go 应用：`CGO_ENABLED=0`，纯静态 Go 二进制，不经过 glibc。

因此 fnOS 底包的 glibc 版本对运行不是约束。作为背景：本次抓取的 fnOS 开发者文档没有写底包发行版/glibc；社区二手信息称 fnOS 基于 Debian 12（bookworm，glibc 2.36），例如 `https://club.fnnas.com/forum.php?mod=viewthread&action=printable&tid=56241` 与 https://club.fnnas.com/forum.php?mod=viewthread&action=printable&tid=14345。Debian 官方 security tracker 确认 bookworm 的 glibc 是 2.36（https://security-tracker.debian.org/tracker/source-package/glibc）。**这条是 secondary evidence，不作为构建前提。**

### 5.2 为什么 libarchive 用子进程而不是 cgo

- **cgo 路线**：Go 构建要 `CGO_ENABLED=1`，需要 Linux 目标的 C/C++ 工具链和整套静态依赖（zlib/bz2/lzma/zstd/lz4，视启用项）；从 Windows 交叉编译还要额外准备 Zig/交叉 cc。更关键的是 **iconv**：
  - glibc 的 iconv 用运行期可加载的 gconv 模块。glibc 手册说静态链接的二进制“能够加载共享对象”，所以静态链接并非绝对禁止（https://sourceware.org/glibc/manual/latest/html_node/glibc-iconv-Implementation.html）；但 Fedora 2015-12-10 的 PSA 明确静态 glibc 不受支持，并把 “All encoding conversions (gconv/iconv)” 列入不支持的 API（https://www.spinics.net/lists/fedora-devel/msg217301.html）。实际含义：**静态 glibc 的 iconv 依赖目标机 `/usr/lib/.../gconv` 模块，且与构建时的 glibc 版本敏感**，不是自包含。
  - musl 的 iconv 是内置转换表：源码里直接有 GB18030/GBK/GB2312/Big5/EUC-KR（`.scratch/tmp/engine-pkg/zig-x86_64-windows-0.17.1/lib/libc/musl/src/locale/iconv.c:25-58`），不依赖 gconv；musl 0.9.13 起支持主要 CJK 编码（musl release notes，`docs/https_musl_libc_org_releases_html.txt:883-884`）。GNU libiconv 静态链接也自带转换器。
  - 所以“静态 libarchive + iconv”只有在 musl 或 GNU libiconv 下才真正自包含；走 glibc 静态是最容易在目标机翻车的组合。
- **libarchive 的构建开关（3.8.11）**：CMake 的 `BUILD_SHARED_LIBS` 默认是 ON（`CMakeLists.txt:221`），要静态库必须显式 `-DBUILD_SHARED_LIBS=OFF`；iconv 检测先试 libc、再试 libiconv，静态 libiconv 走 `LIBICONV_STATIC`（`:1073-1111,:1133-1146`），`ENABLE_ICONV` 在 `:255`。这也说明“静态”本身不等于“自包含 iconv”，要看你链的是哪套 libc/iconv。
- **子进程路线**：bsdtar 是一个独立静态 ELF，和 7zzs/unrar 完全同一种调用/错误处理/升级方式；Go 保持 `CGO_ENABLED=0`，Windows 上直接 `GOOS=linux` 交叉编译；bsdtar 升级不用重编 Go 应用。代价是每次调用多一个进程（毫秒级）和 2.16 MB 体积，对这个桌面归档应用可接受。
- **结论**：v1 用子进程 bsdtar。若将来一定要库内调用，优先在 Linux CI 里用 musl 工具链静态链 libarchive + musl iconv，并明确禁用 glibc 静态 iconv 路线。

### 5.3 文件名编码怎么处理

- libarchive 在非 Windows 平台默认**不做**编码转换：`archive_string_default_conversion_for_read` 直接 `return (NULL);`（`libarchive/archive_string.c:1863-1869`），所以 bsdtar 落盘名是原始字节，正好可以交给应用层“探测编码 → 重命名”。
- 需要引擎端转换时，`--hdrcharset=GBK` 会走 `archive_string_conversion_from_charset`（zip 读取器 `archive_read_support_format_zip.c:3762-3777`；tar 也有该选项）。本机 bsdtar 的 `config.h` 有 `HAVE_ICONV 1`、`ICONV_CONST` 为空（`.scratch/tmp/engine-pkg/build/la/config.h:34,44,150`），二进制里也能找到 `hdrcharset` 字符串；但**运行期没测过**。
- 7-Zip 在 Linux 上 `-mcp` 不改落盘名，unrar 的 `-sc` 也不改文件名（engine-matrix §6 已核对）。因此跨引擎统一、可靠的路线仍是 **引擎按原始字节落盘 → 应用层探测 GBK/UTF-8/Big5 → 重命名**；`--hdrcharset` 只作为 zip 的兜底开关。
- 注意：这条路线要求应用层能拿到原始文件名（不要经过会做 UTF-8 替换的中间层），并在重命名前处理冲突/非法字符。

---

## 6. fnOS fpk 约束（官方文档 + 本地先例）

| 事项 | 事实 | 来源 |
| --- | --- | --- |
| 架构值 | `platform=x86` 仅 x86_64；`platform=arm` 仅 aarch64；`platform=all` 仅当包内没有架构特定二进制，且不会自动兼容两个架构 | developer.fnnas.com/docs/core-concepts/manifest:15-20；docs/faq:5-15 |
| 缺省 | 不填 `platform` 默认 `x86` | docs/faq:5-15 |
| 分架构 | 同时含两架构会变大，官方建议分别打 x86/arm 包；填 `all` 需两架构分别验证 | docs/faq:5-15 |
| os_min_version | 最低支持的 fnOS 版本；按真实测试设置；`os_max_version` 可选 | manifest:31-34 |
| 开放 API | 首期能力要求 fnOS `1.2.0401`、宿主 App `1.34.0`；使用时应让 `os_min_version` 至少匹配 | `.scratch/docs/package-model.md:95`；update-log:31 |
| 安装目录 | `/var/apps/{appname}`，含 `target/`（应用文件）、`cmd/`（生命周期脚本）、`config/`、`wizard/`、`ICON.PNG` 等 | framework:5-52 |
| 打包工具 | fnpack 1.3.4 提供 Windows x86_64 版；`fnpack build --directory <path>`；`--nosign` 仅本地调试，不能上架 | docs/cli/fnpack:9-13,102-129 |
| 体积上限 | 在 developer.fnnas.com 的 manifest/fnpack/framework/FAQ 与本地 `.scratch/docs` 中**没有找到**官方 fpk 体积上限；100zip v0.5.29 x64 fpk 为 14,192,123 B，说明 >10 MB 可用 | 本机检索；`docs/research/2026-12-08-100zip-latest-release.md` |
| 包名 | 100zip 先例：`100zip_<version>_x86_64.fpk`；FnSmartZIP 用 `<App>_<version>_<variant>_<arch>.fpk` | 100zip build-fpk.ps1:125；FnSmartZIP audit-fpk.js:19-33 |

对 easyzip v1：

- `manifest` 里 `appname=easyzip`，`platform=x86`，`os_min_version=1.2.0401`；arm64 包以后用 `platform=arm`。
- 每个架构单独出一个 fpk；不要 `platform=all`。
- `os_min_version=1.2.0401` 是地图按开放 API 下限定的；如果 #15 最终不用开放 API，可以按实际测试降到 1.2.0，但不要低于真实依赖。
- 100zip 先例里的 `micro_app=true`、`ctl_stop=true` 不是 fnOS 强制项，是否使用由 #15 的形态决定。

---

## 7. fpk 布局

### 7.1 staging 布局（x64）

```text
build/staging/easyzip-x86/
├── manifest                     # appname=easyzip, platform=x86, os_min_version=1.2.0401
├── ICON.PNG
├── ICON_256.PNG
├── config/
│   ├── privilege
│   └── resource
├── cmd/                         # 生命周期脚本，0755、LF、POSIX sh
│   ├── install_init
│   ├── install_callback
│   ├── main
│   ├── upgrade_init
│   ├── upgrade_callback
│   ├── uninstall_init
│   ├── uninstall_callback
│   ├── config_init
│   └── config_callback
├── wizard/
└── app/                         # 打包后成为内层 app.tgz 的根，安装到 target/
    ├── bin/easyzip              # 0755, Go linux/amd64
    ├── vendor/7zip/linux-x64/7zzs
    ├── vendor/7zip/linux-x64/License.txt
    ├── vendor/unrar/linux-x64/unrar
    ├── vendor/unrar/linux-x64/license.txt
    ├── vendor/libarchive/linux-x64/bsdtar
    ├── vendor/libarchive/linux-x64/COPYING
    └── licenses/
        ├── NOTICE.md
        ├── zlib-LICENSE
        ├── bzip2-LICENSE
        ├── lz4-LICENSE
        ├── zstd-LICENSE
        ├── musl-COPYRIGHT
        └── GO-LICENSE
```

安装后的路径是 `/var/apps/easyzip/target/{bin,vendor,licenses}`：fnOS 的 `app/` 目录内容成为内层 `app.tgz` 的根，也就是 `target/` 的内容。证据：100zip 的 `cmd/main` 把 `TRIM_APPDEST` 当 target 根，直接找 `${DEST}/bin/100zip`（`.scratch/refs/100zip/cmd/main:22,42`）；FnSmartZIP 的审计脚本在 fpk 内层找 `vendor/7zip/linux-x64/7zzs`（`.scratch/refs/FnSmartZIP/scripts/audit-fpk.js:106-113`），而 staging 路径是 `app/vendor/...`。

运行期用 `TRIM_APPDEST` 拼引擎路径，例如：

```sh
ENGINE_DIR="${TRIM_APPDEST:-/var/apps/easyzip/target}/vendor"
"$ENGINE_DIR/7zip/linux-x64/7zzs" i
"$ENGINE_DIR/unrar/linux-x64/unrar"
"$ENGINE_DIR/libarchive/linux-x64/bsdtar" --version
```

arm64 包把三个 `linux-x64` 换成 `linux-arm64`，`platform=arm`，文件名后缀 `_arm64`；staging 里不要同时放两套引擎（审计会查“意外架构”）。

### 7.2 内层 `app.tgz` 与权限位

FnSmartZIP 的审计脚本显示 fpk 外层是 tar，里面有 `manifest` 和 `app.tgz`，内层 tar 的条目路径就是 `vendor/...`（audit-fpk.js:99-113）。Windows 上的 fnpack 不保留 Unix 权限位（100zip build-fpk.ps1:95-96 明确写了这一点），所以打包后必须重写内层 tar 的 mode：

- `app/bin/easyzip` → 0755
- 三个引擎二进制 → 0755
- `cmd/*` → 0755
- 其余文件 0644，目录 0755

100zip 的做法是单独编一个 Go 工具 `fixmodes.exe`，在 `fnpack build` 之后改写 fpk（build-fpk.ps1:113-127）；FnSmartZIP 在 Linux/Node 侧用 `chmod`（build-fpk.js:68-96）。Windows 构建主机上应照 100zip 做后处理，不能假设 fnpack 会保留可执行位。

---

## 8. 构建脚本组织

### 8.1 仓库布局

```text
easyzip/
├── cmd/easyzip/                 # Go 入口
├── internal/                    # 业务代码
├── app/                         # 打包载荷源
│   ├── bin/                     # go build 产物（gitignore）
│   ├── vendor/<engine>/<arch>/  # 引擎二进制（提交，见下）
│   └── licenses/
├── scripts/
│   ├── fetch-vendor.ps1         # 下载官方 7z tarball、校验 sha、解出 7zzs/License
│   ├── build-engines.ps1        # 可选：Zig 重建 unrar / bsdtar，写 vendor.lock.json
│   ├── build-fpk.ps1            # -Arch x64|arm64：go build → stage → fnpack → fixmodes → rename
│   └── audit-fpk.ps1            # 校验 manifest、内层文件、ELF、权限、sha
├── tools/
│   ├── elfinfo/                 # Go：debug/elf 检查 PT_INTERP/ImportedLibraries
│   └── fixmodes/                # Go：重写 fpk 内层 app.tgz 的权限位（照 100zip）
├── vendor.lock.json             # version/arch/file/sha256/bytes/license/source
└── manifest
```

**引擎二进制提交进仓库**（`app/vendor/`），而不是每次构建重新下载/编译：

- Linux 引擎体积合计 6.27 MiB（x64），对 Git 仓库可接受；FnSmartZIP 就是把 `7zzs` 提交在 `app/vendor/7zip/linux-x64/` 下。
- Windows 构建主机不必每次装 Zig/源码；只有版本升级时跑 `build-engines.ps1` 重建并更新 lock。
- `fetch-vendor.ps1` 仍保留，用于从官方 tarball 重新生成 7zzs（并校验 source sha256）；`vendor.lock.json` 是唯一可信清单。

### 8.2 `vendor.lock.json` 建议结构

```json
{
  "7zip": {
    "version": "26.06",
    "license": "LGPL-2.1+ with unRAR restriction / BSD",
    "arch": {
      "linux-x64": {
        "file": "app/vendor/7zip/linux-x64/7zzs",
        "sha256": "0b58a64e71ebdf53751cd954cad1cc552c6a11ef51336bee6acafbdc54c28c1f",
        "bytes": 3759224,
        "source": "https://github.com/ip7z/7zip/releases/download/26.06/7z2606-linux-x64.tar.xz",
        "sourceSha256": "2b539cf067b2ad48e1baa5093dbaa8818b73542d1222a0ffde9dc5f2922ea62e",
        "licenseFile": "app/vendor/7zip/linux-x64/License.txt"
      }
    }
  },
  "unrar": {
    "version": "7.23",
    "license": "freeware",
    "arch": {
      "linux-x64": {
        "file": "app/vendor/unrar/linux-x64/unrar",
        "sha256": "50d969d023b5d7a7bbbd1e4887cdd451ad71418f314c46f2cdfbb19263ec3b1a",
        "bytes": 660984,
        "source": "https://www.rarlab.com/rar/unrarsrc-7.2.7.tar.gz",
        "sourceSha256": "01d903a7dcf413cb2925696d7796e48e38d471f79bfe7ef3ad2aebf6c12dbefd",
        "build": "zig c++ -target x86_64-linux-musl -O2 -std=c++11 -D_FILE_OFFSET_BITS=64 -D_LARGEFILE_SOURCE -DRAR_SMP -DUNRAR -static -pthread -s",
        "licenseFile": "app/vendor/unrar/linux-x64/license.txt"
      }
    }
  },
  "libarchive": {
    "version": "3.8.11",
    "license": "BSD-2-Clause",
    "arch": {
      "linux-x64": {
        "file": "app/vendor/libarchive/linux-x64/bsdtar",
        "sha256": "007855f7198817182f63738cb6c391a0157723ab7af9a8dff2d99460ee67cc94",
        "bytes": 2156584,
        "source": "https://github.com/libarchive/libarchive/releases/download/v3.8.11/libarchive-3.8.11.tar.xz",
        "sourceSha256": "a3dc0872b1b39da34dc18ef1b944f0f11ffd37425d70ae04be679279f1cf43d2",
        "deps": {
          "zlib": "1.3.1",
          "bzip2": "1.0.8",
          "lz4": "1.10.0",
          "zstd": "1.5.7"
        },
        "features": "zip/tar/cpio/7z read; zlib/bz2/lz4/zstd; NO xz/lzma",
        "licenseFile": "app/vendor/libarchive/linux-x64/COPYING"
      }
    }
  }
}
```

### 8.3 `build-fpk.ps1 -Arch x64` 流程

1. 读 `manifest` 的 `version`（正则 `^version\s*=\s*(\S+)`，照 100zip build-fpk.ps1:20-23）。
2. （可选）`fetch-vendor.ps1`，校验 `vendor.lock.json` 里每个文件的 sha256/size。
3. 编 Go：

   ```powershell
   $env:CGO_ENABLED = "0"
   $env:GOOS = "linux"
   $env:GOARCH = "amd64"          # arm64 用 arm64
   go build -trimpath -ldflags "-s -w -X main.version=$Version" -o app/bin/easyzip ./cmd/easyzip
   ```

4. 清空并重建 `build/staging/easyzip-x86`，复制 `manifest`、`ICON.PNG`、`ICON_256.PNG`、`config`、`cmd`、`wizard`、`app`（照 100zip build-fpk.ps1:52-55）。
5. 只保留目标架构的引擎目录；重写 manifest 的 `platform`（x86/arm），防止 staging 源里写错（100zip :66-68）。
6. 检查 `cmd/*` 是 POSIX sh、LF 换行（100zip :70-93 有 bashism/CRLF 检查）。
7. 在 `dist/` 下执行 `fnpack build --directory <stage>`；产物通常为 `easyzip.fpk`（100zip 为 `100zip.fpk`，见 :99-110）。
8. 用 `tools/fixmodes` 重写权限，再改名为 `easyzip_<version>_x86_64.fpk` / `_arm64.fpk`（100zip :113-127 的模式）。
9. 生成 `SHA256SUMS.txt`（可选但推荐，FnSmartZIP 的发布审计会核对）。

### 8.4 引擎重建（版本升级时才跑）

**unrar（x64）**：

```bash
zig c++ -target x86_64-linux-musl -O2 -std=c++11 \
  -D_FILE_OFFSET_BITS=64 -D_LARGEFILE_SOURCE -DRAR_SMP -DUNRAR \
  -static -pthread -s <makefile 的 49 个 .cpp> -o unrar
```

arm64 换 `-target aarch64-linux-musl`。源码里 `unpack.cpp`、`recvol.cpp` 通过 `#include` 引入子文件，按 makefile 的 OBJECTS 清单编译即可。

**bsdtar（x64）**：

1. 用 `zig cc -target x86_64-linux-musl -O2 -fPIC` 编 zlib 1.3.1、bzip2 1.0.8、lz4 1.10.0、zstd 1.5.7（zstd 加 `-DZSTD_DISABLE_ASM`），分别 `zig ar rcs` 成静态库。
2. 编 libarchive 3.8.11：`--disable-shared --enable-static --without-openssl --without-xml2 --without-expat --without-lzo2 --without-libb2 --without-lzma --with-zlib --with-bz2lib --with-lz4 --with-zstd`，或生成等价的 `config.h`（本次因 Windows 上 autoconf/CMake 工具链问题用了手写 config.h）。
3. 编 `libarchive/*.c`（134 个）+ `tar/*.c`（7 个）+ `libarchive_fe/*.c`（5 个），用 `zig cc -static -s -pthread` 链接上述静态库。
4. 用 `tools/elfinfo` 验证静态；更新 `vendor.lock.json`。

> 更稳妥的生产构建是在 Linux CI（Debian/Ubuntu）里用官方 CMake/autotools 构建，再提交产物；Windows 上这套 Zig recipe 是为了“没有 Docker/WSL 也能重现”。本机实测 bsdtar 是手写 config.h 的构建，功能集与官方发行版可能有差异，见风险。

---

## 9. 验证 / 审计步骤

### 9.1 构建期（Windows 可做）

1. **sha256 + 字节数**：`vendor.lock.json` 与 `app/vendor` 下每个文件比对；7z 的 source tarball 也校验。
2. **ELF 静态性**：用 Go `debug/elf`（或 `.scratch/tmp/engine-pkg/elfinfo2.py` 等价逻辑）检查：
   - magic `0x7f454c46`；
   - `e_machine`：x64=62，arm64=183；
   - 不存在 `PT_INTERP`；
   - `ImportedLibraries()` 为空；
   - 字符串里没有 `GLIBC_` / `GLIBCXX_`。
3. **架构隔离**：x86 包内层只能有 `linux-x64`，不能出现 `linux-arm64`；反之亦然（照 FnSmartZIP audit-fpk.js:106-113）。
4. **fpk 结构**：外层 tar 里有 `manifest`、`app.tgz`；内层 `app.tgz` 里有 `bin/easyzip`、三个引擎、`licenses/`；manifest 的 `platform`/`os_min_version` 正确。
5. **权限位**：内层 tar 里 `bin/easyzip`、三个引擎、`cmd/*` 是 0755；其余 0644（修复后复查）。
6. **许可证文件**：`License.txt` 在 7zzs 同目录；`license.txt`、`COPYING`、依赖许可、musl/Go 许可都在包内。

### 9.2 运行期（必须在真机/VM 上做，本次未做）

1. 安装 fpk（`appcenter-cli install-fpk` 或应用中心），确认启动/停止/升级/卸载；`os_min_version=1.2.0401` 在目标 fnOS 上能装。
2. `ldd /var/apps/easyzip/target/vendor/7zip/linux-x64/7zzs` 应输出 “not a dynamic executable”；unrar、bsdtar 同样。
3. 版本冒烟：
   - `7zzs i` 列出格式；`7zzs x sample.7z`；
   - `unrar` 无参数打印 7.23；`unrar x sample.rar`（含 RAR5、加密、分卷各一）；
   - `bsdtar --version` 打印 3.8.11；`bsdtar -xf sample.tar.gz`、`sample.zip`。
4. 编码：GBK/CP936 文件名的 zip 用 bsdtar 默认路径解，确认落盘是原始字节；再用 `--hdrcharset=GBK` 验证 iconv 路径；最后验证应用层探测/重命名。
5. `.tar.xz`：若 bsdtar 未带 liblzma，确认路由到 7zz 能解；若要求 libarchive 也能解，按 §8.4 补 lzma 重编。
6. 安全：路径穿越（`../`）、符号链接、绝对路径、zip bomb、分卷缺失；三引擎分别测。

---

## 10. 风险与未验证项

1. **所有 Linux 二进制的运行期行为都未验证**：本机是 Windows，只能做 ELF 静态检查；unrar/bsdtar 是交叉编译产物，7zzs 是官方二进制，但都没在 fnOS 上执行过。首个 fpk 必须在真机/VM 做 §9.2 的冒烟。
2. **bsdtar 是手写 config.h 构建的**：没有走官方 configure/CMake，可能缺少某些格式/选项/ACL/xattr 特性；体积 2,156,584 B 是“这个配置”的实测值，不是官方构建的值。生产升级时建议在 Linux CI 用官方构建重做，或至少把 config.h 纳入版本控制并补充格式测试。
3. **bsdtar 不含 xz/lzma**：体积是下限；`.tar.xz` 目前必须路由给 7zz。若 #15 要求 libarchive 独立处理 `.tar.xz`，需要补 liblzma（xz 5.8.1），体积会增加，未实测。
4. **bsdtar arm64 未构建**：体积/静态性都是估计；需要时按同一 recipe 重跑。
5. **iconv 运行期未验证**：musl 源码里确认有 GBK/GB18030/Big5 内置表，bsdtar 也编进了 `HAVE_ICONV`，但 `--hdrcharset=GBK` 在目标机上的实际行为没跑过。主路线仍是应用层探测+重命名，不依赖 iconv。
6. **fnOS 底包 glibc 没有官方文档确认**：社区二手信息为 Debian 12 / glibc 2.36；因为三引擎+Go 全静态，这条不影响运行，但不要把它写进对外兼容性声明。
7. **fnOS fpk 体积上限未知**：没有找到官方上限；100zip 14 MB 的包可用只是先例，不等于官方允许任意大。easyzip 预计 ~15–20 MB（引擎 6.27 MiB + Go/前端），**未实测**。
8. **Windows fnpack 的权限位行为**：100zip 明确说 Windows 上 fnpack 不保留权限位，所以必须 fixmodes；不同 fnpack 版本行为可能变化，要在 1.3.4 上验证。
9. **签名**：fnpack 默认用开发者私钥/证书签名；`--nosign` 只能本地调试，不能上架（fnpack 文档:102-129）。当前环境没有证书，发布前需 lead 提供。
10. **unrar 7.30 未采用**：RARLAB 页面把 7.30 标为 beta 2；`unrarsrc-7.30.2.tar.gz`、`unrarsrc-7.3.0.tar.gz`、`unrarsrc-7.30.tar.gz` 均 404，当前可下载的稳定源码是 `unrarsrc-7.2.7.tar.gz`（=7.23）。若坚持 7.30.2，需要另找源码并重做全套验证。
11. **7-Zip LGPL 源码提供方式**：本 note 建议在 NOTICE 里给 26.06 源码 URL+sha256；如果法务要求“书面 offer”，需 lead 决定是否把源码包一起放发布页。
12. **构建主机没有 Go/fnpack**：本次只实测了引擎构建（Zig），Go 交叉编译、fnpack 打包、fixmodes、签名都没有在本机执行；脚本步骤来自 100zip/FnSmartZIP 的已验证先例。第一次跑通前不要把“构建流程可用”当成已验证。

---

## 11. 来源

### 11.1 Web（访问日期均为 2026-12-08）

- 7-Zip 26.06 release：https://github.com/ip7z/7zip/releases/tag/26.06
  - x64：https://github.com/ip7z/7zip/releases/download/26.06/7z2606-linux-x64.tar.xz
  - arm64：https://github.com/ip7z/7zip/releases/download/26.06/7z2606-linux-arm64.tar.xz
  - source：https://github.com/ip7z/7zip/releases/download/26.06/7z2606-src.tar.xz
- RARLAB 下载页：https://www.rarlab.com/download.htm（稳定 7.23；7.30 beta 2；无 Linux ARM64 包）
- unrar 7.23 源码：https://www.rarlab.com/rar/unrarsrc-7.2.7.tar.gz
- libarchive 3.8.11：https://github.com/libarchive/libarchive/releases/tag/v3.8.11
- fnOS manifest：https://developer.fnnas.com/docs/core-concepts/manifest
- fnOS FAQ（架构）：https://developer.fnnas.com/docs/faq
- fnOS fnpack：https://developer.fnnas.com/docs/cli/fnpack
- fnOS 应用框架：https://developer.fnnas.com/docs/core-concepts/framework
- fnOS update log：https://developer.fnnas.com/docs/update-log
- glibc iconv 实现：https://sourceware.org/glibc/manual/latest/html_node/glibc-iconv-Implementation.html
- Debian glibc 版本：https://security-tracker.debian.org/tracker/source-package/glibc
- 社区（secondary）：https://club.fnnas.com/forum.php?mod=viewthread&action=printable&tid=56241；https://club.fnnas.com/forum.php?mod=viewthread&action=printable&tid=14345

### 11.2 本地仓库/本地资料（2026-12-08）

- `docs/research/2026-12-08-engine-matrix.md`：§1 版本、§6 文件名编码、§7 许可证/编译约束、§8 引擎映射、§9 待测项。
- `docs/research/2026-12-08-100zip-source.md`：100zip 的构建脚本/布局先例。
- `docs/research/2026-12-08-100zip-latest-release.md`：v0.5.29 x64 14,192,123 B / arm64 13,490,735 B。
- `docs/research/2026-12-08-fnsmartzip-source.md`：FnSmartZIP 每 arch 一个 fpk、带 7zzs。
- `.scratch/docs/package-model.md:95`：开放 API 最低 1.2.0401。
- 本地抓取的 fnOS 官方文档（2026-12-08）：`.scratch/tmp/engine-pkg/docs/https_developer_fnnas_com_docs_core_concepts_manifest_index_md.txt`（:15-20、:31-34）、`..._docs_faq_index_md.txt`（:5-15）、`..._docs_cli_fnpack_index_md.txt`（:9-13、:102-129）、`..._docs_core_concepts_framework_index_md.txt`（:5-52）、`..._docs_update_log_index_md.txt`（:31）。
- `.scratch/refs/100zip/scripts/build-fpk.ps1`：:20-23 version、:52-55 staging、:66-68 platform、:95-105 fnpack、:113-127 fixmodes/rename。
- `.scratch/refs/100zip/scripts/fetch-vendor.ps1`：:7-9 路径、:20-24 复制 7zzs/License/History、:27-43 vendor.lock。
- `.scratch/refs/100zip/cmd/main:22,42`：`TRIM_APPDEST` 与 `bin/100zip` 路径。
- `.scratch/refs/FnSmartZIP/scripts/build-fpk.js`：:10-26 staging/平台配置、:36-42 rewriteManifestPlatform、:68-96 权限、:174 fnpack build。
- `.scratch/refs/FnSmartZIP/scripts/audit-fpk.js`：:99-113 manifest/内层路径、:141-142 ELF magic/e_machine。
- `.scratch/tmp/engine-pkg/`（本机实测工作区）：
  - `7z-x64/7zzs`、`7z-arm64/7zzs`、`7z-x64/License.txt`、`7z-x64/readme.txt`
  - `unrarsrc727/unrar/unrar-static-x64`、`unrar-static-arm64`、`license.txt`
  - `build/bsdtar-x64.stripped`、`build/la/config.h`
  - `elfinfo2.py`（ELF 解析脚本）
  - `dl/`（7z/unrar/libarchive/zlib/bzip2/lz4/zstd/xz/zig 归档）

## 12. 维护者裁决（2026-12-08）

| 问题 | 裁决 |
| --- | --- |
| 发布签名 | 不做。手工本地安装用 `fnpack build --nosign`，不申请证书、不上架应用中心；规格不写签名流程。 |
| bsdtar 是否补 liblzma | 不补。`.tar.xz` 按 engine-matrix §8 路由给 7zz。 |
| 引擎二进制入库 | 提交进仓库（x64 约 6.6 MB），升级时换文件并更新 `vendor.lock.json`。 |

其余打包项（版本、体积、静态链接、许可随包、构建脚本）按 §1–§8 执行。
