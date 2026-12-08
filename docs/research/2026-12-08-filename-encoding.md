# 非 UTF-8 文件名：7zz / unrar / libarchive × zip/7z/rar/tar 的逐容器事实（票 #13）

> 日期：2026-12-08。票：#13「编码事实：三个引擎各能怎么处理非 UTF-8 文件名」。
> 后台研究 agent 产出。只记录一手源码/官方文档结论与待测项，不写实现、不改 issue。
> 目标平台：fnOS（Debian 系，Linux x86_64）。**Windows 实测只作参数接受度的旁证，不能当 Linux 结论。**

---

## 0. 结论速览

1. **只有 libarchive 存在真正改变落盘文件名的字符集参数**，且只在三个读取器上：zip、rar（RAR3，仅无 Unicode 标志的名字）、tar（ustar/GNU 老式名字；pax 默认 UTF-8 时参数不参与，只有 PAX 自己声明 `hdrcharset=BINARY` 时才用 `hdrcharset`）。7z 与 RAR5 读取器根本没有这个选项；不带模块名的全局 `hdrcharset` 还可能被 zip/tar 接受后对它们静默忽略。
2. **7zz 的 `-mcp` 在 Linux 上不只是「无效」**：zip/tar 处理器接受它但解码恒走 UTF-8（参数不生效）；7z 与 RAR5 处理器直接返回 E_INVALIDARG，**整次解压打开失败**；RAR4 处理器没有属性接口，参数被静默忽略。「参数是否被接受」与平台无关，「是否生效」与平台有关。
3. **unrar 的 `-sc` 与文件名无关**：A/O/U/F 四个值只写入 comment/filelist/errlog/redirect 四个变量，源码里没有任何文件名字符集入口。
4. **没有任何一条参数能覆盖三引擎 × 四种容器**。默认路线只能是「按原始字节落盘 → 应用层探测编码 → 重命名」；`hdrcharset` 只在 zip / RAR3（无 Unicode 名）/ tar(ustar,GNU) 上可作「已知编码」的快捷路径。
5. **字符集覆盖面由平台的 iconv 决定，而不是由引擎决定**：Linux glibc 覆盖 GB18030 / BIG5 / SHIFT_JIS / EUC-KR / CP932 / CP949；7zz 与 unrar 没有任何代码页入口。在引擎参数层面，GB18030 的四字节部分只有 libarchive+iconv 这条路径能直接解；其余引擎只能保留字节、由应用层解码，而 100zip 现有 Go 实现只做 GBK（见 §1 引用）。

---

## 1. 与已有笔记的分工（只引用，不重抄）

- [docs/research/2026-12-08-engine-matrix.md](docs/research/2026-12-08-engine-matrix.md) §6：三引擎总行为一句话——Linux 7zz `-mcp` 无效、unrar `-sc` 不改落盘名、libarchive `hdrcharset` 可改。**本文补它没拆开的部分**：按容器拆参数适用范围、libarchive 对 7z/rar/tar 是否适用、四种字符集的逐项覆盖。
- [docs/research/2026-12-08-100zip-source.md](docs/research/2026-12-08-100zip-source.md) §4：Linux 7zz 忽略 `-mcp` 但原始字节原样落盘；应用层 GB18030 实际走 GBK 解码（internal/codepage/codepage.go:161-163）。
- [docs/research/2026-12-08-fnsmartzip-source.md](docs/research/2026-12-08-fnsmartzip-source.md) §4：Windows 侧 zip 的 `-mcp` 有效，rar/7z/tar 靠解压后重命名；`-mcp` 只在容器是 zip 时传（app/server/lib/sevenzip.js:39-42）。**这是 Windows 证据，与本文的 Linux 结论相反，不可混用。**

---

## 2. 版本与证据等级

| 引擎 | 钉死版本 | 源码/文档位置 | 本机运行状态 |
| --- | --- | --- | --- |
| 7-Zip（7zz） | 26.06（commit d3296e3） | `src/ip7z-7zip-d3296e3`；官方 MANUAL 在 `.scratch/work/emp/z7man/MANUAL` | Windows 7-Zip 25.00 x64 实测（仅参数接受度） |
| unrar | 7.30.2（debian-calibre-unrar-nonfree 652d5f0） | `src/debian-calibre-unrar-nonfree-652d5f0` | 本机无 unrar 二进制，未实测 |
| libarchive | 3.8.x（commit f647bd6） | `src/libarchive-libarchive-f647bd6` | Windows bsdtar 3.8.9 曾实测（见 engine-matrix §6），本文以源码为主 |

证据等级：

- **【源码】**：已读到具体源码行。
- **【文档】**：官方 man / readme / MANUAL。
- **【实测】**：本机跑过，注明 OS 与版本（本机是 Windows，故只用于「参数接受度」这类平台无关的事实）。
- **【待测】**：必须上 Linux/fnOS 才能定论。

---

## 3. 矩阵

### 3.1 7zz（7-Zip 26.06，Linux 构建）

