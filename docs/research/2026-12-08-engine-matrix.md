# 引擎能力矩阵：7zz / unrar / libarchive（票 #7）

> 目标：fnOS（Debian 系，Linux x86_64）解压/压缩应用同时内置 7zz（7-Zip 26.x 命令行）、unrar（RARLAB 官方）、libarchive（bsdtar 或链接库）。
> 本文件只回答「谁行谁不行、默认交给谁、哪里必须实测」，不做产品取舍。
> 日期：2026-12-08。票：#7。作者：eng-matrix。

---

## 0. 结论速览（TL;DR）

- **解压覆盖**：7zz 最宽（含 arj / lzh / cab / iso / xar / rpm / deb / zipx / 001 分卷），RAR 全系（含 RAR5 AES）交给 unrar 或 7zz；libarchive 是唯一能一步解 tar.zst / tar.lz4 且能写 zst / lz4 的引擎。
- **加密**：7z 内容加密与 7z 头加密（-mhe）只有 7zz 行；ZIP AES-256 7zz 与 libarchive 都行（可互操作，实测）；RAR4/RAR5 加密数据 unrar 和 7zz 行，libarchive 不行（实测）。
- **分卷**：.001 只有 7zz 能直接开；.z01 只有 7zz 有识别代码（待实测）；.partN.rar 与 .rar+.r00 unrar 与 7zz 都行；libarchive 的 rar 多卷有代码有测试样本但未实测。
- **文件名编码**：Linux 上 7zz 的 -mcp 完全无效（源码强制 UTF-8，非 UTF-8 原始字节靠 PUA escape 原样落盘）；unrar 的 -sc 只影响注释/列表/日志，不影响解出的文件名；只有 libarchive 的 hdrcharset 真正改变落盘名（实测）。
- **工程**：7zzs 是官方静态版（无 ld-linux，3,759,224 B），7zz 动态版仅需 GLIBC ≤ 2.16；unrar 源码可 -static；libarchive BSD-2 可静态链；Go 用 cgo 静态链 libarchive 理论可行，但需整套静态依赖（待实测）。

---

## 1. 版本与证据等级

| 引擎 | 版本（钉死） | 证据来源 | 本地状态 |
| --- | --- | --- | --- |
| 7-Zip（7zz） | 26.06（源码 d3296e3，2026-11-06） | 源码 + 官方 7z2606-linux-x64.tar.xz（readme.txt / 二进制） | Windows 实测用的是 25.00 x64；26.06 只做源码与 readme 核对 |
| unrar | 7.30.2（debian-calibre-unrar-nonfree 652d5f0，2026-10-27） | 完整 C++ 源码 | 本机无 unrar 二进制，未实测 |
| libarchive | master f647bd6（3.8.x 线） | 源码 + Windows bsdtar 3.8.9 | 实测用 bsdtar 3.8.9（Windows 构建） |

证据标记：【源码】= 已读源码行；【实测】= 本机跑过（Windows，版本如上行）；【文档】= 官方 readme/man；【待测】= 必须上 Linux/fnOS 才能定论。

> 注意：所有「实测」格都跑在 Windows（系统代码页 936、7-Zip 25.00、bsdtar 3.8.9）。Linux 行为只在有源码证据的地方下结论；标【待测】的格子必须在 fnOS 上复核。

---

## 2. 解压矩阵（格式 × 引擎）

图例：✅ 支持；⚠️ 有条件/不完整；❌ 不支持；— 不适用。

