# 随包第三方组件

本应用随包分发以下解压引擎与静态依赖。版本、来源与 sha256 以 `vendor.lock.json` 为准。

## 7-Zip 26.06（7zzs）

- 来源：https://github.com/ip7z/7zip/releases/tag/26.06
- 二进制：`vendor/7zip/linux-x64/7zzs`
- sha256：`0b58a64e71ebdf53751cd954cad1cc552c6a11ef51336bee6acafbdc54c28c1f`
- 许可：GNU LGPL-2.1+（部分代码带 unRAR restriction，另有 BSD-3/BSD-2 片段），全文见同目录 `License.txt`。
- 未修改源码；对应源码包：https://github.com/ip7z/7zip/releases/download/26.06/7z2606-src.tar.xz（sha256 `a4e374c8f864f51df48c2cfd0e1413ec3b2ea030deae852d6a655402ebb61ac4`）。

## unrar 7.23

- 来源：https://www.rarlab.com/rar/unrarsrc-7.2.7.tar.gz
- 二进制：`vendor/unrar/linux-x64/unrar`，由源码以 Zig `x86_64-linux-musl` 静态编译，未修改源码。
- sha256：`50d969d023b5d7a7bbbd1e4887cdd451ad71418f314c46f2cdfbb19263ec3b1a`
- 许可：freeware，全文见同目录 `license.txt`。

## libarchive 3.8.11（bsdtar）

- 来源：https://github.com/libarchive/libarchive/releases/download/v3.8.11/libarchive-3.8.11.tar.xz
- 二进制：`vendor/libarchive/linux-x64/bsdtar`，静态链接 zlib 1.3.1、bzip2 1.0.8、lz4 1.10.0、zstd 1.5.7；不含 xz/lzma。
- sha256：`007855f7198817182f63738cb6c391a0157723ab7af9a8dff2d99460ee67cc94`
- 许可：BSD-2-Clause，全文见同目录 `COPYING`。

## 应用许可

- easyzip 以 100zip v0.5.20（MIT）为代码底座，许可全文见 `licenses/100zip-LICENSE`。
- 100zip v0.5.23 起为 Proprietary；本项目只使用 v0.5.20 的 MIT 代码。

## 静态依赖与运行库

- zlib 1.3.1、bzip2 1.0.8、lz4 1.10.0、zstd 1.5.7：许可全文见 `licenses/`。
- musl libc（Zig 工具链自带）：`licenses/musl-COPYRIGHT`。
- Go 运行库（BSD-3-Clause）：`licenses/GO-LICENSE`。