| 容器 | 参数 | 参数被接受？ | Linux 上影响落盘名？ | 落盘名实际结果 | 证据等级 |
| --- | --- | --- | --- | --- | --- |
| zip | `-mcp=NNN` | 是：zip 读写共用 CHandler，SetProperties 解析 `cp` | 否：Linux 下解码恒走 UTF-8（`g_ForceToUTF8`），codePage 只用于在 Windows 上选 UTF-8/本地页 | 合法 UTF-8 名按 UTF-8；非法字节映射 PUA 后回写为**原始字节** | 【源码】 |
| 7z | `-mcp=NNN` | 否：未知属性 → E_INVALIDARG → 整次打开失败 | 不适用（名字是 UTF-16，本无代码页问题） | 正常 Unicode 名 | 【源码】+【实测】Win rc=2 |
| rar4 | `-mcp=NNN` | 语法接受但被静默忽略：RAR4 处理器只实现 IInArchive，无 ISetProperties | 否 | 无 Unicode 标志的名字按 CP_OEMCP 转换；Linux 仍走 UTF-8+PUA → **原始字节** | 【源码】+【实测】Win rc=0 |
| rar5 | `-mcp=NNN` | 否：未知属性 → E_INVALIDARG → 整次打开失败 | 不适用（名字是 UTF-8） | 合法 UTF-8 名；非法字节 PUA 往返 → 原始字节 | 【源码】+【实测】Win rc=2 |
| tar / tar.gz / tar.xz / tar.zst | `-mcp=NNN` | 是：TarHandler 解析 `cp` | 否：TarStringToUnicode 在 Linux 仍走 UTF-8+PUA | **原始字节** | 【源码】 |

> tar.gz / tar.xz / tar.zst 是「外层压缩流 + 内层 tar」，外层流没有文件名；进入内层后与 tar 行完全一致。7zz 对 tar.zst 是两层处理，结论不变。

### 3.2 unrar（7.30.2）

| 容器 | 参数 | 参数被接受？ | 影响落盘名？ | 落盘名实际结果 | 证据等级 |
| --- | --- | --- | --- | --- | --- |
| rar4 | `-scA` / `-scO` / `-scU` / `-scF`（可加 C/L/R 后缀） | 是（语法） | **否**：四个变量只用于注释 / 文件列表 / 错误日志 / 控制台重定向 | 无 Unicode 标志：`ArcCharToWide(..., ACTW_OEM)`，Unix 上 ACTW_OEM 被忽略 → 进程 locale 的 `CharToWide`；非法字节映射 U+E000+byte（前置 0xFFFE 标记），回写时**还原原始字节** | 【源码】 |
| rar5 | 同上 | 是（语法） | **否**（同上） | 名字走 `UtfToWide`；**遇非法 UTF-8 直接 break，返回值被忽略 → 名字被截断丢尾**，不保证原始字节 | 【源码】+【待测】 |

### 3.3 libarchive / bsdtar（3.8.x）

| 容器 | 参数 | 参数被接受？ | Linux 上影响落盘名？ | 落盘名实际结果 | 证据等级 |
| --- | --- | --- | --- | --- | --- |
| zip | `--options zip:hdrcharset=CHARSET` | 是 | **是** | 名字按 CHARSET 解码，再转成**当前 locale 字符集**写盘；未给参数时 Linux 上默认转换对象为 NULL → **原样字节** | 【源码】 |
| rar（RAR3） | `--options rar:hdrcharset=CHARSET` | 是 | **部分**：只对「无 Unicode 标志」的名字生效；带 Unicode 标志的名字固定按 UTF-16BE 解 | 同上 | 【源码】 |
| rar5 | `--options rar5:hdrcharset=...` | **否**：rar5 的 options 回调对一切 key 返回 ARCHIVE_WARN，bsdtar 报 "Undefined option" 并失败 | 不适用 | 名字以 UTF-8 形式原样存入 entry，读取阶段不校验不转码 | 【源码】 |
| 7z | `--options 7zip:hdrcharset=...` | **否**：7zip 注册时 options 为 NULL，报 "Unknown module name" 并失败 | 不适用 | 名字是 UTF-16LE → 转当前 locale 字符集 | 【源码】 |
| tar（ustar / GNU） | `--options tar:hdrcharset=CHARSET` | 是 | **是** | 按 CHARSET 解码后转 locale | 【源码】 |
| tar（pax，默认 UTF-8） | `--options tar:hdrcharset=...` | 是 | 否：PAX 的 pathname 默认按 UTF-8 转码 | 合法 UTF-8 名；转换失败时回退**原始字节** | 【源码】 |
| tar（pax，声明 `hdrcharset=BINARY`） | `--options tar:hdrcharset=...` | 是 | **是**：PAX 自己声明 BINARY 时才用 `opt_sconv` | 按 CHARSET 解码后转 locale；非法字节可能变替换字符 | 【源码】 |
| tar.gz / tar.xz / tar.zst | 同 tar | 同 tar | 同 tar（解压外层后进入同一 tar 读取器） | 同 tar | 【源码】 |

### 3.4 「能否靠参数直接落地正确文件名」汇总（解决标准）

| 容器 | 7zz | unrar | libarchive/bsdtar | 结论 |
| --- | --- | --- | --- | --- |
| zip | 否（`-mcp` 接受但不生效） | — | **能**（`zip:hdrcharset`，要求 locale 是 UTF-8） | 只有 libarchive 能一步到位；否则原字节 + 重命名 |
| 7z | 否（参数会导致打开失败） | — | 否（无参数，也不需要：名字是 UTF-16） | 正常解压即可；异常名才重命名 |
| rar4 | 否（静默忽略） | 否（`-sc` 与文件名无关） | **部分能**（`rar:hdrcharset`，仅无 Unicode 标志的名字） | 已知编码且无 Unicode 标志时可一步到位 |
| rar5 | 否（参数会导致打开失败） | 否 | 否（rar5 模块没有选项） | 名字本身 UTF-8；非法字节只能靠 7zz 的 PUA 往返保字节 |
| tar（ustar/GNU） | 否（接受但不生效） | — | **能**（`tar:hdrcharset`） | 已知编码时可一步到位 |
| tar（pax） | 否 | — | 条件能（仅 PAX 声明 `hdrcharset=BINARY` 时） | 默认 UTF-8 时参数不参与；BINARY 时才可一步到位 |