| 格式 | 7zz 26.06 | unrar 7.30.2 | libarchive 3.8.x | 默认 | 证据 |
| --- | --- | --- | --- | --- | --- |
| 7z | ✅ | ❌ | ✅（无加密解） | 7zz | 7z i；libarchive archive_read_support_format_all.c:56-78；7z 加密见 §4 |
| zip（store/deflate） | ✅ | ❌ | ✅ | 7zz | 7z i；zip reader 注册同左 |
| zipx：bzip2(12)/LZMA(14)/PPMd(98)/Zstd(93)/XZ(95) | ✅ | ❌ | ✅ | 7zz | libarchive archive_read_support_format_zip.c:3619-3637；7zz 方法表 CPP/7zip/Archive/Zip/ZipHandler.cpp:75-90（含 Deflate64） |
| zipx：Deflate64(9) | ✅ | ❌ | ❌（源码无 method 9 分支） | 7zz | 同上；libarchive 仅 :1662-1668 的 93/95/98 |
| rar（RAR4） | ✅ | ✅ | ✅ | unrar | 7z i；unrar 全部；libarchive rar reader |
| rar5 | ✅ | ✅ | ✅ | unrar | 7z i；Rar5Handler；libarchive rar5 reader |
| tar | ✅ | ❌ | ✅ | 7zz | 7z i；Tar/TarRegister.cpp:14 |
| tar.gz / tgz | ✅（组合：先 gzip 再 tar） | ❌ | ✅（filter+format 一步） | 7zz | 7z i 的 tar+gzip；libarchive filter_all |
| tar.bz2 / tbz | ✅ | ❌ | ✅ | 7zz | 同上 |
| tar.xz / txz | ✅ | ❌ | ✅ | 7zz | 同上 |
| tar.zst | ⚠️ 能开但 25.00 只列出一层 t.tar（header-open-only），解出 tar 后要再解一次 | ❌ | ✅ 一步 | libarchive | 【实测】7z l t.tar.zst 输出 Type=zstd、条目 t.tar；bsdtar 直接列 a.txt |
| gz / bz2 / xz（裸流） | ✅ | ❌ | ✅ | 7zz | 7z i；libarchive filter |
| zst（裸流） | ✅ 解压 | ❌ | ✅ 解压 | 7zz | 7z i 标 K（只读） |
| lz4 | ❌ 无 lz4 处理器 | ❌ | ✅ 需构建时带 liblz4；bsdtar 走外部 lz4 程序 | libarchive | 7z i 无 lz4；readme.txt 格式表无 lz4；libarchive archive_read_support_filter_lz4.c |
| cab | ✅ | ❌ | ✅ | 7zz | 7z i；readme |
| iso | ✅ | ❌ | ✅ | 7zz | 7z i；readme |
| arj | ✅ | ❌ | ❌ 未注册 arj reader | 7zz | 7z i；format_all.c:56-78 无 arj |
| lzh / lha | ✅ | ❌ | ✅ | 7zz | 7z i；format_all.c 有 lha |
| cpio | ✅ | ❌ | ✅ | 7zz | 7z i；format_all.c |
| rpm | ✅ | ❌ | ✅（rpm filter + cpio） | 7zz | 7z i；filter_all 有 rpm |
| deb | ✅（ar 容器） | ❌ | ✅（ar reader） | 7zz | 7z i 的 ar/deb；format_all.c 有 ar |
| xar | ✅ | ❌ | ✅ | 7zz | 7z i；format_all.c |
| 001 分卷（任意 7z/zip 内容） | ✅ 直接开 | ❌ | ❌ 实测 Seek error | 7zz | SplitHandler.cpp:161,327；【实测】bsdtar -tf split.7z.001 报 Seek error |

补充：7zz 的只读格式还包括 APFS/APM/base64/chm/compound(msi)/cramfs/dmg/ELF/ext/FAT/FLV/GPT/HFS/MBR/MachO/mslz/mub/NTFS/nsis/PE/PPMd/qcow/squashfs/udf/vdi/vhd/vhdx/vmdk/wim 等（7z i + readme.txt），这些不是解压产品常见入口，不展开。

---

## 3. 压缩矩阵（能写什么）

