# 删源语义核查：7-Zip / UnRAR / bsdtar 的退出码与 fnOS 的删除能力

> 用途：为 easyzip「校验删源」规格提供一手事实，回答「什么时候可以删源、删源前能信任哪些信号」。
> 来源只取一手：引擎官方源码、官方帮助、官方 man、官方文档包；不引二手博客。
> 实测环境：Windows，7-Zip 25.00 (x64) 2025-07-05（本机 C:\Program Files\7-Zip\7z.exe）。
> 本机没有 unrar、没有 bsdtar 二进制，这两者只做源码/文档核查，不编造实测结论。
> 7-Zip 源码取 ip7z/7zip main 分支（2026-12-08 抓取）；UnRAR 源码 7.1.6 + 官方 rar.txt（RAR 7.30 beta2 包）。
> 实验数据：.scratch/tmp/mz（分卷/截断）、.scratch/tmp/z01 + mkz01.py（手工构造 PKZIP 跨盘 zip）、.scratch/tmp/zt（跨盘解压结果）。

---

## 0. 结论先行

| 问题 | 结论 | 依据 |
| --- | --- | --- |
| 7z x 会「退出 0 但少解文件」吗 | 错误路径不会；0 且少文件的唯一情形是覆盖策略主动跳过（-aos），属正常跳过 | Main.cpp:1479,1554；ExtractCallbackConsole.cpp:911-929；实测 exit 0 / Files: 0 |
| 7z x 会退出 1 吗 | 不会。1 只在压缩/更新路径产生 | Main.cpp:443-523 的 WarningsCheck 仅在 IsFromUpdateGroup 分支被调用（1615、1642 行） |
| 包尾有多余数据算失败吗 | 不算。打 WARNINGS、退出 0、文件全部解出 | 实测（§1.4） |
| 缺卷必然非 0 吗 | 是：7z 格式缺中间/末卷 2，zip .001 分卷 2，PKZIP .z01 跨盘 2，连文件都找不到 7 | 实测（§1.4） |
| 缺卷能被识别出来吗 | 只有 PKZIP 跨盘 zip 打印 `Missing volume : <名>`；7z 格式与 zip .001 分卷的文案与「真损坏」相同 | 实测 + 100zip 源码笔记 §2.4 |
| 失败会留残缺文件吗 | 会，且随格式不同：7z 格式 0 个；zip 分卷半截文件；跨盘 zip 0 字节占位或半截 | 实测（§1.5） |
| UnRAR 缺卷 | 退出 1（下一卷缺失）/ 6（不是从首卷开始）；CRC 错退出 3，默认删掉坏文件 | extract.cpp:332-367、errhnd.hpp:4-21、rar.txt:1332-1336 |
| bsdtar | 官方只承诺 0 成功 / >0 失败；源码只赋 0 和 1 | bsdtar.1 EXIT STATUS；bsdtar.c:1037-1040 |
| fnOS 有回收站/删除 API 吗 | 无公开文档、无 API；应用删除只能自己做 `os.Remove`，权限查 `deletable` | .scratch/open-api.md、.scratch/docs/** 全文 0 命中 |
| 7z/unrar 自带「解压后删源」吗 | 没有。7z 的 `-sdel` 是压缩侧；unrar 无此参数 | 7z -h 开关表、rar.txt |

---

## 1. 7-Zip（7z / 7zz）

### 1.1 退出码表（源码 + 官方帮助）

源码 CPP/7zip/UI/Common/ExitCode.h:10-21（https://raw.githubusercontent.com/ip7z/7zip/main/CPP/7zip/UI/Common/ExitCode.h）：

```cpp
kSuccess     = 0,   // Successful operation
kWarning     = 1,   // Non fatal error(s) occurred
kFatalError  = 2,   // A fatal error occurred
// kCRCError      = 3,  // A CRC error occurred when unpacking
// kLockedArchive = 4,  // Attempt to modify an archive previously locked
// kWriteError    = 5,  // Write to disk error
// kOpenError     = 6,  // Open file error
kUserError   = 7,   // Command line option error
kMemoryError = 8,   // Not enough memory for operation
// kCreateFileError = 9, // Create file error
kUserBreak   = 255  // User stopped the process
```

官方帮助（7-Zip 25.00 随附的 `C:\Program Files\7-Zip\7-zip.chm`，解包后 cmdline/exit_codes.htm）：

| 码 | 官方帮助原文 | 解压 x 是否可能出现 |
| --- | --- | --- |
| 0 | No error | 会（成功） |
| 1 | Warning (Non fatal error(s)). For example, one or more files were locked by some other application, so they were not compressed | **不会**，见 §1.2 |
| 2 | Fatal error | 会（任何文件级错误） |
| 7 | Command line error | 会（如目标卷名不存在：Cannot find archive） |
| 8 | Not enough memory for operation | 会 |
| 255 | User stopped the process | 会（用户中断/读取端关闭，见 100zip 笔记 §2.4） |

旧码 3/4/5/6/9（CRC / 锁定 / 写 / 开 / 建文件）在源码里已被注释，不再单独出现，统一并入 2。

### 1.2 退出码 1 的真实来源：只在压缩/更新路径

- `WarningsCheck()` 定义在 CPP/7zip/UI/Console/Main.cpp:443-523，Main.cpp 里只有两处调用：1615、1642 行，两处都在 `options.Command.IsFromUpdateGroup()` 分支内。
- 解压分支（Main.cpp:1294 起）只按三个计数器算码：`NumCantOpenArcs`、`NumArcsWithError`、`NumOpenArcErrors` 非 0 → `retCode = kFatalError`（Main.cpp:1479、1554）。
- 归档级警告只打印不改码：Main.cpp:1456-1457 打 `Archives with Warnings:` / `Warnings:`，仍返回上一段的 retCode。
- 实测佐证：zip 尾部追加 26 字节垃圾，stderr 出 `WARNINGS: There are data after the end of archive`，stdout `Archives with Warnings: 1`，退出码 **0**，3 个文件全部解出。

结论：**7z x 只会给出 0 或错误码（2 文件级错误、7 命令层、8 内存、255 中断）；1 在解压里拿不到。** 官方帮助里 1 的例子本身就是压缩场景（文件被占用所以「没有被压缩」）。

### 1.3 文件级错误如何升格为 2

- CPP/7zip/UI/Console/ExtractCallbackConsole.cpp:404-405、480-481：`MessageError` 里 `NumFileErrors++`。
- 同文件 911-929：`ExtractResult` 里即使 `result == S_OK`，只要 `NumFileErrors_in_Current != 0` 就 `NumArcsWithError++` 并打印 `Sub items Errors: N`。
- 同文件 936-938：`E_ABORT`、`ERROR_DISK_FULL` 直接返回，不额外计数（磁盘满另走 2）。

所以「每个文件级别的失败都会把整次解压变成退出 2」，不存在「报错了但退出 0」的错误路径。退出 0 却文件不全只可能是**策略性跳过**：

- 实测 `7z x -aos`（同名文件已存在时跳过）：退出码 0、`Files: 0`。
- 这条对删源是陷阱：应用若用 -aos 且目标已存在，解压等于空转，此时删源会毁掉唯一副本。

### 1.4 实测矩阵（7-Zip 25.00，日志在 .scratch/tmp/mz/*.log、.scratch/tmp/zt/*.log）

| 场景 | 退出码 | 关键输出 | 落盘结果 |
| --- | --- | --- | --- |
| 正常 zip | 0 | Everything is Ok | 3/3 文件 |
| zip 尾部 +26 字节垃圾 | 0 | WARNINGS: There are data after the end of archive | 3/3 文件 |
| 目标已存在 + `-aos` | 0 | Files: 0 | 0 文件（策略跳过） |
| 目标文件只读（attrib +R）+ `-aoa` | 0 | Files: 3 | 3 文件（先删后建，只读属性被清） |
| 目标文件被独占锁定 | 2 | ERROR: Cannot delete output file : …；Sub items Errors: 1 | 其余文件照常解出（200019 B、19 B 都在） |
| 7z 分卷缺中间卷 .002 | 2 | Cannot open the file as [7z] archive；Unexpected end of archive；Files: 0 | 0 文件 |
| 7z 分卷缺末卷 .003 | 2 | 同上 | 0 文件 |
| zip 分卷（.zip.001…）缺中间卷 | 2 | Unexpected end of archive；CRC Failed : src\big1.bin；Sub items Errors: 1 | 1 个半截文件 204724 B（原 300000 B） |
| zip 分卷缺末卷 | 2 | 同上 | 同上（半截） |
| PKZIP 跨盘 zip 缺 .z01 | 2 | `ERROR = Missing volume : seta.z01`；Open Errors: 1 | 2 个 0 字节占位文件 |
| PKZIP 跨盘 zip 缺 .zip | 2 | Unexpected end of archive；`ERROR = Missing volume : seta.zip`；Open Errors: 2 | a.txt 12 B 完整；b.bin 1200 B（仅首盘那段） |
| 单文件 7z 截断到 60% | 2 | Cannot open the file as [7z] archive；Unexpected end of archive | 0 文件 |
| 指向不存在的卷名 | 7 | Command Line Error: Cannot find archive | 无（未进入解压） |

说明：跨盘 zip 是手工构造的（mkz01.py：单盘 zip 手工切两片，写入 EOCD 的 ThisDisk/CdDisk=1、NumDisks=2，续盘以 `PK\x07\x08` 跨盘标记开头），7-Zip 能识别（输出 `Multivolume = +`、`Volumes = 2`、`Volume Index = 1`）。构造体本身的 CRC 不可靠，这里只用它观察「缺卷时的行为与文案」，不用它判断完整性。

### 1.5 缺卷与残留：两条规律

1. **7z 格式把索引放在包尾**：缺任意一卷，连文件列表都读不出来 → `Open ERROR: Cannot open the file as [7z] archive` + `Unexpected end of archive`，`Files: 0`，目标目录**一个文件都不写**。
2. **zip 是边读边写**：缺卷时已经解出的条目留在盘上，正在写的条目留下半截（实测 204724/300000 B）；若数据在中央目录之后才取（跨盘 zip），7-Zip 会先按中央目录建出**0 字节占位文件**再失败。

与 100zip 笔记 §2.4 一致：7z 格式缺卷与真实损坏的 stderr 文案完全相同，**只有 PKZIP 跨盘 zip 的 `Missing volume :` 可区分**。zip .001 分卷缺卷则表现为 `Unexpected end of archive` + `CRC Failed`，同样不可区分。

### 1.6 引擎是否自带「解压后删源」

`7z -h` 的命令表只有 a / b / d / e / h / i / l / rn / t / u / x；`d` 是「Delete files from archive」（删归档**内**的条目），不是删包。开关表里唯一的删文件开关是 `-sdel : delete files after compression`，属压缩侧。**解压侧没有任何删源参数。**

---

## 2. UnRAR

### 2.1 退出码表

官方 rar.txt（https://www.rarlab.com/rar/rarlinux-x64-730b2.tar.gz 内的 rar/rar.txt:2715-2735）：

| 码 | 含义 | 码 | 含义 |
| --- | --- | --- | --- |
| 0 | Successful operation | 8 | Not enough memory |
| 1 | Non fatal error(s) occurred | 9 | File create error |
| 2 | A fatal error occurred | 10 | No files matching the specified mask and options |
| 3 | Invalid checksum. Data is damaged | 11 | Wrong password |
| 4 | Attempt to modify an archive locked by k command | 12 | Read error |
| 5 | Write error | 13 | Bad archive |
| 6 | File open error | 14 | File delete error |
| 7 | Wrong command line option | 15 | User defined limit exceeded |
| 255 | User stopped the process | | |

源码 unrarsrc-7.1.6（.scratch/tmp/unrar/unrar/）：errhnd.hpp:4-21 的 `RAR_EXIT` 枚举与上表一致（7.1.6 没有 14/15），rar.cpp:112 `return ErrHandler.GetErrorCode();` —— 枚举值就是进程退出码。

### 2.2 缺卷：退出 1（下一卷）/ 6（不是首卷）

- extract.cpp:332-337、361-367：`MergeArchive()` 失败（下一卷打不开）→ `SetErrorCode(RARX_WARNING)` 并 `return false`，**停止解压，已解出的文件保留**。
- extract.cpp:1183-1184：`DataIO.NextVolumeMissing` 时同样 `return false`。
- 文案：loclang.hpp:166 `MAbsNextVol = "\nCannot find volume %s"`，由 uiconsole.cpp:280、393 打出。
- 首卷缺失、或从中间卷开始时：extract.cpp:550-561 `uiMsg(UIERROR_NEEDPREVVOL)`，`SetErrorCode(RARX_OPEN)` → 退出 **6**。
- rar.txt:2524-2537：解压/测试只能用第一卷名；可移动盘提示 `Insert disk with <next volume name>`，下一卷不存在且在非可移动盘上时中止并报 `Cannot find <volume name>`。

### 2.3 CRC 错：退出 3，且默认删掉坏文件

- extract.cpp:1072：校验失败 → `SetErrorCode(RARX_CRC)`（=3）。
- extract.cpp:895：`CurFile.SetAllowDelete(!Cmd->KeepBroken);` —— 默认**删除**校验失败的文件。
- rar.txt:1332-1336 `-kb`：`Keep broken extracted files. RAR, by default, deletes files with checksum errors after extraction.`

### 2.4 码的优先级（errhnd.cpp:249-273）

- `WARNING` / `USERBREAK` 只在当前为 SUCCESS 时才写入 → 先成功、后缺卷，得到 1。
- `CRC` 覆盖除 `BADPWD` 以外的一切 → 已经出过 3 就不会被后面的 1 冲掉。
- `FATAL` 只覆盖 SUCCESS / WARNING → 3 再遇致命错误仍是 3。

对本规格的含义：UnRAR 的 0 是严格成功；1 表示「不致命但有问题」（最常见就是缺卷），不能当成功；3 表示数据损坏。

---

## 3. bsdtar / libarchive

- 官方 man 源 tar/bsdtar.1 的 EXIT STATUS 只有一行 `.Ex -std`，渲染为 `The bsdtar utility exits 0 on success, and >0 if an error occurs.` —— **只承诺 0 与大 0，不区分 1 与 2**。
- 源码里实际只有 0 和 1：tar/bsdtar.c:1037-1040 结束时 `if (bsdtar->return_value != 0) lafe_warnc(0, "Error exit delayed from previous errors"); return (bsdtar->return_value);`；赋值点 tar/util.c:513 与 tar/read.c:79,98,254,265,336,380,394 都是 `= 1`。
- 本机无 bsdtar 二进制，未做实测；上结论仅来自官方文档与源码。
- 推论（写进规格时要保守）：用 libarchive 时**不要**按「1 = 警告」去分支，只能按「0 / 非 0」判断，细节必须自己从归档回调里统计。

---

## 4. fnOS：回收站与删除能力

### 4.1 系统回收站：无公开文档

在 .scratch/docs/**、.scratch/open-api.md、.scratch/all-docs.md 全文检索 `回收站`、`recycle`、`trash`：**0 命中**。官方开发者文档没有描述文件管理器回收站，也没有给第三方应用任何「移入回收站」的接口。结论写作 **「无公开文档」**，不推测内部实现。

### 4.2 开放 API 里没有删除文件/回收站方法

官方快照 .scratch/open-api.md（2026-12-06，标称系统 1.2.0401 / 宿主 1.34.0 起）列出的全部后端方法（固定走 Unix Socket `/var/run/trim_open_gateway_apiscope.socket`，Bearer 取 `TRIM_API_TOKEN`，open-api.md:36-52）：

| req | 作用 | 是否删文件 |
| --- | --- | --- |
| trim.system.getPlatformConfig（:156） | 读平台配置 | 否 |
| trim.file.getSharedAccessibleFolders（:198） | 列管理员应用共享授权目录 | 否 |
| trim.file.delSharedAccessibleFolder（:216） | **撤销**共享授权目录 | 否（删授权，不删文件） |
| trim.file.getUserAccessibleFolders（:271） | 列当前用户个人授权目录 | 否 |
| trim.file.delUserAccessibleFolder（:283） | **撤销**个人授权目录 | 否（删授权，不删文件） |
| trim.file.checkUserACL（:300） | 查 readable / writable / deletable | 否（只查） |
| trim.file.convertPath（:342） | 内部路径转语义路径 | 否 |

前端 JS SDK（`@trimjs/web-app`，open-api.md:9-18）的能力清单是「文件/目录选择与授权、打开文件、文件详情、文件管理器、应用设置、外部 URL、读取平台配置、标题/离开提示/关闭页面、主题与语言」——**没有删除、没有回收站**。

### 4.3 应用删 /vol1 下用户文件的权限来源

| 层次 | 事实 | 来源 |
| --- | --- | --- |
| L1 进程身份 | 默认 `run-as=package`（非 root）；`TRIM_RUN_UID` / `TRIM_RUN_GID` 给出实际运行身份；禁止 `chmod 777`、禁止长期 root 服务 | fnos-skill.md:53、:188；package-model.md:173-182、:133-135 |
| L2 路径授权 | 用户经选择器/回调授权（`trim.file.userAccess`，前端 `pickUserFile` / `authorizeUserFile`），授权结果直接来自选择器，不在目录查询接口里；另有 `TRIM_DATA_ACCESSIBLE_PATHS`（`:` 分隔） | fnos-skill.md:304-308；package-model.md:142 |
| L3 文件 ACL | 每次返回列表/预览/下载/写入/**删除**前都调 `trim.file.checkUserACL`；删除要求 `deletable=true`；路径不存在或不可检查一律 false | fnos-skill.md:310-318；open-api.md:292-332 |

POSIX 位层面：官方文档只说明应用以包用户身份运行、受 ACL 约束，**没有公开 /vol1 上的 mode 位如何映射**，属「无公开文档」，规格里不要假设组位/other 位可用。实际等价规则是：进程身份（L1）× 用户授权（L2）× 单文件 ACL 判定（L3），三层都过才可删。

对照：100zip 在 manifest 里声明了 `trim.file.userAcl`，但源码 0 次调用 checkUserACL（见 2026-12-08-auth-model.md §5.1），是反面样本。

---

## 5. 引擎没有「解压后删源」，这是应用层职责

- 7-Zip：命令表无此项；`-sdel` 明确是 `delete files after compression`（压缩侧）。
- UnRAR：rar.txt 的全部开关里没有「解压后删包」；`-kb` 只影响坏文件是否保留。
- 含义：删源必须应用自己实现，且必须等解压进程退出后再删（不能在解压还在读卷时删）。判据只能用引擎退出码 + 文件系统事实，引擎不会给出「已完整解出」以外的额外凭据。

---

## 6. 对本规格的直接影响

1. **判据收紧到「退出码 0 且非策略跳过」**：删源只能在 `exit == 0` 时发生，并且解压调用必须显式指定覆盖模式（如 `-aoa`）；若用 `-aos`/`-aou`，`exit 0 + Files: 0` 表示什么也没写，此时删源会删掉唯一副本。建议规格直接禁止在删源流程里使用跳过类覆盖策略，或额外要求「目标目录新增文件数 > 0」。
2. **非 0 一律不删源，且不要承诺「缺卷特判」**：除 PKZIP 跨盘 zip 的 `Missing volume :` 外，7z 格式与 zip .001 分卷的缺卷文案与真实损坏无法区分（§1.5）。UI 文案应统一为「解压失败，源文件已保留」，不要承诺「检测到缺卷」。
3. **失败残留要定义清理**：zip 类失败会在目标目录留下半截文件（实测 204724 B）和 0 字节占位文件。规格应写明失败/中断时只清理本次任务自己创建的输出（与 FnSmartZIP 的做法一致），不得删源、不得清理用户既有文件。
4. **多卷删源必须按卷族处理**：删源不能只删被选中的那个文件（100zip 的做法）。至少要覆盖 .7z.001… / .zip.001… / .z01+.zip / .part1.rar+.r00 / 旧式 .rar+.r00 这几种命名族，或明确只删首卷并在确认文案里写清「其它卷不会被删除」。
5. **删除前必须查 `deletable`，且明示不可撤销**：fnOS 无回收站 API（§4.1），删除不可恢复；每个卷文件都要单独 `checkUserACL`（deletable=true）后才可删，不能只查首卷。规格应要求二次确认弹窗写明「不经过回收站，无法恢复」。

---

## 参考来源

- 7-Zip 源码：https://raw.githubusercontent.com/ip7z/7zip/main/CPP/7zip/UI/Common/ExitCode.h 、 .../CPP/7zip/UI/Console/Main.cpp 、 .../CPP/7zip/UI/Console/ExtractCallbackConsole.cpp 、 .../CPP/7zip/Archive/Zip/ZipIn.cpp（2026-12-08 抓取）
- 7-Zip 官方帮助：7-zip.chm（随 7-Zip 25.00 分发）→ cmdline/exit_codes.htm，本地解包在 .scratch/tmp/chm/cmdline/exit_codes.htm
- UnRAR 官方文档：https://www.rarlab.com/rar/rarlinux-x64-730b2.tar.gz → rar/rar.txt
- UnRAR 官方源码：https://www.rarlab.com/rar/unrarsrc-7.1.6.tar.gz → errhnd.hpp、errhnd.cpp、extract.cpp、uiconsole.cpp、loclang.hpp
- libarchive：https://raw.githubusercontent.com/libarchive/libarchive/master/tar/bsdtar.1 、 .../tar/bsdtar.c 、 .../tar/util.c 、 .../tar/read.c
- fnOS 官方文档快照：developer.fnnas.com（本地镜像 .scratch/docs/fnos-skill.md、.scratch/docs/package-model.md、.scratch/all-docs.md）与 .scratch/open-api.md（2026-12-06）
- 同仓笔记：docs/research/2026-12-08-100zip-source.md §2.4/§7.2、docs/research/2026-12-08-auth-model.md §5.1、docs/research/2026-12-08-fnsmartzip-source.md §6