---

## 4. 逐引擎证据

### 4.1 7zz

#### 4.1.1 `-mcp` 的解析与作用域

- 命令行把所有 `-m*` 收进 `options.Properties`：`CPP/7zip/UI/Common/ArchiveCommandLine.cpp:1005-1022`（SetMethodOptions），列表/解压同样处理（`:1578`）。
- 解压时属性被原样传给打开归档：`CPP/7zip/UI/Common/Extract.cpp:431`（`op.props = &options.Properties`），`CPP/7zip/UI/Common/OpenArchive.cpp:1359`（`RINOK(SetProperties(archive, *op.props))`）。**属性设置失败 = 整次打开失败**，这就是 7z/RAR5 上 `-mcp` 会让命令直接报错的原因。
- 只有两个处理器真正解析 `cp`：
  - zip：`CPP/7zip/Archive/Zip/ZipHandlerOut.cpp:499`（SetProperties），`:564-569` 设 `_forceCodePage/_specifiedCodePage`；读路径在 `CPP/7zip/Archive/Zip/ZipHandler.cpp:389,748` 使用这两个字段。zip 读写共用同一个 CHandler（`ZipHandler.h:30-36` 同时实现 IInArchive/IOutArchive/ISetProperties）。
  - tar：`CPP/7zip/Archive/Tar/TarHandler.cpp:1043-1048`；默认 `_curCodePage = CP_UTF8`（`:1015`，Init）。
- 另外两个直接拒绝：`CPP/7zip/Archive/7z/7zHandler.cpp:757-791`（未知属性 `:788` `return E_INVALIDARG`）；`CPP/7zip/Archive/Rar/Rar5Handler.cpp:3355-3389`（同样的未知属性返回）。
- RAR4 没有属性接口：`CPP/7zip/Archive/Rar/RarHandler.h:70-77` 只实现 IInArchive；UI 侧 `CPP/7zip/UI/Common/SetProperties.cpp:49-53` 在 QI 失败时返回 S_OK → 参数被静默丢弃。

#### 4.1.2 为什么在 Linux 上不生效

- `CPP/Common/StringConvert.cpp:260`：`bool g_ForceToUTF8 = true;`。
- `MultiByteToUnicodeString2`（`:262-274`）与 `UnicodeStringToMultiByte2`（`:394-404`）只在 `codePage == CP_UTF8 || g_ForceToUTF8` 时走 UTF-8 转换；否则才用 `mbstowcs/wcstombs`（进程 locale），**从不使用传入的 codePage**。
- `g_ForceToUTF8` 由 `MY_SetLocale` 决定（`:629-761`）：UTF-8 或 C/POSIX locale → true（`:728-752`）；仅非 UTF-8 且非 C 的 locale → false（`:754`）——即便这时也只用 locale，不看 `-mcp`。
- 因此 `-mcp=936` 在 Linux 的 UTF-8 locale 下对 zip 只改变 `isUtf8` 判定，最终解码仍按 UTF-8：`CPP/7zip/Archive/Zip/ZipItem.cpp:436-437`（`if (useSpecifiedCodePage) isUtf8 = (codePage == CP_UTF8);`），`:455-461` 调用 `ConvertUTF8ToUnicode` 或 `MultiByteToUnicodeString2`。tar 同理：`TarHandler.cpp:404-415`（TarStringToUnicode）。

#### 4.1.3 原始字节为什么能原样落盘（PUA 往返）

- `CPP/Common/UTFConvert.cpp:130`：`#define UTF_ESCAPE_BASE 0xef00`——非法 UTF-8 字节映射到 `U+EF00 + byte`（`:305-319`）。
- 非 Windows 非 Apple 定义 `MY_UTF8_RAW_NON_UTF8_SUPPORTED`（`:11-16`）；`g_Unicode_To_UTF8_Flags` 带 `Z7_UTF_FLAG_TO_UTF8_EXTRACT_BMP_ESCAPE`（`:730-741`），`Utf16_To_Utf8` 在 `:585-590` 把 U+EF80..U+EFFF 还原成单字节。
- 合法的 U+EF80..U+EFFF 文本会被 `Z7_UTF_FLAG_FROM_UTF8_BMP_ESCAPE_CONVERT`（`:416-425`）拆成三个 escape 点，因此该区间也能精确往返。
- 落盘路径：`CPP/7zip/UI/Common/ArchiveExtractCallback.cpp:1404`（`us2fs(processedPath)`）→ `CPP/Common/MyString.cpp:1767-1770`；`GetCurrentCodePage()` 非 Windows 返回 CP_ACP（`:1729-1737`），配合 force=true 走 UTF-8 + escape 还原 → **磁盘上是归档内的原始字节**。

#### 4.1.4 名字本身是 Unicode 的容器

- 7z 的文件名在归档内恒为 UTF-16（`CPP/7zip/Archive/7z/7zHandler.cpp` 读取名字的路径），不存在代码页问题。
- RAR5 的文件名是 UTF-8；非法字节经上面的 escape 机制往返（`ConvertUTF8ToUnicode` 的默认 flags 含 FROM_UTF8_USE_ESCAPE，见 `CPP/Common/UTFConvert.cpp:670-685`）。
- RAR4 无 Unicode 名时：`CPP/7zip/Archive/Rar/RarItem.h:70-74` `GetName()`，无 UnicodeName 则 `MultiByteToUnicodeString(Name, CP_OEMCP)`——Linux 上仍是 UTF-8+PUA。