| 输出 | 7zz | libarchive | unrar | 备注 |
| --- | --- | --- | --- | --- |
| 7z | ✅ | ✅（copy/deflate/bzip2/lzma1/lzma2/ppmd/zstd） | ❌ | libarchive archive_write_set_format_7zip.c:69-71,:274-316；libarchive 的 7z writer 没有加密选项（:415 只有 compression/compression-level/threads） |
| zip | ✅ | ✅ | ❌ | 7zz Linux 写 zip 一律 UTF-8 名+UTF-8 标志（ZipHandlerOut.cpp:278-310 的 #ifndef _WIN32 分支） |
| tar | ✅ | ✅（pax/ustar/v7/gnutar/shar） | ❌ | Tar/TarRegister.cpp:14；write_set_format_by_name.c:46-78 |
| gz / bz2 / xz | ✅ | ✅ | ❌ | 7z 的 a -tgzip 等只打单流/单文件；tar.gz 要两步 |
| zst | ❌ 26.06 仍不能建 | ✅ | ❌ | ZstdHandler.cpp:5-6 宏被注释；:1124-1129 CreateArcOut=NULL；官方 readme 写 ZSTD 仅解包 |
| lz4 | ❌ | ✅（构建带 liblz4，filter） | ❌ | write_add_filter_by_name.c:39-56 |
| wim | ✅ | ❌ | ❌ | Wim/WimRegister.cpp:12 |
| iso9660 | ❌ | ✅ | ❌ | write_set_format_by_name.c |
| xar | ❌ | ✅ | ❌ | 同上 |
| cpio / ar | ❌ | ✅ | ❌ | 同上 |
| rar / rar5 | ❌ | ❌ | ❌ | 三者都不能写 RAR（unrar 只读，7zz/libarchive 无 RAR 写） |
| 7z AES-256 | ✅（-p + 默认） | ❌（writer 无加密） | ❌ | ZipHandlerOut.cpp:518 的 -mem=AES256 只对 zip；7zHandlerOut.cpp:1019 的 he 只对 7z |
| 7z 头加密 -mhe=on | ✅ | ❌ | ❌ | 7zHandlerOut.cpp:1019；【实测】bsdtar 报 header is encrypted |
| zip AES-256 / AES-128 / 传统 | ✅（AES-256 写；读 128/192/256） | ✅（traditional/AES128/AES256） | ❌ | ZipHandler.cpp:147-149；write_set_format_zip.c:107-111,:466-480；【实测】双向互通 |
| 分卷 -v | ✅（.001 形式，zip 也是 .001） | ❌ | ❌ | 【实测】7z a -tzip -v1k 生成 mv.zip.001；7-Zip 不产 .z01 |

---

## 4. 加密细节（产品最容易踩）

| 场景 | 7zz | unrar | libarchive | 证据 |
| --- | --- | --- | --- | --- |
| 7z 内容加密 | ✅ 读/写 | — | ❌ 只标记加密，解压报 Crypto codec not supported yet (ID: 0x...)，且会留下 0 字节目标文件 | archive_read_support_format_7zip.c:1780；【实测】 |
| 7z 头加密（-mhe=on，等价文件名加密） | ✅ | — | ❌ The archive header is encrypted, but currently not supported | 【实测】bsdtar -tf |
| ZIP AES-256 | ✅ 读/写 | — | ✅ 读/写（需构建带 crypto 后端，否则 stub 返回 CRYPTOR_STUB_FUNCTION） | archive_read_support_format_zip.c:3441-3534；archive_cryptor.c:421-436；【实测】双向 |
| ZIP 传统 ZipCrypto | ✅ | — | ✅ | 【实测】 |
| ZIP 中央目录加密 | ⚠️ 源码有 NoCentralDir 路径，待实测 | — | ❌ Encrypted central directory is unsupported（:3374，注释 not fully implemented） | 【源码】+【待测】 |
| RAR4/RAR5 数据加密 | ✅（RAR5 AES 实测可解） | ✅ | ❌ Reading encrypted data is not currently supported | archive_read_support_format_rar5.c:4541-4545；【实测】bsdtar 报 Illegal byte sequence 并留 0 字节文件 |
| RAR 头加密 | ✅（有密码即走） | ✅ | ❌ 加密头直接 FATAL | 同上 |

工程提醒：libarchive 遇到加密条目先落盘再用错误退出（7z、zip、rar 都观察到 0 字节残留文件），调用方必须按退出码清理。

---

## 5. 分卷：四族逐一看

| 族 | 命名 | 7zz | unrar | libarchive | 备注 |
| --- | --- | --- | --- | --- | --- |
| 7z/zip 的 split | name.7z.001 / name.zip.001 | ✅ 直接开；✅ 可产 | ❌ | ❌ 实测 Seek error | SplitHandler.cpp:161,327；【实测】 |
| zip 多卷 | name.zip + name.z01/z02… | ✅ 有解析（需 .zip 头卷） | ❌ | ❌ 源码无 z01 逻辑（仅一条注释 :790） | ZipIn.cpp:2147 起 CVols::ParseArcName（:2199 拼 z01/Z01）；【待测】用 WinRAR 样本复核 |
| rar 新分卷 | name.part1.rar / part01.rar | ✅（扩展名按 partNN.rar 输出） | ✅ | ⚠️ rar5 有 multivolume 状态机与测试样本，未实测 | Rar5Handler.cpp:1678-1682；unrar pathfn.cpp:466-480；rar5.c:328,:3684 |
| rar 旧分卷 | name.rar + name.r00/r01… | ✅（7z i 列 rar/r00） | ✅ | ⚠️ rar reader 有 multivolume 跳过逻辑，未实测 | unrar pathfn.cpp:486-498；rar.c:1175,1239 |

