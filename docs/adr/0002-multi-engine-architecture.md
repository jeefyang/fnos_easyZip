# ADR 0002：三引擎并行（7zz + unrar + libarchive），按格式固定回退顺序

## Status

已接受（2026-12-08，#7 决议）。

## Context

没有单一引擎能覆盖目标格式集合。实测矩阵（engine §2、§3）给出的边界：

- 7zz 覆盖最宽：arj、lzh、cab、iso、xar、rpm、deb、`.001` 分卷都只有它能开；7z 的内容加密与 `-mhe` 只有它能写；`-v` 分卷也只有它能产。
- libarchive 独占两项关键能力：一步解 `tar.zst` 与 `tar.lz4`（7zz 对 `tar.zst` 只能剥一层，需再解一次，engine §2）；写 zst、lz4、iso、xar、cpio、ar 也只有它。
- unrar 在 RAR 上更稳：缺卷与 CRC 的退出码语义清楚（缺卷 1 或 6、CRC 错 3，delete §2），7zz 对 RAR 的支持依赖其内置的 unRAR 代码。
- 三方都不写 rar；libarchive 遇加密条目会先落 0 字节文件再报错（engine §4），调用方必须按退出码清理。
- 编码上，RAR5 若走 unrar，非法 UTF-8 名字会被截断（unrar 的 UtfToWide），走 7zz 则靠私用区往返保住原始字节（encoding §6.1）。

因此「谁能解就交给谁」不够，需要一张固定的映射表，避免同一格式在不同任务里落到不同引擎、产生不可复现的行为差异。

## Decision

1. 三个引擎全部内置：7zz 与 unrar 用静态二进制、libarchive 用静态 bsdtar 子进程（体积、来源与构建见 SPEC §4.2）；Go 侧 `CGO_ENABLED=0`。
2. 按格式固定主引擎与回退顺序（engine §8）：
   - 7z → 7zz；回退 libarchive，仅在**无加密**时可用。
   - zip / zipx → 7zz → libarchive。
   - rar / rar5 → **加密时 7zz（保 stdin 密码）**，**非加密时 unrar** → 7zz → libarchive（无加密）。
   - tar 家族与裸流 → 7zz → libarchive；`tar.zst`、tzst → libarchive → 7zz 两层；`tar.lz4` → 仅 libarchive。
   - cab / iso / arj / lzh / cpio / rpm / deb / xar → 7zz → libarchive。
   - `.001` 与 `.z01` 分卷家族 → 7zz。
   - `.partN.rar` / `.r00` → unrar。
3. 三条硬约束（#7、#13）：
   - 加密包**不得**交给 libarchive（会先落 0 字节再报错，engine §4）（#14⑯）。
   - RAR5 优先 7zz 解，以保住非法字节文件名（#13）。
   - 7z 与 RAR5 **不传** `-mcp`，传了会整次打开失败（#13）（engine §6）。
4. 压缩侧：7z（含 AES-256 与 `-mhe`）、zip（AES-128/256）、分卷 `-v` 用 7zz；zst、lz4、iso、xar、cpio、ar 用 libarchive；rar 不写。
5. 引擎选择是**确定性函数**（格式 + 是否加密 + 是否分卷 → 引擎），不做运行时猜测或「哪个先返回算哪个」。
6. 每次调用后按退出码收敛，不信任遗留文件：7z 退出 0/1/2/7/8/255（delete §1.1）；unrar 0/1/2/3/6/11（delete §2.1）；libarchive 需按退出码清理 0 字节残留（engine §4）。

## Consequences

- 正面：每种格式的行为可复现，测试用例可枚举。
- 正面：RAR 与分卷这两个最容易出错的面各自落到最擅长的引擎。
- 负面：三份二进制的体积与许可合规压力（7-Zip 主体 LGPL-2.1+，Rar 部分带 unRAR restriction；unrar 是 freeware 非开源；libarchive BSD-2，engine §7），详见 TODO(#9)。
- 负面：cgo 静态链接、glibc 基线、fnOS locale 都会成为打包风险（engine §7、§9）。
- 风险：`.z01` 家族能否由 7zz 直开、libarchive 的 rar 多卷行为等十项待真机复核（engine §9），若结论翻转需改映射表而非改架构。

## Alternatives

- **只带 7zz**：省两个二进制，但 `tar.lz4`、写 zst/lz4 无法支持，且 RAR5 编码退化。否决。
- **只带 libarchive**：7z 内容加密、`-mhe`、分卷、arj 全丢。否决。
- **运行时探测（哪个先成功用哪个）**：行为不可复现，错误归因也会漂移。否决。
- **按需下载引擎**：与离线 NAS 场景冲突，且引入校验与版本漂移。否决。

## 修订（2026-12-09，T10 #35）

按 SPEC §5.1、§7.1、§7.3 收口，以下内容覆盖上文 Decision 2 与 4：

- 压缩侧 zst、lz4、br 与 tar.lz4、tar.br 改由 Go 原生库写（SPEC §7.1、§7.3），不再交给 libarchive；随包 libarchive 是否编入 lz4/brotli 不再是这些格式的能力前提。
- 首版不提供 `-mhe`（SPEC §7.1），只写内容加密；加密 7z 仍由 7zz 写 AES-256。
- 解压侧新增 Go 原生读取：lz4/tar.lz4 列在 libarchive 之前，zst 列在 7zz 之后，br/tar.br 只有 Go 原生。其余格式的固定顺序不变。
- 确定性不变：引擎选择仍是「格式 + 是否加密 + 是否分卷」的确定性函数；新增的只是 SPEC §5.1 表内写明的顺序，不引入运行时探测。