#### 4.1.5 官方文档的口径

- `MANUAL/cmdline/switches/method.htm:45-99`：`cl`、`cu`、`cp` 三个开关只出现在 **Zip** 段，且描述是「写名字时用什么编码」；Tar 段没有 `cp`。官方文档从未承诺解压侧能靠 `-mcp` 指定源归档的代码页——源码里 zip/tar 恰好接受它，但 Linux 上不生效。

#### 4.1.6 Windows 实测（只作「参数接受度」旁证）

环境：Windows，7-Zip 25.00 x64（`C:/Program Files/7-Zip/7z.exe`），`-sccUTF-8`。

| 命令 | 结果 |
| --- | --- |
| zip + `-mcp=936` | rc=0，参数被接受 |
| tar + `-mcp=936` | rc=0，参数被接受 |
| 7z + `-mcp=936` | rc=2，`ERROR: ... opening : 参数错误`（E_INVALIDARG） |
| RAR5 + `-mcp=936` | rc=2，同上 |
| RAR4 + `-mcp=936` | rc=0，静默忽略 |

即：**接受/拒绝与平台无关；是否生效才与平台有关**。Linux 上 7z/RAR5 的行为需【待测】复核（源码同分支，预期一致）。

### 4.2 unrar

#### 4.2.1 `-sc` 的真实作用域

- 取值枚举：`options.hpp:74` `RAR_CHARSET { RCH_DEFAULT, RCH_ANSI, RCH_OEM, RCH_UNICODE, RCH_UTF8 }`。
- 变量只有四个（`options.hpp:140-143`）：`CommentCharset`、`FilelistCharset`、`ErrlogCharset`、`RedirectCharset`。**没有文件名字符集变量**。
- 解析：`cmddata.cpp:983-1031`。`-scA/O/U/F` 映射到四个枚举值；无后缀时同时设四个变量（`:1009`）；后缀 C/L/R 分别只设 comment/filelist/redirect（`:1011-1027`）；末尾只调 `SetConsoleRedirectCharset(RedirectCharset)`（`:1030`）。
- 使用点：`consio.cpp:58-98`（控制台重定向）、`rar.cpp:80`（InitLogOptions(ErrlogCharset)）、`arccmt.cpp:110-163`（注释）、`cmddata.cpp:164,750`（@list 文件列表读入）。**没有任何一处进入文件名解码路径。**
- 官方 man 只有一句：`debian/unrar-nonfree.1:181-183` "Specify the character set."，没有文件名字符集的更多承诺。

#### 4.2.2 RAR4 的名字路径（原始字节可往返）

- `arcread.cpp:365-385`：有 `LHD_UNICODE` 标志 → `EncodeFileName::Decode(...)`（RAR3 算法，`:370-376`）；解码结果为空才走 `ArcCharToWide(FileName, hd->FileName, ACTW_OEM)`（`:379-380`）。
- Unix 分支忽略 ACTW_OEM：`strfn.cpp:38-78` 的 `ArcCharToWide`，非 Windows 只在 `ACTW_UTF8` 时走 `UtfToWide`，其余一律 `CharToWide`（`:72-77`）。
- `CharToWide`（`unicode.cpp:85-128`）用 `mbsrtowcs` 按进程 locale 解码；失败则 `CharToWideMap`（`:203-248`）把 `>=0x80` 的非法字节映射为 `U+E000+byte`，并前置 `0xFFFE` 标记。
- `WideToChar`（`:20-82`）先 `WideToCharMap`（`:154-196`）把 `0xE080..0xE0FF` 还原成原始字节，再 `wcsrtombs`。落盘在 `filefn.cpp:29,168,204`（WideToChar 后 open）。
- 结论：**RAR4 未走 Unicode 分支的名字，在 Linux 上以原始字节落盘**；`-sc` 改变不了这条路径。

#### 4.2.3 RAR5 的名字路径（会截断）

- `arcread.cpp:910-915`：`UtfToWide(FileName, hd->FileName)`，**返回值被忽略**。
- `UtfToWide`（`unicode.cpp:416-489`）遇非法 UTF-8 序列直接 `break` 并返回 false，已写入部分是前缀。
- 因此含非法 UTF-8 字节的 RAR5 文件名在 unrar 下会**截断丢尾**，不是「原字节往返」。这是本文对 engine-matrix §6「unrar 未能解码时原字节往返」一说的修正：那只对 RAR4 成立。

### 4.3 libarchive

#### 4.3.1 选项分发：不存在的模块名会失败

- `archive_set_format_option`（`libarchive/archive_read_set_options.c`）按模块名匹配；格式的 `options` 回调为 NULL 时直接跳过该格式；指定了模块名但没有模块认领 → 返回 `ARCHIVE_WARN-1`；模块认领但回调返回 WARN → `ARCHIVE_WARN`。
- `libarchive/archive_options.c` 的 `_archive_set_option` 把前者转成 "Unknown module name" + `ARCHIVE_FAILED`，后者转成 "Undefined option" + `ARCHIVE_FAILED`。bsdtar 的 `--options` 因此是**硬失败**，不会静默忽略。
- 各读取器注册：zip 有 options（`archive_read_support_format_zip.c` 内实现），rar 有 `archive_read_format_rar_options`，tar 有 `tar_options`；**7zip 注册时 options 传 NULL**（`archive_read_support_format_7zip.c:507-518`）；**rar5 的 options 对一切 key 返回 WARN**（`archive_read_support_format_rar5.c:1223-1235`）。
- **全局写法与模块写法必须分开看**：不带模块名的 `--options hdrcharset=...` 会遍历所有已注册格式，zip/tar 一旦认领就返回 OK；如果实际归档是 7z/RAR5，它们不会报错，选项被**静默忽略**。带模块名的 `--options 7zip:hdrcharset=...` / `rar5:hdrcharset=...` 才是硬失败（Unknown module / Undefined option）。两种写法都不能让 7z/RAR5 改名，但错误表现不同；不能把"命令成功"当成"参数生效"。