关键结论：没有引擎能同时直接开这四族。应用层必须做：识别族 → 选引擎 → 若引擎不支持则自己按序拼接（.z01 与 .001 都是简单切片拼接，rar 卷不能拼）。

---

## 6. 文件名编码：三个引擎的真实行为

| 引擎/选项 | 可设值 | 影响解出的文件名？ | Linux 生效？ | 证据 |
| --- | --- | --- | --- | --- |
| 7zz -mcp=NNN | 任意 Windows 代码页 | Windows 构建：是 | 否，完全无效（UTF-8 locale 下）：g_ForceToUTF8 由 locale 初始化置 true（StringConvert.cpp:728-757），MultiByteToUnicodeString2 无条件走 UTF-8 并 return；若 locale 非默认非 UTF-8 则走 mbstowcs（进程 locale），仍然不看 codePage（:272-388） | CPP/Common/StringConvert.cpp:260-271,:394-403,:554-580,:728-757；【实测】Windows -mcp=936/437 有效 |
| 7zz 非 UTF-8 名落盘 | — | 磁盘字节 = 原始字节 | 是（PUA escape） | 非法 UTF-8 字节映射到 U+EF00+ 私有区，回写时还原原字节：Common/UTFConvert.h:92；UTFConvert.cpp:305-307 |
| 7zz 写 zip | — | 写 UTF-8 名 + UTF-8 标志 | 是 | ZipHandlerOut.cpp:278-310（#ifndef _WIN32 分支） |
| unrar -sc | 仅 A/O/U/F 四值（RCH_ANSI/OEM/UNICODE/UTF8），不接受代码页数字 | 否，只作用于注释、文件列表、错误日志、控制台重定向 | 是（但语义与文件名无关） | unrar cmddata.cpp:300 case 'C'（约 :982-1030）；options.hpp:74；SetConsoleRedirectCharset |
| unrar 解出的名字 | — | 由进程 locale 决定 | RAR4 无 Unicode 标志走 ArcCharToWide(ACTW_OEM)（arcread.cpp:379-380），非法字节经 PUA 0xE000+ 往返；RAR5 名字走 UtfToWide（arcread.cpp:915），遇非法 UTF-8 序列会截断丢尾 | unrar strfn.cpp:38-85；unicode.cpp:154-260、:416-489；filefn.cpp:29 等 WideToChar |
| bsdtar --options zip:hdrcharset=CHARSET | 字符集名（GB2312/GB18030/EUC-CN/CP437…） | 是，改变落盘名 | 是（目标 = 当前 locale 字符集；locale=C 时不转换） | archive_read_support_format_zip.c:3816-3830、:1250-1345；archive_string.c:1426-1441、:1835-1853；【实测】hdrcharset=CP437 与 GB18030 得到不同文件名 |
| libarchive 默认 | — | Linux：无转换，原始字节复制；Windows 才可能按 OEM/CP 转 locale | 是（Linux） | archive_string.c:1875-1881（非 Windows 返回 NULL）、:2074-2077（sc==NULL 原样复制）；zip.c:1338-1341、rar.c:1391-1401、tar.c:550-557 |

对产品的含义：不能指望任何一个引擎的选项解决 GBK/Big5/SJIS 名。可靠路线是「引擎按原始字节落盘 → 应用层探测编码 → 重命名」；7zz 在 Linux 的 PUA 往返恰好保证原始字节不丢，unrar 仅 RAR4 同理（RAR5 的非法 UTF-8 名会被截断），libarchive 在 Linux 默认也原样复制字节；显式 `hdrcharset` 只在已知编码且容器/字符集支持时可直接改名，否则同样走后处理。详见 `docs/research/2026-12-08-filename-encoding.md`。

---

## 7. 许可证与编译/分发约束