#### 4.3.2 zip

- 读选项：`archive_read_support_format_zip.c:3816-3831`，`zip->sconv = archive_string_conversion_from_charset(&a->archive, val, 0)`（best_effort=0）；val 为 "UTF-8" 时同时置 `zip->sconv_utf8`；构造失败 → `ARCHIVE_FATAL`。
- 默认：`:1266-1270` 仅当 `zip->sconv == NULL` 时取 `archive_string_default_conversion_for_read(...)`——该函数在非 Windows 上恒返回 NULL（`archive_string.c:1877-1885`），**所以 Linux 上不给 hdrcharset 就完全不转码，字节原样**。
- 名字解码顺序（`:1327-1343`）：UTF-8 标志位（bit 11）→ `sconv_utf8`；否则 `sconv`（hdrcharset）；否则 `sconv_default`。UTF-8 标志优先于 hdrcharset。
- 0x7075 Info-ZIP Unicode Path 额外字段：`:1108-1160`，先校验 CRC32 与当前 pathname 相同，再按 `sconv_utf8` 覆盖；失败则忽略回退主字段。
- 符号链接目标走同一套顺序（`:1588-1594`）。
- 转换失败只记 `ARCHIVE_WARN`（`:1347-1355`），不会中止；entry 里留下部分转换结果。这也是「hdrcharset 猜错 → 得到替换字符」的来源。

#### 4.3.3 rar（RAR3）

- 读选项：`archive_read_support_format_rar.c:885-903`，`rar->opt_sconv = archive_string_conversion_from_charset(&a->archive, val, 0)`；失败 FATAL。
- 默认：`:1392-1400`，`opt_sconv` 优先，否则默认转换（Linux 为 NULL）。
- 名字分支（`:1650-1690`）：
  1. 有 `FHD_UNICODE` 且带 Unicode 数据 → RAR3 算法解出 UTF-16BE，`fn_sconv = from_charset("UTF-16BE", 1)`；
  2. 有 `FHD_UNICODE` 但无 Unicode 数据 → 名字按 UTF-8，`fn_sconv = from_charset("UTF-8", 1)`；
  3. 否则 `fn_sconv = sconv`（hdrcharset 或默认）。
- 解码前把 `\\` 换成 `/`，`:1844` 写入 entry。
- 结论：`rar:hdrcharset` 只覆盖第 3 类名字；前两类由归档自带的编码信息决定。

#### 4.3.4 rar5

- `archive_read_support_format_rar5.c:1223-1235`：`rar5_options` 对任何 key 都返回 `ARCHIVE_WARN`，注释写明 "No options supported in this version"。
- 名字：`:2182-2188` 把 header 里的名字 memcpy 到 `name_utf8_buf`，随后 `archive_entry_update_pathname_utf8(entry, name_utf8_buf)`——以 UTF-8 形式原样存入，**读取阶段不校验、不转码**。非法 UTF-8 会在后续 entry → 磁盘（`archive_entry_pathname`）时才暴露。

#### 4.3.5 tar

- 读选项：`archive_read_support_format_tar.c:452-466`，`tar->opt_sconv = from_charset(val, 0)`。
- 默认：`:550-557`，`tar->sconv = opt_sconv ?: default_conversion_for_read`（Linux 为 NULL → 原样）。
- pax 覆盖规则：
  - `tar_reset_header_state`（`:731`）每个条目开始置 `pax_hdrcharset_utf8 = 1`。
  - `:2245-2255`：若 `pax_hdrcharset_utf8` 为真，pax 名按 `from_charset("UTF-8", 1)` 转（不再用 `opt_sconv`）；为假（PAX 声明了 `hdrcharset=BINARY`）才用 `opt_sconv`。
  - `:2978-3002` 解析 PAX 属性 `hdrcharset`：`BINARY` → 0，`UTF-8` → 1。
- 转换失败回退：pax 路径 `:2272-2279` 失败后 `archive_entry_copy_pathname(entry, pas->s)` 用**原始字节**，并置转换失败错误。
- 结论：`tar:hdrcharset` 对 ustar/GNU 老式名字，以及**自己声明 `hdrcharset=BINARY` 的 pax 名**有意义；pax 默认 UTF-8 时参数不参与。

#### 4.3.6 7z

- 注册带 NULL options（`archive_read_support_format_7zip.c:507-518`），没有任何字符集参数。
- 名字在归档内是 UTF-16LE：`:976-979` `sconv = archive_string_conversion_from_charset(&a->archive, "UTF-16LE", 1)`（best_effort=1），`:1015-1017` `archive_entry_copy_pathname_l`。
- 在 UTF-8 locale 下名字正确；在非 UTF-8 locale（尤其 `LC_ALL=C`）下，UTF-16LE → ASCII 的转换会产生替换字符（见 §4.3.7）。这是 7z 唯一的 locale 风险。

#### 4.3.7 默认转换、locale 与 C locale

- 目标字符集 = 当前 locale 字符集：`get_current_charset` → `default_iconv_charset` → `nl_langinfo(CODESET)`；bsdtar 在 `tar/bsdtar.c:199` 调用 `setlocale(LC_ALL, "")`，环境 locale 生效（unrar 在 `rar.cpp:8` 同样调用）。
- 非 Windows 默认转换恒为 NULL（`archive_string.c:1877-1885`）：**不给 hdrcharset 就不转换**，`archive_strncat_l` 在 `sc == NULL` 时原样拷贝字节（`:2043-2078`）。
- 给了 hdrcharset 后，转换目标是 locale 字符集；`iconv_strncat_in_locale`（`:2123-2222`）遇 EILSEQ/EINVAL 不中断：目标为 UTF-8/UTF-16 时写 `U+FFFD`，否则写 `?`，并返回 -1。
- 所以：**`LC_ALL=C` 时，hdrcharset 路径会把非 ASCII 名转成替换字符**（7z 的 UTF-16 → ASCII 同理）。要落地中文名，进程必须跑在 UTF-8 locale 下。
- `archive_entry_pathname`（`archive_entry.c`）→ `archive_mstring_get_mbs`（`:4083`），失败且 `errno == EILSEQ` 时回退 `archive_mstring_get_utf8`（`:4022`），可能拿到原始 UTF-8 字节或 NULL。
- 如果最终条目没有可用路径名（`p == NULL || p[0] == '\0'`），bsdtar 会跳过该条目并把 `return_value` 置 1（`tar/read.c:262-267`）；但退出码 1 也可能来自其他原因，仍需看 stderr 与落盘条目数。

#### 4.3.8 字符集名不存在时

- `archive_string.c:1722` `get_sconv_object` → `create_sconv_object`（`:1192`）；转换器数为 0 时报 `iconv_open failed: Cannot handle ...` 并返回 NULL（`:1760-1775`）。zip/rar/tar 拿到 NULL 即 `ARCHIVE_FATAL`，整次读取失败。
- 即 hdrcharset 的字符集名必须被平台 iconv 认识；拼错或平台不支持 = 直接失败，不是回退。

---

## 5. 字符集覆盖（GB18030 / Big5 / Shift-JIS / EUC-KR）

| 字符集 | libarchive `hdrcharset=` 可用名（glibc iconv） | 7zz | unrar | 要点 |
| --- | --- | --- | --- | --- |
| GB18030 | `GB18030` | 无任何代码页入口（Linux 上 `-mcp` 不生效） | 无 | glibc 的 GB18030 是**完整四字节**编码；`GBK`/`GB2312`/`EUC-CN` 是子集。100zip 现有 Go 实现把 GB18030 当 GBK 解（[100zip-source](docs/research/2026-12-08-100zip-source.md) §4.2），四字节区会解错 |
| GBK | `GBK`、`GB2312`、`EUC-CN` | 同左 | 同左 | 与 GB18030 名互不影响；用 GB18030 解 GBK 字节也能成功（子集关系） |
| Big5 | `BIG5`、`BIG5-HKSCS` | 同左 | 同左 | 港台扩展字（HKSCS）不在 BIG5 里，需要 `BIG5-HKSCS` |
| Shift-JIS | `SHIFT_JIS`、`CP932` | 同左 | 同左 | 两者不等价：CP932 含 NEC/IBM 扩展与 0x5C 差异；用 SHIFT_JIS 解 CP932 扩展字节会失败/替换 |
| EUC-KR | `EUC-KR`、`CP949`（UHC） | 同左 | 同左 | EUC-KR 是 CP949 的子集；大量韩文名是 CP949，必须用 `CP949` 名 |

补充：

- 上表的「可用」前提是 libarchive 以 iconv 构建（Linux 默认）。Windows 构建无 iconv，只有内置 UTF-8/UTF-16/locale 转换，`hdrcharset=GB18030` 之类会 `Cannot handle`。【待测】确认 fnOS 包是否带 iconv。
- 7zz 与 unrar 都**没有**代码页参数：7zz 的 `-mcp` 只是 zip/tar 的名义属性且 Linux 不生效；unrar 的 `-sc` 不碰文件名。二者能做的只有「保留原始字节」，编码判断必须在应用层。
- libarchive 的测试用例可作旁证：`libarchive/test/test_gnutar_filename_encoding.c` 用 `hdrcharset=CP866/CP932/UTF-8/UTF-16LE`；`test_read_format_cab_filename.c`、`test_read_format_cpio_filename.c` 用 `hdrcharset=CP932/eucJP`。说明该选项就是「把字符串原样交给 iconv」。

---

## 6. 推荐实现路径

### 6.1 默认路线（覆盖所有引擎 × 所有容器）

**按原始字节落盘 → 应用层探测编码 → 重命名。**

- 成立前提是引擎不丢字节：7zz 在 zip/7z/RAR4/RAR5/tar 上都靠 PUA 往返保证（§4.1.3）；unrar 只有 RAR4 保证（§4.2.2），RAR5 会截断（§4.2.3）；libarchive 在不给 hdrcharset 时原样拷贝（§4.3.7）。
- 探测可以复用 100zip 的 codepage 判定（GBK/Big5/SJIS/EUC-KR 打分），但 GB18030 四字节区与 CP949/CP932 需要单独补解码器。
- 对 RAR5，优先用 **7zz** 解压以保住非法字节；用 unrar 则可能拿到截断名。

### 6.2 已知编码时的快捷路径（可选，不是默认）