| 引擎 | 许可证 | 关键条款 | 静态编译 | 体积 / glibc |
| --- | --- | --- | --- | --- |
| 7-Zip | 主体 LGPL-2.1+；CPP/7zip/Compress/Rar* 为 LGPL + unRAR restriction；LZFSE/ZstdDec 为 BSD-3；Xxh64 BSD-2 | 不得用 unRAR 代码重建 RAR 压缩算法；改版 unRAR 源码分发需声明 | ✅ 官方 7zzs 即静态版 | 26.06 官方 tarball：7zz 2,878,024 B（动态，需 GLIBC_2.14–2.16）；7zzs 3,759,224 B（静态，无 ld-linux）；100zip 用的 26.03 7zzs = 3,767,416 B（sha256 eab4c8d7…） |
| unrar | freeware（非开源） | 可用于任何处理 RAR 的软件；不得用于开发 RAR 兼容压缩器；可随软件包分发；改版分发须附原文段落 | ⚠️ makefile 仅 -pthread，加 -static 理论可行，未实测 | 体积待实测；无外部依赖（C++ 标准库 + pthread） |
| libarchive | BSD-2-Clause | 保留版权声明即可，可闭源分发 | ✅ CMake -DBUILD_SHARED_LIBS=OFF 出静态 lib；依赖 zlib/bzip2/lzma/zstd/lz4/libxml2 视启用项 | 体积待实测；Go 用 cgo 静态链需整套静态依赖 + -extldflags=-static（待实测） |

补充：7-Zip 的 RAR 解压代码带 unRAR restriction，但分发 7zz 二进制本身是允许的（LGPL 要求提供源码/许可声明）；100zip 已有把 7zzs 打进 fpk 的先例（vendor.lock.json）。

---

## 8. 默认引擎映射（建议）

| 输入 | 首选 | 回退顺序 | 说明 |
| --- | --- | --- | --- |
| 7z | 7zz | libarchive（仅无加密） | 加密/头加密只有 7zz |
| zip / zipx | 7zz | libarchive | 7zz 覆盖 Deflate64；libarchive 覆盖 93/95/98 |
| rar / rar5 | unrar | 7zz → libarchive（仅无加密） | unrar 是 RAR 参考实现；7zz 更快且能解 AES；libarchive 只做无加密兜底 |
| tar / tar.gz / tgz / tar.bz2 / tar.xz | 7zz | libarchive | 两者都一步到位 |
| tar.zst / tzst | libarchive | 7zz（先解 zst 再解 tar） | 7zz 的 tar.zst 是两层 |
| tar.lz4 | libarchive（带 liblz4） | 内置 lz4 解码 → 7zz 解 tar | 7zz 完全不认 lz4 |
| gz / bz2 / xz / zst 裸流 | 7zz | libarchive | 7zz 解压快 |
| cab / iso / arj / lzh / cpio / rpm / deb / xar | 7zz | libarchive（arj 无回退） | arj 只有 7zz |
| .001 | 7zz | 应用拼接 | 只有 7zz 能直接开 |
| .z01（+ .zip） | 7zz | 应用拼接 .zip+.z01… | libarchive 无 z01 逻辑 |
| .partN.rar / .r00 | unrar | 7zz → libarchive | 两者源码都支持自动换卷 |
| 写 7z | 7zz | libarchive（无加密） | 只有 7zz 能写加密 7z |
| 写 zip | 7zz | libarchive | 两者都能写 AES zip |
| 写 tar.* | libarchive | 7zz（tar/gz/bz2/xz） | zst/lz4 只有 libarchive |

---

## 9. 必须实测才能定的格子（按风险排序）