| 容器 | 可用参数 | 生效条件 |
| --- | --- | --- |
| zip | `bsdtar --options zip:hdrcharset=GB18030 ...` | 归档名无 UTF-8 标志、无 0x7075 字段；进程 locale 为 UTF-8；平台 iconv 认识该名 |
| rar4 | `bsdtar --options rar:hdrcharset=...` | 名字无 `FHD_UNICODE`；同上 locale/iconv 条件 |
| tar（ustar/GNU） | `bsdtar --options tar:hdrcharset=...` | 非 pax；同上 locale/iconv 条件 |

这些路径的共同限制：**只覆盖 libarchive 的三个读取器**，对 7z、RAR5、pax tar 无效；且解码目标是当前 locale，`LC_ALL=C` 下会把非 ASCII 名变成替换字符。

### 6.3 明确不可行的做法

- 用 `7zz -mcp=936` 解压非 UTF-8 的 zip/tar：Linux 上不生效；对 7z/RAR5 还会让整次打开失败（E_INVALIDARG）。
- 用 `unrar -scU` / `-scF` 期待文件名变化：`-sc` 没有文件名字符集语义。
- 把 libarchive 的 `hdrcharset` 当成通用方案：7z/RAR5 没有该选项；带模块名会直接失败（Unknown module / Undefined option），不带模块名的全局写法可能被 zip/tar 接受后对 7z/RAR5 静默忽略。两种都不能改名。
- 把 Windows 上 `-mcp` 有效（fnsmartzip 的结论）套到 Linux。

### 6.4 给后续实现的边界（不写代码，只列接口要求）

- 引擎层只需要一个能力：**解压后目录里出现非 UTF-8 名字时，能拿到原始字节**。据此 7zz 是 zip/tar/7z/RAR4/RAR5 的稳妥选择；unrar 只适合 RAR4。
- list 阶段拿到的名字可能与落盘名不同（7zz 列表按 `-scc` 编码输出，libarchive 列表按 locale 转码），因此**不能以列表名作为重命名的输入**；必须以磁盘上的字节为准。
- 探测失败或无法判定时保持原字节不动，不要写入替换字符。

---

## 7. 待真机确认项（必须上 fnOS/Linux 才能定论）

1. **fnOS glibc 的 iconv 覆盖**：`iconv -l` 是否含 `GB18030`、`BIG5`、`BIG5-HKSCS`、`SHIFT_JIS`、`CP932`、`EUC-KR`、`CP949`。缺哪个，`hdrcharset` 用该名就会 `Cannot handle` 并整次失败。
2. **fnOS 的 libarchive 是否带 iconv**：无 iconv 的构建只有 UTF-8/UTF-16/locale 转换，任意 `hdrcharset` 名都会失败。可用一个 GB18030 名 zip 做 `--options zip:hdrcharset=GB18030` 试解。
3. **fnOS 是否自带 bsdtar、版本、`--options` 失败时的行为**：源码是 `ARCHIVE_FAILED`，预期 bsdtar 直接报错退出；需实测确认不会「忽略后继续解压」。
4. **`LC_ALL=C`（或 LANG 未设）下的落盘名**：7zz 是否走 `mbstowcs` 分支改变字节；libarchive + hdrcharset 是否产出 `U+FFFD`/`?`；unrar 的 PUA 映射是否仍成立。
5. **Linux 7zz 对 7z/RAR5 使用 `-mcp` 是否同样失败**：源码同分支，Windows 实测 rc=2，需 Linux 复核一次命令与错误文案。
6. **unrar 7.30.2 对含非法 UTF-8 名的 RAR5 的实际落盘**：是否真的截断、是否仍创建文件、截断后是否覆盖同名文件。
7. **7zz 列表输出对 PUA 名的呈现**：`l -sccUTF-8` 是否把原始字节显示成可还原的形式（决定能否在解压前探测）。
8. **libarchive hdrcharset 猜错时的落盘结果**：`U+FFFD` 还是 `?`、是否保留条目、bsdtar 退出码。

---

## 8. 引用来源

### 7-Zip 26.06（`src/ip7z-7zip-d3296e3`）

- `CPP/Common/StringConvert.cpp:260`（g_ForceToUTF8）、`:262-274`（MultiByteToUnicodeString2）、`:394-404`（UnicodeStringToMultiByte2）、`:629-761`（MY_SetLocale，`:728-752` UTF-8/C、`:754` 非 UTF-8）。
- `CPP/Common/UTFConvert.cpp:11-16`（MY_UTF8_RAW_NON_UTF8_SUPPORTED）、`:130`（UTF_ESCAPE_BASE）、`:305-319`（非法字节→escape）、`:416-425`（FROM_UTF8_BMP_ESCAPE_CONVERT）、`:585-590`（TO_UTF8_EXTRACT_BMP_ESCAPE）、`:670-685`（默认 flags）。
- `CPP/7zip/UI/Common/ArchiveCommandLine.cpp:1005-1022`（-m 收到 Properties）、`:1578`（x/l 同样）。
- `CPP/7zip/UI/Common/Extract.cpp:431`（op.props）、`CPP/7zip/UI/Common/OpenArchive.cpp:1359`（SetProperties RINOK）、`CPP/7zip/UI/Common/SetProperties.cpp:49-53`（QI 失败返回 S_OK）。
- `CPP/7zip/Archive/Zip/ZipHandlerOut.cpp:499`（SetProperties）、`:564-569`（cp）；`CPP/7zip/Archive/Zip/ZipHandler.h:30-36`（ISetProperties）；`CPP/7zip/Archive/Zip/ZipHandler.cpp:389,748`（读路径使用 _forceCodePage/_specifiedCodePage）；`CPP/7zip/Archive/Zip/ZipItem.cpp:405-462`（名字解码，`:436-437`、`:455-461`）。
- `CPP/7zip/Archive/Tar/TarHandler.cpp:404-415`（TarStringToUnicode）、`:1015`（Init：默认 CP_UTF8）、`:1043-1048`（cp）。
- `CPP/7zip/Archive/7z/7zHandler.cpp:757-791`（未知属性 → E_INVALIDARG，`:788`）。
- `CPP/7zip/Archive/Rar/Rar5Handler.cpp:3355-3389`（未知属性 → E_INVALIDARG）；`CPP/7zip/Archive/Rar/RarHandler.h:70-77`（RAR4 无 ISetProperties）；`CPP/7zip/Archive/Rar/RarItem.h:70-74`（GetName / CP_OEMCP）。
- `CPP/7zip/UI/Common/ArchiveExtractCallback.cpp:1404`（us2fs）；`CPP/Common/MyString.cpp:1729-1737`（非 Windows 返回 CP_ACP）、`:1767-1770`。
- `MANUAL/cmdline/switches/method.htm:45-99`（cl/cu/cp 只在 Zip 段）。官方手册副本另见 `.scratch/work/emp/z7man/MANUAL/cmdline/switches/method.htm:89`。

### unrar 7.30.2（`src/debian-calibre-unrar-nonfree-652d5f0`）

- `options.hpp:74`（RAR_CHARSET）、`:140-143`（四个 charset 变量）。
- `cmddata.cpp:983-1031`（-sc 解析，`:1009` 四变量同上、`:1011-1027` 后缀、`:1030` SetConsoleRedirectCharset）；`:164,750`（FilelistCharset 用于 @list）。
- `consio.cpp:58-98`、`rar.cpp:80`、`arccmt.cpp:110-163`（-sc 的实际使用点，均与文件名无关）。
- `arcread.cpp:365-385`（RAR4 名字，`:370-376` RAR3 解码、`:379-380` ArcCharToWide(ACTW_OEM)）；`:910-915`（RAR5：UtfToWide 返回值被忽略）。
- `strfn.cpp:38-78`（ArcCharToWide，`:72-77` Unix 分支只认 ACTW_UTF8）。
- `unicode.cpp:20-82`（WideToChar）、`:85-128`（CharToWide）、`:154-196`（WideToCharMap）、`:203-248`（CharToWideMap）、`:416-489`（UtfToWide 遇非法序列 break）。
- `filefn.cpp:29,168,204`（WideToChar 后 open）。
- `debian/unrar-nonfree.1:181-183`（-sc 的文档）。

### libarchive 3.8.x（`src/libarchive-libarchive-f647bd6`）

- 分发与失败：`libarchive/archive_read_set_options.c`（archive_set_format_option）、`libarchive/archive_options.c`（Unknown module name / Undefined option → ARCHIVE_FAILED）。
- zip：`libarchive/archive_read_support_format_zip.c:3816-3831`（hdrcharset）、`:1266-1270`（默认）、`:1327-1343`（解码顺序）、`:1108-1160`（0x7075）、`:1588-1594`（符号链接目标）、`:1347-1355`（失败仅 WARN）。
- rar：`libarchive/archive_read_support_format_rar.c:885-903`（hdrcharset）、`:1392-1400`（默认）、`:1650-1690`（三种名字分支）、`:1844`（写 entry）。
- rar5：`libarchive/archive_read_support_format_rar5.c:1223-1235`（无选项）、`:2182-2188`（UTF-8 名原样存入）、`:4774-4786`（注册，options=rar5_options）。
- tar：`libarchive/archive_read_support_format_tar.c:452-466`（hdrcharset）、`:550-557`（默认）、`:731`（每条目重置）、`:2245-2255`（pax 转换）、`:2272-2279`（失败回退原字节）、`:2978-3002`（解析 hdrcharset 属性）。
- 7zip：`libarchive/archive_read_support_format_7zip.c:507-518`（注册 options=NULL）、`:976-979`（UTF-16LE）、`:1015-1017`（写 entry）。
- 核心：`libarchive/archive_string.c:1192`（create_sconv_object）、`:1238`（same 判定）、`:1722`（get_sconv_object）、`:1760-1775`（Cannot handle → NULL）、`:1877-1885`（非 Windows 默认 NULL）、`:2043-2078`（sc==NULL 原样拷贝）、`:2123-2222`（转换失败替换字符）、`:4316/4378`（mstring copy）。
- entry 取出：`libarchive/archive_entry.c:4022`（get_utf8）、`:4083`（get_mbs）。
- bsdtar / bsdunzip：`tar/bsdtar.c:199`（setlocale）、`tar/read.c:191`（--options）、`tar/bsdtar.1:618`（文档）、`unzip/bsdunzip.c:1069`（-O → zip:hdrcharset）。
- man：`libarchive/archive_read_set_options.3:183,194,217,229,240,263`（cab/cpio/lha/rar/tar/zip 的 hdrcharset；7z 无）。
- 测试：`libarchive/test/test_gnutar_filename_encoding.c`、`test_read_format_cab_filename.c`、`test_read_format_cpio_filename.c`。

### 仓库内既有笔记

- [docs/research/2026-12-08-engine-matrix.md](docs/research/2026-12-08-engine-matrix.md) §6。
- [docs/research/2026-12-08-100zip-source.md](docs/research/2026-12-08-100zip-source.md) §4（含 internal/codepage/codepage.go:161-163）。
- [docs/research/2026-12-08-fnsmartzip-source.md](docs/research/2026-12-08-fnsmartzip-source.md) §4（含 app/server/lib/sevenzip.js:39-42）。