1. .z01 家族：用 WinRAR 生成的 zip 多卷，分别在 7zz（Linux）与 bsdtar 上开；7zz 的 CVols 只在源码里见过，没跑过。
2. libarchive 的 rar 多卷：libarchive/test 里有 test_rar_multivolume_* 与 rar5 multiarchive 样本；需确认 bsdtar 打开 part1 时能否自动找 part2（代码里靠 open_filenames 回调，CLI 行为未知）。
3. 7zz 的 tar.zst 是否两步：25.00 Windows 列目录只显示 t.tar；26.06 Linux 要复核 7zz x a.tar.zst 是否直接出成员。
4. zipx Deflate64：libarchive 源码无 method 9 分支，预期失败；7zz 应成功，各造一个样本验证。
5. ZIP 加密中央目录：7zz 源码有 NoCentralDir 路径，实际行为未测。
6. unrar 静态编译与体积：Linux 上 makefile 加 -static 是否通过、二进制多大、是否依赖 libstdc++。
7. Go + cgo 静态链 libarchive：archive_static.a + 静态 zlib/bz2/lzma/zstd/lz4，最后 -extldflags "-static" 是否成功；失败则退回「随包带 bsdtar 子进程」。
8. fnOS 默认 locale：LANG 是 C.UTF-8 还是 zh_CN.UTF-8，直接决定 unrar 落盘名与 libarchive 默认转换；必须在设备上跑。
9. libarchive 构建是否带 liblz4 / crypto：发行版默认可能没有；必须自建并显式打开（否则 AES zip 与 lz4 直接不可用）。
10. 7-Zip 26.06 Linux 的 7zz i 输出：本机只有 25.00 Windows 的格式表，26.x 新增/变更需在 fnOS 上跑一次固化成能力探测基线。

---

## 10. 引用来源

**本地源码树**（前缀 .scratch/work/，未修改）
- src/ip7z-7zip-d3296e3（7-Zip 26.06）：CPP/7zip/Archive/ZstdHandler.cpp:5-6,:1124-1129；CPP/7zip/Common/RegisterArc.h:68-70；CPP/Common/StringConvert.cpp:260-271,:394-403；CPP/Common/UTFConvert.h:92、UTFConvert.cpp:305-307；CPP/7zip/Archive/Zip/ZipHandler.cpp:75-90,147-149；ZipHandlerOut.cpp:278-310,:499-569；ZipIn.cpp:2147-2215,:2199；ZipItem.cpp:405-461；Rar5Handler.cpp:1678-1682；Rar/RarHeader.h:39；SplitHandler.cpp:161,327；Bz2Handler.cpp:474、GzHandler.cpp:1190、XzHandler.cpp:1445、Wim/WimRegister.cpp:12、Tar/TarRegister.cpp:14、7z/7zRegister.cpp:14；DOC/License.txt:10,136-146；DOC/unRarLicense.txt:8-19。
- src/libarchive-libarchive-f647bd6：libarchive/archive_read_support_format_all.c:56-78；archive_write_set_format_by_name.c:46-78；archive_write_add_filter_by_name.c:39-56；archive_read_support_format_zip.c:790,:1250-1345,:1662-1668,:3374,:3441-3534,:3619-3637,:3816-3830；archive_read_support_format_7zip.c:1780；archive_read_support_format_rar5.c:328,:4541-4545,:3684；archive_string.c:1426-1441,:1582,:1700,:1835-1853；archive_cryptor.c:421-436；archive_write_set_format_7zip.c:69-71,:274-316,:415；archive_write_set_format_zip.c:107-111,:466-480；libarchive/test/test_read_format_rar5_stored.rar.uu（实测可解）；COPYING:46-60。
- src/debian-calibre-unrar-nonfree-652d5f0（unrar 7.30.2）：cmddata.cpp:230,:300,:982-1030；options.hpp:74；arcread.cpp:370-380,:915；strfn.cpp:38-85；unicode.cpp:2,:154-260；filefn.cpp:29,168,204；pathfn.cpp:447,:466-480,:486-498；rar.cpp:48-53；makefile:8-20,52；license.txt:10-19。

**官方二进制/文档**
- 7-Zip 26.06 Linux x64 tarball：gh api repos/ip7z/7zip/releases/latest → 7z2606-linux-x64.tar.xz（1,575,552 B），内含 readme.txt（7zz 动态/7zzs 静态、支持格式表）、7zz（2,878,024 B）、7zzs（3,759,224 B）。
- 7-Zip 源码版本：C/7zVersion.h:4 MY_VERSION_NUMBERS "26.06"（2026-11-06）。

**同仓库既有笔记**
- docs/research/2026-12-08-100zip-source.md:94（引擎探测顺序）、:461（vendor.lock.json：26.03 7zzs 3,767,416 B）、:162-208（分卷命名族）。

**本机实测环境**：Windows 10/11 x64；7-Zip 25.00（2025-07-05）；bsdtar 3.8.9（libarchive 3.8.9）；Python 3.13.1；系统代码页 936。工作目录 .scratch/work/emp（gbk.zip、laes.zip、split.7z.001、t.tar.zst、rar5 样本等）。
