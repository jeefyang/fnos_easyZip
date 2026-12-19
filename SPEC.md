# easyzip 规格（SPEC）

> 状态：v1 草稿，2026-12-08，收口票 #15。面向实现者，不含实现代码。
> 变更：2026-12-12 / v0.6.0 起已移除应用内热更新与回滚入口，更新只通过 fpk 覆盖安装；下文涉及热更新的描述仅作历史记录。
> 决策来源：GitHub jeefyang/fnos_easyZip 的 issue #1–#19；研究证据在 docs/research/。
> 冲突处理：本文件与票冲突时，看第 15 章「票间矛盾与裁决」，不自行调和。2026-12-08 收口后正文已无票级 TODO；仍未定的只剩 §15.1 明确列为「不做/延后」的项。

引用约定：（#12）指决策票 #12 的决议正文或最后一条决议评论；（engine-matrix §5）指研究笔记的小节。笔记缩写对应：

| 缩写 | 文件 |
| --- | --- |
| engine-matrix | docs/research/2026-12-08-engine-matrix.md |
| encoding | docs/research/2026-12-08-filename-encoding.md |
| z100-src | docs/research/2026-12-08-100zip-source.md |
| z100-rel | docs/research/2026-12-08-100zip-latest-release.md |
| auth | docs/research/2026-12-08-auth-model.md |
| delete | docs/research/2026-12-08-delete-semantics.md |
| fnsmart | docs/research/2026-12-08-fnsmartzip-source.md |
| devlink | docs/research/2026-12-08-remote-dev-link.md |

## 0. 已决与未决

已关闭并采纳：地图 #1；决策票 #2 #3 #4 #5 #6 #7 #8 #9 #10 #11 #12 #13 #14 #15 #16 #17 #18 #19。

没有任何决策票仍开着：#9（打包、体积、签名、glibc、构建组织）、#10（任务模型第二轮）、#15（本文件自身）都已关闭并落进正文。回收站确认不做（§15 C8），不再待拍板。

## 1. 概述与目标

### 1.1 产品是什么

easyzip 是飞牛 NAS（fnOS）上的解压/压缩应用，显示名「智能解压」，包名 easyzip，与 FnSmartZIP、100zip 共存安装（#8）。它要解决的核心问题是一次把「分卷 + 密码 + 中文乱码 + 落点」四件事做对：用户选中压缩包文件（允许只选中间卷）后，应用自己归组、自己试密码、自己修乱码、自己决定解到哪（#2）（#4）（#12）（#14）。

两个入口：fnOS 文件管理器右键「用 easyzip 解压」自动入队；应用内多选文件，或选一个文件夹扫描其第一层（#8）。

### 1.2 与 100zip 的关系

| 项 | 取值 | 来源 |
| --- | --- | --- |
| 代码底座 | 100zip v0.5.20，MIT 许可（版权 2026 100zip contributors） | （#8）（z100-rel §6.3） |
| 行为对齐 | 100zip v0.5.29 的功能面与信息层级，作为功能下限 | （#8）（z100-rel §7.1） |
| 禁止事项 | 不 fork v0.5.23+（Proprietary：禁修改/派生/逆向，也禁止用于竞争产品）；不把 v0.5.23+ 的代码、资源、CSS、图标、文案倒灌进本仓 | （z100-rel §6）（z100-rel §6.3） |
| 技术事实 | v0.5.29 前端是加密 bundle、Go 二进制混淆，无可 fork 源码，即使许可允许也无法复用 | （z100-rel §6.3） |

### 1.3 与 FnSmartZIP 的关系

FnSmartZIP 是 GPL-3.0，只作行为参照、不复制代码（fnsmart）。唯一采纳的具体做法是：密码从 stdin 送入引擎、永不进 argv（fnsmart §2.3）。它的其它做法（每个候选密码重跑整套解压、无单根检测、无删源）按本仓决策改写（fnsmart §5.3）（fnsmart §6）。

### 1.4 首发范围与目标

- 架构 x86_64；os_min_version = 1.2.0401；界面语言简体中文（#8）。
- 三种解压引擎全部内置：7-Zip（7zz）、unrar、libarchive；许可与体积不作首版约束（#8）。三者都以静态二进制自带（§4.2），不依赖 fnOS 的 glibc。
- 目标不是「格式数量最多」，而是「一次做对」：入队即归组、缺首卷当场拒绝、密码自动试库、乱码先探测后改名、落点可预测。
- 压缩页对齐 100zip 的功能面（7z / zip / tar 家族、AES、分卷），压缩与解压是两个界面（#8）（#3④）。

## 2. 术语

完整定义见根目录 GLOSSARY.md；本文件中反复出现的缩写：

| 缩写 | 全称 | 说明 |
| --- | --- | --- |
| 作业 job | 一条解压或压缩任务 | 队列最小单位，状态见 §8（#10） |
| 卷组 | 一个压缩包的全部分卷 | 一组作业只占一个并发槽（#2⑧） |
| 首卷 | 编号最小的那一卷 | 只从首卷打开，不做换卷入口（#2③④） |
| 临时目录 TMP | base/.easyzip-tmp-jobid/ | 解压结果的暂存处，落点判定的唯一依据（#4①） |
| 单根 | 有效顶层只有一个目录 | 判定规则见 §6.8（#4②） |
| 落位 | 临时目录内容 rename 到目标目录 | 成功标志之一（#4）（#6①） |
| 试库 | 用密码库候选逐个验证 | 全局串行（#14⑪） |
| 等待密码 | 缺密码或密码全错的任务状态 | 可原位补密码（#14⑩） |
| 内容指纹 | 首卷字节数 + 首 1MB SHA-256 | 按包记忆密码与编码的键（#14㉕）（#12⑩） |
| 授权根 | 应用被允许读写的路径集合 | 由 fnOS 授权与请求级 ACL 共同决定（auth §1）（auth §8） |
| ACL | 请求级路径权限查询 | 读/写/删三字段，见 §11（#5）（auth §5.1） |
| 更新 | 通过 fpk 覆盖安装 | 不支持应用内热更新（v0.6.0 起） |

## 3. 范围与不做的事

取自地图 #1 的 Out of scope，属明确不做（不是待办）：

1. 不修改 fnOS 系统本体，不绕过平台权限模型（#1）。
2. 首发不做 arm64 包（#1）（#8）。
3. 不做桌面客户端（Windows/macOS 本地应用）（#1）。
4. 不做在线解压（服务端拉取远端包）（#1）。
5. 不以「与 FnSmartZIP 完全对等」为目标（#1）。
6. 不为抢占文件类型关联做兼容层（不劫持系统解压行为、不改默认打开方式）（#1）。

以下是「暂不规定」而非「不做」，见 §15：arm64 打包、多语言、断点续传、拖拽入队、引擎插件化、Docker/WebDAV 输入源、边解边删（#1）。

## 4. 平台与打包

### 4.1 已知项

| 项 | 取值 | 来源 |
| --- | --- | --- |
| 架构 | x86_64（amd64） | （#8） |
| 最低系统 | os_min_version 1.2.0401 | （#8） |
| 界面语言 | 简体中文 | （#8） |
| 网络面 | 只创建 unix socket，不监听 TCP | （#5）（auth §2.2）（devlink §0） |
| 网关前缀 | /app/easyzip | （devlink §0） |
| 程序目录 | 包 target 指向 /voln/@appcenter/easyzip | （devlink §0） |
| 数据目录 | 包 var 指向 /voln/@appdata/easyzip，即 $TRIM_PKGVAR | （devlink §0） |
| 启动模型 | 平台执行 cmd/main start；启动后轮询 socket 直到 healthz 就绪 | （#17） |
| 日志 | 主日志 var/logs/app.log；生命周期日志 /tmp/easyzip-lifecycle.log | （#11）（#17） |

### 4.2 打包（按 #9 调研方案，待该票关闭确认）

方案基线见 docs/research/2026-12-08-engine-packaging.md §1：三个引擎全部以自包含静态二进制进 fpk，Go 应用 CGO_ENABLED=0，libarchive 用子进程 bsdtar，不用 cgo 链接。

| 项 | 取值 | 依据 |
| --- | --- | --- |
| 7zz | 官方 7zzs 26.06 静态版，3,759,224 B，sha256 0b58a64e71eb…；不用动态 7zz（引入 glibc/libstdc++ 依赖） | packaging §2 |
| unrar | 源码编 7.23（unrarsrc-7.2.7）+ Zig musl 静态，660,984 B；不用官方二进制（动态 glibc，且包内许可是 40 天试用 EULA，禁止随包分发） | packaging §2.1 |
| bsdtar | libarchive 3.8.11 静态编，2,156,584 B，链 zlib 1.3.1 / bzip2 1.0.8 / lz4 1.10.0 / zstd 1.5.7（zstd 需 -DZSTD_DISABLE_ASM） | packaging §2 |
| 体积 | x64 三引擎合计 6,576,792 B ≈ 6.27 MiB | packaging §2 |
| 运行时依赖 | 三者都无 PT_INTERP / DT_NEEDED，Go 静态；fnOS 的 glibc 版本不是约束 | packaging §5.1 |
| 平台标识 | x64 fpk 用 platform=x86；arm64（首版不做）用 platform=arm，不用 platform=all | packaging §1 |
| 随包许可 | 7-Zip License.txt、unrar license.txt、libarchive COPYING，另加 zlib/bzip2/lz4/zstd/musl/Go 许可与 NOTICE.md（版本、来源 URL、sha256） | packaging §4 |
| 构建主机 | Windows 可全程完成：Go 交叉编译 + fnpack 1.3.4 Windows + Zig 重建引擎；打包后修可执行位 | packaging §1、§8.3 |

已拍板（维护者，2026-12-08）：

- 签名：不做。手工本地安装用 fnpack build --nosign，不申请证书、不上架应用中心；规格不写发布签名流程。
- bsdtar 不补 liblzma；.tar.xz 按 engine-matrix §8 路由给 7zz。
- 三个引擎二进制提交进仓库（x64 约 6.6 MB），升级时换文件并更新 vendor.lock.json。

已定（#17 收尾，v0.6.0 修订）：应用内热更新已移除，更新只通过 fpk 覆盖安装；安装/升级回调清空历史遗留的 `$TRIM_PKGVAR/versions/`、`current`、`previous`、`pending-update`、`rollback.json` 与热更前端 `www/`，保留 `users/` 与日志（§15 C10/C12）。

版本与变更记录：版本号按内容调整——大改动升主版本，小改动升次版本；每次打包前在 `CHANGELOG.md` 顶部追加条目（最新在前），构建脚本将其渲染进 fpk `manifest` 的 `desc`，并校验最新条目与 `manifest` 版本一致。

版本说明：unrar 的能力分析基于 7.30.2 源码（engine-matrix §1），实际随包二进制按 packaging 用 7.23 源码编（7.30 仍是 beta，没有对应源码包）；两者命令行面对本应用一致，逐项差异未核对。

### 4.3 进程与端口模型

单一 Go 服务进程，同时提供 HTTP（unix socket）与静态前端。任务在服务进程内执行，关闭页面不影响任务（#10 Q9）。进程中断只有三种原因：应用停止、NAS 重启或断电、进程崩溃（#10 Q9）。
## 5. 格式与引擎矩阵

三个引擎：7zz（7-Zip 26.06，源码 d3296e3）、unrar（分析基于 7.30.2 源码，随包二进制用 7.23，见 §4.2）、libarchive（master f647bd6 / bsdtar 3.8.9 为分析版，随包用 3.8.11 静态编）（engine-matrix §1）（packaging §2）。**注意**：笔记里所有「实测」跑在 Windows（7-Zip 25.00、代码页 936），Linux/fnOS 未复核（engine-matrix §1）；下表标 ⚠️ 的都在待真机复核清单里（engine-matrix §9）。

### 5.1 解压能力

| 格式 | 7zz | unrar | libarchive | 默认顺序 |
| --- | --- | --- | --- | --- |
| 7z（无内容加密） | 是 | 否 | 是 | 7zz → libarchive |
| 7z（内容加密 / 头部加密） | 是 | 否 | 否 | 7zz，不回退 |
| zip、zipx（bzip2/LZMA/PPMd/Zstd/XZ） | 是 | 否 | 是 | 7zz → libarchive |
| zipx（Deflate64） | 是 | 否 | 否 | 7zz |
| rar（RAR4）、rar5 | 是 | 是 | 是 | 加密→7zz；非加密→unrar → 7zz |
| tar、tar.gz/.tgz、tar.bz2、tar.xz | 是 | 否 | 是 | 7zz → libarchive |
| tar.zst / .tzst | ⚠️ 可能要解两层 | 否 | 是（一步） | libarchive → 7zz 两层 |
| tar.lz4 | 否 | 否 | 是（需 liblz4） | Go 原生 → libarchive |
| gz / bz2 / xz 裸流 | 是 | 否 | 是 | 7zz |
| zst 裸流 | 是（只读） | 否 | 是 | 7zz → Go 原生 |
| lz4 裸流 | 否 | 否 | 是（需 liblz4） | Go 原生 → libarchive |
| br 裸流 / tar.br | 否 | 否 | 视构建而定 | Go 原生 |
| gpg / pgp / asc（OpenPGP 口令加密） | 否 | 否 | 是（口令；公钥加密需私钥，首版不支持） | Go 原生 openpgp；解密后若仍是压缩包则继续解 |
| cab / iso / lzh / cpio / rpm / deb / xar | 是 | 否 | 是 | 7zz → libarchive |
| arj | 是 | 否 | 否 | 7zz |
| 数字卷 .001（含 .7z.001、.zip.001） | 是 | 否 | 否（Seek error） | 7zz |
| .part1.rar / .part01.rar | 是 | 是 | 未实测 | unrar → 7zz |
| .rar + .r00 | 是 | 是 | 未实测 | unrar → 7zz |

依据：engine-matrix §2；默认顺序见 engine-matrix §8。wim 三方里只有 7zz 能解（engine-matrix §2）。

T10 起 Go 原生库可读 zst/lz4/br 与 tar.lz4/tar.br：lz4 家族不再依赖随包 libarchive 是否编入 liblz4；br/tar.br 只有 Go 原生能读。原生读取只按表中的顺序参与，不在运行时猜「哪个先成功算哪个」。

GPG 支持口令（对称）加密的 `.gpg/.pgp/.asc`，含 ASCII armor；解密到临时文件后按内层扩展名交给同一条引擎链继续处理，单个文件则直接落到目标目录。公钥加密文件在没有私钥时返回 `PASSWORD_REQUIRED`，不作猜测。

三条硬约束：

1. **加密包不交给 libarchive**：它遇加密条目会先落一个 0 字节文件再报错，调用方必须按退出码清理（engine-matrix §4）（#14⑯）。
2. **RAR5 优先 7zz**：unrar 在 RAR5 上遇非法 UTF-8 名会截断，7zz 用 PUA 往返保住原始字节（engine-matrix §6）（encoding §6.1）（#13）。RAR4 才优先 unrar。
3. **不传 -mcp**：Linux 下 7zz 的 -mcp 不生效，对 7z/RAR5 传了会整次打开失败（E_INVALIDARG）（#7）（#13）（encoding §6.1）。

### 5.2 压缩能力

| 格式 | 7zz | libarchive | 加密 | 分卷 |
| --- | --- | --- | --- | --- |
| 7z | 是 | 是（无加密） | AES-256；-mhe 仅 7zz | -v 是 |
| zip | 是 | 是 | AES-128/256 双方可写 | -v 是（产出仍按 .001 族） |
| tar / tar.gz / tar.bz2 / tar.xz | 是 | 是 | 否 | 否 |
| tar.zst | 否（26.06 仍不能建） | 是 | 否 | 否 |
| tar.lz4 / zst / lz4 | 否 | 是 | 否 | 否 |
| wim | 是 | 否 | － | 否 |
| iso9660 / xar / cpio / ar | 否 | 是 | － | 否 |
| rar | 否 | 否 | － | 否 |

依据：engine-matrix §3。任何引擎都不能写 rar；分卷只由 7zz 的 -v 产出，zip 分卷同样是 .001，不产 .z01（engine-matrix §3）。

首版压缩界面只暴露 7z / zip / tar / tar.gz / tar.zst 五种（#3④）；其余引擎能力是否暴露见 §15。

### 5.3 参数约束

| 约束 | 内容 | 来源 |
| --- | --- | --- |
| 覆盖模式 | 解压统一 -aou（重命名不覆盖）；目标目录冲突由应用层加序号，不靠引擎 | （#4④）（z100-src §2.2） |
| 线程 | -mmt=on | （z100-src §2.2） |
| 进度 | 7zz 用 -bsp1；没有进度源时不伪造 | （#10 Q9）（fnsmart §2.2） |
| 密码 | 解压/列表/测试不传 -p，由引擎提示后从 stdin 读；压缩用裸 -p 触发提示、密码仍走 stdin；密码永不进 argv | （#14㉖）（fnsmart §2.3）（ADR 0007） |
| 预检 | 命中候选先 7zz t 单条目，再整套解压 | （#8）（#14⑮） |
| 子进程环境 | 清洗后只留 PATH/HOME/TMPDIR/TEMP/TMP/LANG/LC_ALL/SYSTEMROOT/WINDIR；独立进程组 | （z100-src §2.2） |
| 取消 | 向进程组发 SIGTERM，3 秒后 SIGKILL | （#10 Q4）（z100-src §2.2） |
| 两段式 | .tar.gz/.tgz/.tar.bz2/.tar.xz 连解两遍，中间 .tar 不进结果 | （#4③） |

## 6. 解压流水线

### 6.1 步骤总览

| 步 | 名称 | 可阻塞 | 关键产出 |
| --- | --- | --- | --- |
| R0 | 入队与归组 | 否（同步拒绝） | 作业记录 + 卷组成员快照 |
| R1 | 选引擎与会话准备 | 否 | 引擎命令契约、是否需拼接 |
| R2 | 密码探针 / 试库 | 是（waiting_password） | 可用密码，或等待用户 |
| R3 | 空间预检 | 否 | 通过或 DISK_FULL |
| R4 | 解压到临时目录 | 是（占并发槽） | 临时目录内的原始字节结果 |
| R5 | 编码探测与重命名 | 否 | 修好的文件名 |
| R6 | 智能落位 | 否 | base 下的最终结果 |
| R7 | 删源 | 否 | 源卷组删除或保留 + 告警 |

R2 失败不丢作业：补密码后从 R1 重新开始，jobId 与队列位置不变，先清上次临时目录（#14㉑）。R0–R1 的归组结果全程复用（#2）。

### 6.2 R0 入队与归组

| 规则 | 内容 | 来源 |
| --- | --- | --- |
| 成组条件 | 同目录 + 同包名主干 + 已知分卷族；只在本目录找，不递归；跨目录成员按「缺卷」处理 | （#2①） |
| 只选中间卷 | 自动补齐同组全部卷，收成一条任务 | （#2②） |
| 缺首卷 | 拒绝入队并说明缺哪一卷（编号最小者） | （#2③） |
| 缺中间卷 | 照常排队；入队时记下编号缺口（期望 N 卷、实际缺哪几号），失败时用它点名，见 §15 C1 | （#2③） |
| 已在队列 | 同组已在队列则跳过，提示「已在队列」 | （#2⑥） |
| 入队校验 | 只查文件存在、大小非零、编号连续性；不读包内清单 | （#2⑩） |
| 显示名 | 用包名，不用卷名 | （#2⑤） |
| 排序 | 按路径自然序（a2 在 a10 前），允许拖拽调整 | （#2⑦） |
| 并发 | 默认 2，可调 1–4；一组独占一槽，不按磁盘分组限流 | （#2⑧）（#10 Q3） |

包名主干判定（决定显示名与落位目录名）：先剥分卷标记（.001 / .z01 / .part01 / .r00 等），再剥压缩后缀，直到基名——a.7z.001、a.part01.rar、a.tar.gz 都得到 a（#4⑥）。

失败分支与用户可见结果：

| 情形 | 结果 |
| --- | --- |
| 文件不存在或大小为 0 | 拒绝入队，点名文件 |
| 缺首卷 | 拒绝入队：「缺少首卷 <文件>，无法解压」 |
| 缺中间卷 | 允许入队，入箱卡片标「卷组 3/4」；失败时若入队快照已有缺口就点名缺号，否则给合并文案（§15 C1） |
| 同组已在队列 | 跳过：「已在队列」 |

### 6.3 R1 分卷族识别、引擎选择与会话准备

六个命名族（由 #2① 的枚举展开）与各自的直开引擎：

| 族 | 形态示例 | 直开引擎 | 备注 |
| --- | --- | --- | --- |
| 1 通用数字卷 | name.001、name.002… | 7zz | 非 7z/zip 的格式也用这一族 |
| 2 7z 数字卷 | name.7z.001 | 7zz | 族 1 的子型 |
| 3 zip 数字卷 | name.zip.001 | 7zz | 族 1 的子型 |
| 4 zip 旧式卷 | name.zip 加 name.z01… | 7zz（解析 CVols，需 .zip 头卷）⚠️ 待实测 | 头卷必须是 .zip |
| 5 rar 数字卷 | name.part1.rar / name.part01.rar | unrar、7zz | libarchive 未实测 |
| 6 rar 旧式卷 | name.rar 加 name.r00… | unrar、7zz | libarchive 未实测 |

引擎开法只有四类（engine-matrix §5）：数字卷、zip 加 zXX、partN、r00。所以「六族」是命名面、「四类」是引擎面：实现按命名面识别，按引擎面选引擎。

选择规则：按 §5.1 的默认顺序逐个尝试；当前引擎不能直开该族时，仅在族允许的情况下拼接——.001 与 .z01 族可拼成单流，rar 卷不能拼（engine-matrix §5）。拼接只解决「引擎不认分卷」，不改变加密与编码处理，§5.1 三条硬约束照旧。

会话准备：

- 一律从首卷打开；重试也从首卷，不提供换卷入口（#2③④）。
- 子进程环境清洗、独立进程组（z100-src §2.2）。
- 命令形态：7zz x -o<临时目录> -y -aou -mmt=on -bsp1 <首卷>；有密码时不传 -p，7zz 提示后从 stdin 读；两段式追加第二次解压（z100-src §2.2）（#4③）（ADR 0007）。

### 6.4 R2 密码探针与试库

候选顺序（严格按序，命中即停）：

1. 本次任务上显式填的统一密码或单包密码（#19③）；
2. 该包已绑定的密码库条目（按内容指纹绑定）（#14㉕）；
3. 本用户最近命中的条目，lastHitAt 倒序，最多 20 条（#14⑨）；
4. 密码库其余条目，按库内顺序（#14⑨）。

是否启用 2–4 由解压页的「密码库自动尝试」开关决定，默认开、关闭后记住（`/api/prefs` 的 `tryVault`）。右侧分类 chips 可多选，只试所选分类（未分类条目按 `default` 处理）；全部不选即试整个密码库。显式密码始终先试（#14⑨）。

验证候选的两级做法：

| 级别 | 做法 | 用途 | 来源 |
| --- | --- | --- | --- |
| 头部探针 | 7zz l -slt（不传 -p，密码走 stdin），失败即否决 | 加密头的廉价判定 | （#14⑭）（ADR 0007） |
| 单条目测试 | 7zz t <首卷> <最小非空条目>（不传 -p，密码走 stdin），只测一条，命中才整套解压 | 其它场景 | （#8）（#14⑮）（ADR 0007） |

试库的并发与进度：

- 同一时刻只允许一个任务处于试库阶段，其余排队；解压阶段仍按并发跑（#14⑪）。试库不占解压槽（#10 Q3）。
- 进度文案「正在试 3/12：<条目名>」；按用户裁决显示当前候选明文；试库阶段可暂停（停止自动试，不是任务状态）与取消（#14⑫）（#10 Q2）。
- 已试候选集合只存内存，重启后重来（#14⑬）。

失败分支：

| 情形 | 结果 |
| --- | --- |
| 全库试完仍失败 | 转 waiting_password，文案「已试 N 个，均失败」，可手动输入或重试，不设次数上限（#14⑩） |
| 加密包同时命中密码错与数据损坏 | 文案「密码或数据错误」，给「换密码再试」「仍要解压」两个出口；不触发删源（#14⑲） |
| 非加密包数据错误 | 直接 CORRUPT，不试库（#14⑳） |
| 加密包 | 一律用 7zz 解（保 stdin 密码），不交 libarchive（#14⑯）；加密 RAR 也用 7zz（#14⑰） |

### 6.5 R3 空间预检

| 规则 | 内容 | 来源 |
| --- | --- | --- |
| 时机 | 启动时按需；入队不预检；加密包在密码可用后、建临时目录前 | （#10 Q5） |
| 算法 | 能廉价列目录的格式：条目总大小 + max(5%, 256MB) 余量，与 free 比较 | （#10 Q5） |
| 不足 | DISK_FULL，不创建临时目录 | （#10 Q5） |
| 例外 | tar.gz 等需顺带解压才能列大小的，跳过预检，靠 ENOSPC | （#10 Q5） |
| 强制 | 不允许空间不足强行开始 | （#10 Q5） |

### 6.6 R4 解压到临时目录

落点：<base>/.easyzip-tmp-<jobid>/，隐藏目录，与最终落点同目录同盘，保证落位可用 rename（#4①）。<base> 默认是压缩包所在目录；用户选「解压到＝指定目录」时，<base> 直接换成该目录（#19②）。

规则：

- 按原始字节落盘，不在解压阶段做名字或落点预判（#4①）。
- .tar.gz/.tgz/.tar.bz2/.tar.xz 在临时目录里连解两遍，中间 .tar 不留在结果中（#4③）。
- 解压期间有百分比就显示，没有就显示不确定进度 + 当前文件 + 已用时间，不伪造；速度与 ETA 只在百分比和字节都已知时显示（#10 Q9）。
- 30 分钟无进展（引擎进度与临时目录字节数都不动）判停滞：杀进程组、清临时目录、留源可重试（#10 Q6）。

退出码与归因：

| 引擎 | 码 | 含义 | 处理 |
| --- | --- | --- | --- |
| 7zz | 0 | 成功（包尾垃圾数据只打 WARNINGS，仍退出 0） | 进 R5（delete §1.1） |
| 7zz | 1 | 警告（解压分支实际不返回，见 delete §1.1） | 按失败处理，不删源（#6①） |
| 7zz | 2 | 致命（旧版 3/4/5/6/9 已并入） | 失败，按 §13 归因 |
| 7zz | 7 / 8 / 255 | 命令行错 / 内存不足 / 中断 | 失败；255 视为取消（delete §1.1） |
| unrar | 0 | 成功 | 进 R5 |
| unrar | 1 / 6 | 非致命（缺卷常见）/ 文件打开错 | 失败；缺卷常伴随部分文件已解出，仍按失败并保留源（#6）（delete §2.2） |
| unrar | 2 / 3 | 致命 / 校验错（默认删坏文件） | 失败（delete §2.1 §2.3） |
| unrar | 11 | 密码错 | PASSWORD_WRONG（delete §2.1） |

失败分支与用户可见结果：

| 情形 | 结果 |
| --- | --- |
| 密码类 | 转 waiting_password，保留 jobId 与队列位置（#14⑩㉑） |
| 缺卷 | 失败；引擎输出无法区分缺卷与损坏（§15 C1），有入队缺口快照才点名，否则合并文案（delete §6） |
| 包损坏 | CORRUPT，说明可能原因（不完整、非压缩包、加密头无法识别）（#14⑱） |
| 权限不足 | PATH_NOT_AUTHORIZED / ACL_DENIED，403（z100-src §1.4） |
| 磁盘满 | DISK_FULL，507（z100-src §1.4） |
| 不支持格式 | UNSUPPORTED_FORMAT，415（z100-src §1.4） |
| 取消 | cancelled；删临时目录，源保留（#4⑧）（#10 Q4） |

清理契约：失败或取消一律删本次任务的临时目录（#4⑧）；libarchive 的 0 字节残留按退出码一并清掉（engine-matrix §4）；只清理本次任务自己创建的输出，不碰用户既有文件（delete §6）。

### 6.7 R5 编码探测与重命名

七档候选（#12②）：UTF-8（等价于不动）、GB18030（含 GBK 双字节与四字节区）、Big5、CP932、CP949、CP1252、CP437。GB18030 的四字节区必须用完整解码器，不能当 GBK（#13）。

触发前提：默认开，但只处理名字不是合法 UTF-8 的条目；合法 UTF-8 一律不动（#12①）。

打分沿用 100zip 的 isPlausible 思路（排除 RuneError、控制字符、PUA；只认汉字、假名、谚文、拉丁、数字、标点、空白）（#12③）：

| 置信度 | 动作 | 界面 |
| --- | --- | --- |
| ≥ 0.7 | 自动改名 | 徽标「Big5·已修复」一类 |
| 0.5–0.7 | 不改名 | 徽标「疑似 GB18030」 |
| < 0.5 | 当正常，不动 | 不显示徽标 |

平票处理：用包名主干 + 条目名联合投票；仍平票则按 GB18030 > Big5 > CP932 > CP949 > CP1252 > CP437（#12④）。

执行位置与依据：在临时目录内、对磁盘上的原始字节采样打分并重命名，然后才判单根、才落位（#12⑤）。列表与预览返回的名字可能与落盘名不同，不能把列表名当作重命名输入（encoding §6.4）。目录名与文件名一起改，最终落位目录名用修复后的名字（#12⑥）。tar 两段式只判一次（#12⑭）。

日志：每次改名写一条映射（原名→新名，原始字节以转义或 base64 呈现），日志不脱敏（#12①⑤）。

手动指定编码：跳过自动检测、按所选编码强制解释；某条名字解释不了就保留原始字节并记日志，不中断解压、不算失败（#12⑧）。手动选择按包记住，键与密码记忆共用内容指纹（#12⑩）（#14㉕）。

补救入口：任务完成后提供「重新识别并重命名」，先 dry-run 列出前 200 条 + 总数，确认后执行；置信度 < 0.7 直接拒绝并提示「看起来不像乱码」；范围限该任务的目标目录（#12⑨）；接口见 §9.2 的 `/api/jobs/{id}/encoding`。

接口字段（列表与预览）：nameRaw（base64 原始字节）、nameDisplay、encodingDetected、confidence、needsFix、encodingManual（#12⑮）。

失败分支：改名失败不阻止删源，删源仍按 §6.9 三条件判定，改名失败单独告警（#12⑬）；重命名冲突按 §6.8 加 (2)（#12⑭）；超长名跳过并记日志（#12⑭）。

### 6.8 R6 智能落位

单根判定（在临时目录内、去掉垃圾项之后判定）：

1. 垃圾项：.DS_Store、._*、__MACOSX/、Thumbs.db、desktop.ini；判定时忽略，落位时丢弃（#4②）。
2. 有效顶层恰好一个目录且没有其他顶层文件 → 单根，该目录记为 X（#4②）。
3. 顶层只要有文件，或有多个目录 → 非单根（#4②⑦）。
4. 过滤垃圾项后有效条目为 0 的空包 → 判失败，不建目录、不落位（#4⑦）。

落点公式（<base> 见 §6.6）：

| 智能解压 | 判定 | 落点 |
| --- | --- | --- |
| 开 | 单根 X | <base>/X/... |
| 开 | 非单根 | <base>/<包名>/... |
| 关 | 不判定 | <base>/<包名>/... |

<包名> 由 §6.2 的剥名规则得到（#4⑥）。三种情形下若目标已存在，自动加序号 X (2)、X (3)…，不合并、不覆盖、不弹窗（#4④）。关闭智能解压时一律建 <包名>/，即使包内是单根也不剥这一层（#4⑤）。

落位动作：把临时目录里的结果 rename 到 <base> 下的最终路径；临时目录建在 <base> 下，因此是同盘 rename（#4①）。落位成功是删源的必要条件之一（#6①）。

### 6.9 R7 删源

删除只在以下三件事同时成立后发生（#6④）：

1. 引擎退出码为 0（#6①）；
2. 落位（rename）完成（#6①）；
3. 卷组成员快照逐个 stat 核对 dev + ino + size + mtime 一致（#6③）。

附加门槛：

- 落位前统计临时目录里实际写出的非目录文件数 > 0；只有目录的包解压成功并按 §6.8 落位，但保留源并提示「包内只有目录，未删除源文件」（#6②）。这条针对「退出 0 但少文件」：7z 的 -aos 覆盖跳过会 exit 0 且 Files: 0（#6，正文补记）。
- 解压前查 checkUserACL 的 deletable；为 false 时提前提示「本次不会删除源（无删除权限）」，但仍允许解压（#6⑤）（#5）。
- 每个卷文件单独查 deletable（delete §4）。
- 只删入队时识别出的组成员快照；组外文件（.par2、说明、截图）一律不动（#6③）。

失败分支：

| 情形 | 结果 |
| --- | --- |
| 退出码非 0（含 1） | 不删源，任务按失败处理（#6①） |
| stat 对不上（被替换或改动） | 跳过该文件并告警（#6③） |
| 文件已不存在（ENOENT） | 视为已达成，不算失败（#6③⑤） |
| 部分成功 | 记录「已删除 3/5 个文件，2 个失败：<原因>」（#6⑤） |
| 删除失败 | 任务仍算完成；源未删是独立告警，不自动重试，提供手动「重试删除」（#6⑤） |

「重试删除」走 `POST /api/jobs/{id}/delete-source`，只按入队快照核对后重删；快照只在进程内存里，重启后失效返回 409，需重新解压（§9.2）。

开关与交互：默认关；解压页与批量作用域各一个开关（#6⑥）（#19④）；勾选时弹一次危险确认，写明「将删除整组分卷（N 个文件，约 X GB），不可恢复」与「失败或带警告的任务不会删除源」；不做逐任务弹窗；设置里不提供「全局默认开」（#6⑥）。

回收站：fnOS 无回收站、无删除 API，删除只能 os.Remove，不可撤销（delete §4）（#6⑦）。应用自带回收站不做（§15 C8），删除仍不可撤销。

## 7. 压缩功能

### 7.1 功能面（对齐 100zip）

| 能力 | 规则 | 来源 |
| --- | --- | --- |
| 来源 | 可加多个文件或文件夹；支持「每个来源单独打包」 | （#3④） |
| 格式 | 首版 12 种，对齐 100zip：7z / zip / tar / gz / bz2 / xz / tar.zst / tar.lz4 / tar.br / zst / lz4 / br；7zz 负责 7z/zip/tar 家族，Go 原生库负责 zst/lz4/br | （#8）（z100-src §2.2） |
| 压缩级别 | -mx 0–9；移动端呈现为 存储/标准/极限 三段 | （z100-src §2.2）（#18） |
| 高级参数 | 字典、固实只对 7z；7z 的 Deflate 参数映射到 LZMA2，zip 的 LZMA2 映射到 Deflate；其余格式忽略分卷 | （z100-src §8.6） |
| 加密 | 7z 用 AES-256（只有 7zz 能写加密 7z）；zip AES-128/256；密码走 stdin（裸 -p 触发提示）；设密码二次确认 | （#7）（engine-matrix §3）（z100-src §8.6）（#14㉖） |
| 文件名加密 | -mhe 只有 7zz 支持，首版置灰占位，不提供 | （#3④）（#7）（engine-matrix §3） |
| 分卷 | 只有 7z 与 zip，-v 产出 .001 族；其它格式传正值返回 400 `SPLIT_UNSUPPORTED` | （engine-matrix §3）（z100-src §8.6）（§9.2.2） |
| 压缩后校验 | 「完成后测试完整性」开关，命中则跑 7zz t | （#3④）（z100-src §2.2） |
| 成功后删除源 | 原型里置灰占位，首版不启用 | （#3④） |

压缩端与解压端共用同一个密码库，条目两边都能选（#14②）。

### 7.2 zip 文件名编码

默认：写 UTF-8 文件名并置 UTF-8 标志；7zz 写 zip 时一律如此（engine-matrix §6）。「兼容模式」是高级选项，可按 CP437 或 GBK 写，默认关（#12⑫）。兼容模式生成、再被本应用解压时不保证回环：解压侧仍按 §13 的自动检测处理，可能判「疑似」并要求手动指定编码；该组合不作为验收项（§15 C8）。

### 7.3 并发、进度与取消

- 槽位：压缩作业与解压作业共用同一个全局并发池（默认 2，可调 1–4，仅管理员可改）；一个压缩作业占一槽，槽位覆盖「压缩 → 可选完整性校验」（§15 C7）。
- 排队：与解压共用每用户顺序队列；不参与「试库不占槽」的例外。
- 进度：7zz 驱动的格式统一加 `-bsp1 -bb1` 取百分比；Go 原生库（zst/lz4/br）按「已写入字节 / 预估总字节」给百分比；`7zz t` 校验阶段显示不确定进度加已用时间（#10 Q9）。
- 取消：与解压同规则（SIGTERM 进程组 → 3 秒 → SIGKILL）；产物写临时名 `<目标名>.easyzip-part`，成功后原子 rename，取消或失败只删本次新建的临时文件（§15 C9）。
- 压缩端 12 种格式按 §7.1 定案；tar.lz4 / tar.br 依赖 Go 原生库（z100-src §2.2），不依赖 bsdtar 的 lz4/brotli 支持。

## 8. 任务模型

### 8.1 已定事实

状态只有七个：queued、running、waiting_password、cancelling、done、failed、cancelled（#10 Q14）。`INTERRUPTED`、`STALLED`、`DISK_FULL`、`MISSING_VOLUME`、`PASSWORD_WRONG`、`CORRUPT` 都不是独立状态，而是 `failed` 的 `error.code`；删源失败或中断是 `done` 的 `warnings[]`（#10 Q14）（#6⑤）。

| 维度 | 已定内容 | 来源 |
| --- | --- | --- |
| 并发 | 全局默认 2，可调 1–4；所有用户共享；1–4 仅管理员可改 | （#10 Q3）（#8）（#3⑥） |
| 槽位 | 一个卷组独占一槽；槽位覆盖「解压 → 落位 → 删源」全过程 | （#2⑧）（#10 Q3） |
| 排队 | 按用户轮转；waiting_password 与试库不占解压槽；密码到位回原位置不插队 | （#10 Q3） |
| 取消 | queued、等待密码、试库中：立即 cancelled；解压中：向进程组 SIGTERM，3 秒后 SIGKILL，cancelling 转 cancelled；删临时目录、源保留；解压退出 0 之后（落位、删源阶段）取消按钮禁用 | （#10 Q4） |
| 暂停 | 首版不做暂停与继续，只有取消加重试 | （#10 Q2） |
| 重启恢复 | queued 按序自动继续；running 判失败（INTERRUPTED）并清临时目录，不自动重跑；waiting_password 保留但试过集合清零，恢复后重新要密码；分阶段收敛见 §8.2 | （#10 Q1 Q10） |
| 进度 | 有百分比就显示，不伪造；运行中进度不持久化；UI 轮询 1–2 秒 | （#10 Q9） |
| 超时 | 不设总超时；30 分钟无进展判停滞并终止 | （#10 Q6） |
| 隔离 | 任务表全局一份（含 owner_uid）；普通用户只看和取消自己的；管理员看全部、可取消任意；详情路径只对 owner 与 admin | （#10 Q8） |
| 界面关闭 | 不影响任务（任务在 Go 服务进程内） | （#10 Q9） |

### 8.2 崩溃恢复、重试与历史（#10 第二轮已定）

任务落盘时记 `phase`：`extracting`（引擎运行）→ `extracted`（引擎退出 0、临时目录已生成）→ `landing`（临时目录到最终路径的原子 rename）→ `landed`（最终路径已存在）→ `deleting`（删源，可选）。重启只认磁盘上的 phase，不猜进程状态。

| 重启时 phase | 收敛动作 |
| --- | --- |
| queued | 按该用户 order 重新入队，自动继续（#10 Q1） |
| extracting | 判 failed + `INTERRUPTED`，清本 job 的临时目录，源保留，不自动重跑 |
| extracted | 不重解压；临时目录存在且非空则重做 landing；否则 failed + `INTERRUPTED` 并清临时 |
| landing | 最终路径已存在且非空 → 记 landed；否则临时目录仍在 → 重试原子 rename；两者都没有 → failed + `INTERRUPTED` |
| landed | 最终目录不动；删源未完成 → done + warning `SOURCE_DELETE_INTERRUPTED`，不自动续删 |
| deleting | done + warning `SOURCE_DELETE_INTERRUPTED`，不自动续删，已删清单按 §6.9 记录 |
| cancelling | 判 cancelled，清临时，源保留，不自动重跑 |
| waiting_password | 保留任务与队列位置，试过集合清零，重新要密码（#10 Q1） |

SIGKILL、断电、OOM、进程崩溃都走同一张表，区别只在有没有来得及写下一个 phase。清理只针对任务元数据里登记为属于该 job 的临时目录；绝不扫描或删除未知的 `.easyzip-tmp-*`，永不自动删除最终输出目录（#10 Q10）。

压缩任务不落盘密码：重启后 queued 的加密压缩任务不能安全续跑（继续会产出未加密包），按 failed + `PASSWORD_REQUIRED` 收敛，补密码后重试；running 的压缩任务判 `INTERRUPTED`，删除登记过的 `<目标>.easyzip-part` 及其 `.001…` 分卷。

重试（#10 Q12）：

- 手动重试复用同一 job id，清 error/warnings/进度，重置 queued 并放到该用户就绪队列队首；重试前按 §6.2 复核源组（存在、首卷、编号连续性）。
- 自动重试只覆盖临时 IO 与文件占用类错误（`EBUSY`/`EAGAIN`/`ENFILE`/`EMFILE`），延迟 2 秒、最多 1 次、从零解压。
- 损坏、缺卷、密码错、ENOSPC、ACL 拒绝、删源失败都不自动重试。
- `failed`/`cancelled`/`INTERRUPTED` 可手动重试；`done` 不提供重试，删源失败走 §6.9 的独立「重试删除」。

历史（#10 Q13）：每用户按结束时间保留最近 10000 条终态（done/failed/cancelled），只淘汰最旧的终态，不淘汰 queued/running/waiting_password/cancelling，不按时间过期；UI 50 条/页；用户可清自己的，管理员可清全部。存储按用户分片（§10.1），调度器启动时合并分片到内存。

排序（#10 Q3 末尾）：每用户一条 order；queued 与 waiting_password 可拖拽、running 固定、新任务追加；密码到位回原位、重试放队首；order 随任务表持久化。

### 8.3 状态迁移（事件 → 下一状态）

迁移只由调度器、取消接口、补密码接口、重试接口和进程退出触发；前端不能直接改 state（§8.1）。

| 当前 | 事件 | 下一状态 | 副作用 |
| --- | --- | --- | --- |
| queued | 获得槽位，且无需密码或密码已就绪 | running | 写 startedAt；建本 job 临时目录；解压作业 phase=extracting，压缩作业无 phase |
| queued | 需要密码且试库全败 | waiting_password | 不占槽；保留 jobId 与 order |
| queued | 源文件授权或路径检查失败 | failed | 写 endedAt 与 error.code；不碰归档与临时目录 |
| queued | 取消 | cancelled | 写 endedAt；无临时目录可清 |
| waiting_password | 补密码校验通过且获得槽位 | running | 清上次临时目录后从 R1 重来（§6.6）；回原 order，不插队；phase=extracting |
| waiting_password | 取消 | cancelled | 写 endedAt；无临时目录 |
| running | 引擎退出 0 且落位完成 | done | 写 endedAt；按 §6.9 记 warnings；phase=landed 或 deleting |
| running | 任何失败 | failed | 写 endedAt；写 error.code；清本 job 临时目录；源保留 |
| running | 运行中发现需要密码 | waiting_password | 释放槽位；清临时；保留 jobId 与 order；passwordTried 累加 |
| running | 取消 | cancelling | 向进程组 SIGTERM；3 秒后 SIGKILL（§8.1） |
| cancelling | 进程组已退出 | cancelled | 清临时；源保留；写 endedAt |
| failed | 手动重试 | queued | 清 error/warnings/progress；复用同一 id；放该用户队首；重试前复核源组（§8.2） |
| cancelled | 手动重试 | queued | 同上 |
| done | — | done | 终态；删源失败走 §6.9「重试删除」，不是状态迁移 |

解压 phase 子迁移与状态迁移分开记；失败时保留最后 phase 供 §8.2 判读。

| phase | 事件 | 下一 phase |
| --- | --- | --- |
| null | 开始解压 | extracting |
| extracting | 引擎退出 0 | extracted |
| extracted | 开始落位 | landing |
| landing | rename 成功 | landed |
| landed | deleteSource=false | 结束（state=done） |
| landed | deleteSource=true | deleting |
| deleting | 删除结束（成功或部分失败） | 结束（state=done；失败写 warnings） |

压缩作业不记 phase：state 由 queued → running → done/failed/cancelled，取消与失败按 §15 C9 只删本次 `.easyzip-part` 半成品。压缩作业在 running 中崩溃时按 §8.2 的 running 行收敛为 failed + `INTERRUPTED`，删除本次半成品，不自动重跑。

## 9. HTTP 接口契约

### 9.1 通用约定

- 通道：unix socket（§11），不监听 TCP（#5）。
- 响应包：成功 {ok: true, data}；失败 {ok: false, error: {code, message, hint, detail}}（z100-src §1.4）。
- 错误码到 HTTP 状态的映射见 §13（z100-src §1.4）。
- 无 SSE 与 WebSocket；前端轮询，间隔 1–2 秒（z100-src §1.5）（#10 Q9）。底座是 3 秒，本应用取 1–2 秒。
- 身份头只在 socket 监听器上解析（§11）。

### 9.2 已定端点

| 方法 | 路径 | 请求 | 响应 | 来源 |
| --- | --- | --- | --- | --- |
| GET | /healthz | － | 就绪状态 | （z100-src §1.4） |
| GET | /api/vault | － | 条目数组，password 为明文 | （#14④㉓） |
| POST | /api/vault | 条目字段 | 新建；密码重复返回 INVALID_REQUEST，条目 id 由服务端按时间戳加随机数生成 | （#14①㉓） |
| DELETE | /api/vault/{id} | － | 删除 | （#14㉓） |
| POST | /api/vault/delete | {ids[]} | 批量删除，返回实际删除数 deleted；不存在的 id 忽略 | （密码改进） |
| POST | /api/vault/category | {ids[], category} | 批量把条目分类改为 category（空值按 default），返回更新数 updated | （密码改进） |
| POST | /api/vault/import | JSON / CSV / TXT，≤ 10MB | 导入结果 {total, imported, skipped, importedIds?, needsCategory?, invalid?}；库内已有或文件内重复的「密码 + 分类」跳过，同一密码的不同分类可共存 | （#14⑥㉓㉗） |
| GET | /api/vault/export | － | 含全部条目字段（tags、note、时间与使用次数）的 JSON，含明文密码 | （#14⑥㉓） |
| POST | /api/jobs/password | {jobIds[], password, save} | 批量补密码；save 为真时写库，同一密码已存在则返回已有条目 | （#14㉔） |
| PATCH | /api/archives/encoding | 内容指纹键 + 所选编码内容指纹键 + encoding | 更新该包的编码记忆 | （#12⑮）（#12⑦） |
| GET | /api/jobs/{id}/encoding | encoding?（手动指定） | 补救入口 dry-run：前 200 条改名 + 总数；置信度 < 0.7 且非手动时 allowed=false | （#12⑨） |
| POST | /api/jobs/{id}/encoding | {encoding?, confirm:true} | 执行重新识别与重命名；范围限该任务目标目录；自动检测 < 0.7 拒绝 | （#12⑨） |
| GET | /api/jobs?state=&cursor=&limit=50 | － | 当前用户的任务列表；state 逗号分隔（如 queued,running），缺省全部；返回 §9.2.1 的 Job；管理员可加 scope=all | （#10 Q8 Q13） |
| POST | /api/jobs | extract：{items[], defaults}；compress：{sources[], dest, …}；字段见 §9.2.2 | 批量建解压作业返回 {jobs[], rejected[]}；压缩返回 {job} | （#2⑩）（#10） |
| GET | /api/jobs/{id} | － | Job 全量字段 + deleted[]（已删源清单） | （#10 Q8 Q10） |
| POST | /api/jobs/{id}/cancel | － | 取消；queued 与 waiting_password 立即，running 走 SIGTERM → 3 秒 → SIGKILL | （#10 Q4） |
| POST | /api/jobs/{id}/retry | － | 复用同一 id 重试并返回该 Job；不可重试的原因返回 409 | （#10 Q12） |
| POST | /api/jobs/{id}/delete-source | － | 删源失败后按入队快照手动重试；仅本人 done 解压任务，快照失效返回 409 | （#6⑤） |
| POST | /api/jobs/clear-finished | {scope?:"mine"} | 清空终态历史；scope=all 仅管理员 | （#10 Q13） |
| POST | /api/jobs/reorder | {order:[jobId,…]} | 只重排本人的 queued/waiting_password；含 running/终态 id 返回 409；返回重排后的列表 | （#10 Q3）（§8.1） |
| GET | /api/archives/entries | path、password?、encoding?、offset、limit | 条目列表，含 nameRaw 等六字段；条目序号是稳定句柄 | （#12⑮）（#10 Q9） |
| GET | /api/archives/preview | path、entryId、password?、maxBytes | 单条目内容预览，超限截断并标记 | （#3①③） |
| GET | /api/fs/list | path | 目录浏览，供应用内选目录 | （#19②） |
| GET | /api/fs/scan | path | 只扫第一层压缩包并归组，返回包与卷组快照 | （#8）（#2②） |
| POST | /api/fs/authorize | {paths[]} | 登记官方文件选择器返回的路径；平台 ACL 明确拒绝的进 rejected，返回 registered 与 accessibleFolders | （#61） |
| GET / PUT | /api/prefs | － / {smartExtract, deleteAfter, tryVault, tryVaultCategories, theme, defaultDir, encoding} | 记住的开关与外观；并发不在这里 | （#6⑥）（#14⑨）（#19④） |
| PUT | /api/admin/concurrency | {n:1..4} | 改全局并发；仅管理员 | （#10 Q3） |
| GET | /api/context | － | 当前 uid、isAdmin、授权目录、版本，供设置页与权限显隐 | （#5）（#17） |
| GET | /api/diagnostics | － | 诊断包下载，含不脱敏日志 | （#14⑤）（#11） |

密码库条目字段：{id, password, tags[], note, createdAt, updatedAt, lastUsedAt, useCount, source}；id 由服务端按「时间戳 + 随机数」生成并保证唯一；同一分类内密码不得重复，同一密码可存在于不同分类；条目上限 500；密码 ≤ 1024 字节；标签最多 20 个、不做层级，未填分类按 `default` 保存（#14①㉗）。`source` 为 `manual` 或 `import`；`lastUsedAt` 与 `useCount` 在试库命中、带密码读取列表/预览、任务成功使用该密码时更新。

导入格式（密码改进）：TXT 每行一个密码，空行与首尾空白跳过；JSON 支持一维字符串数组、`{category, list}` 分组对象（也可为分组数组）或带 password/category/tags/note 的条目对象；CSV 表头至少包含 `password`，可选 `category`、`note`、`tags`（`|` 或 `;` 分隔），空行跳过。条目名称与旧数据里的 name 字段忽略。未写分类的新条目保存为 `default`，导入结果以 `needsCategory` 为真时前端提示统一选择已有或新建分类（`POST /api/vault/category`）。

编码相关字段（列表与预览共用）：nameRaw、nameDisplay、encodingDetected、confidence、needsFix、encodingManual（#12⑮）。列表与预览按 §9.2 的 /api/archives/entries 与 /api/archives/preview 实现；条目序号是稳定句柄，重启或重新列表后按同一顺序重取，不缓存引擎句柄（#12⑮）。

#### 9.2.1 作业对象（Job）

列表与详情共用同一形状；列表给摘要（id、kind、state、phase、name、order、progress、error、warnings、createdAt、endedAt），详情给全量。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| id | string | 作业唯一 id，`j_` + 26 位 Crockford Base32（ULID，按时间可排）；创建后不变，重试仍是同一 id |
| ownerUid | int | 提交者 uid，来自 socket 身份头；只读，客户端不可指定 |
| kind | string | `extract` / `compress` |
| state | string | 七状态之一（§8.1） |
| phase | string\|null | 解压：`extracting` / `extracted` / `landing` / `landed` / `deleting`；压缩恒为 null；非运行态保留最后 phase 供恢复判断（§8.2） |
| name | string | 展示名；解压为包名（剥卷与后缀，§6.2），压缩为输出文件名 |
| source | string[] | 解压为入口卷及其余卷（按卷号排序）；压缩为来源路径数组 |
| dest | string\|null | 解压为最终落点（落位前为 null）；压缩为输出文件完整路径 |
| order | int | 每用户递增；queued/waiting_password 按它排序（§8.1 排序） |
| progress | object\|null | `{percent, bytesDone, bytesTotal, speedBps, etaSec}`；仅 running 有，其余为 null |
| currentFile | string\|null | 当前处理条目的相对路径；无可报时为 null |
| attempts | int | 已尝试次数；手动与自动重试都 +1 |
| error | object\|null | `{code, message, hint}`；仅 failed，code 见 §13.2 |
| warnings | array | `[{code, message}]`；done 可带（如 `SOURCE_DELETE_INTERRUPTED`） |
| volumes | object\|null | `{isVolume, first, total, missing[]}`；解压用，first 与 missing 都是卷号（整数）；非分卷包为 null |
| passwordTried | int | 本作业已试过的密码条数；不返回明文 |
| passwordConflict | bool | 仅 waiting_password：试库命中的密码在整套解压时仍报密码错，UI 显示「密码或数据错误」（§6.4） |
| deleted | string[] | 仅详情返回；已删源文件绝对路径清单（§6.9） |
| createdAt / startedAt / endedAt | ISO 8601 | startedAt 为首次离开 queued 的时间；endedAt 为进入终态的时间 |

#### 9.2.2 提交契约（POST /api/jobs）

**解压（批量）**

```json
{
  "kind": "extract",
  "items": [
    {"path": "/vol1/照片/a.7z.001"},
    {"path": "/vol1/电影/b.zip", "options": {"password": "x"}}
  ],
  "defaults": {
    "destMode": "here",
    "dest": null,
    "smartExtract": true,
    "overwrite": "rename",
    "encoding": "auto",
    "deleteSource": false,
    "tryVault": true,
    "vaultCategories": [],
    "password": null
  }
}
```

| 字段 | 说明 |
| --- | --- |
| items[] | 每项一个卷组入口，至少 1 项；顺序即入队顺序 |
| items[].path | 入口卷（首卷）绝对路径；不传中间卷。服务端按 §6.2 重新归组校验，不信任前端分组 |
| items[].options | 可选；只写该包覆盖 defaults 的键，空对象表示全继承 |
| defaults | 「全部 N 个」作用域的值；单包时等价于该包 options |
| defaults.destMode | `here`＝各包所在目录；`custom`＝用 dest 替换落点公式的 `<base>`（§6.6） |
| defaults.dest | `custom` 时必填；直接替换 `<base>`，不在其下再建 `<包名>/`（§12.7） |
| defaults.smartExtract | 默认 true；关时一律建 `<包名>/`（§6.8） |
| defaults.overwrite | 固定 `rename`，其它值 400；目标已存在自动加序号（§4④） |
| defaults.encoding | `auto` 或 §12.2 六档之一；手动选择即强制（§12.7） |
| defaults.deleteSource | 默认 false；服务端按 §6.9 复核 deletable 与五项条件，不满足时照常解压并告警 |
| defaults.tryVault | 默认 true；试库失败才转 waiting_password（§14） |
| defaults.vaultCategories | 自动试库限定分类；空数组表示整个密码库；未分类条目按 `default` 处理 |
| defaults.password | 统一密码；null 表示不预设，按 §14 的绑定 → 最近命中 → 库序尝试 |

规则：

- 整批一次 `checkUserACL`，覆盖全部 items 的源路径与每个 item 的最终 `<base>`；不得逐项放行（§9.3）。
- 服务端自行归组：缺首卷、组内缺号、路径不是压缩包、不能读、目标不能写 → 该项进 `rejected[]`，其余项照常入队。
- 已在 queued/running/waiting_password 的同组作业 → `rejected[]`，code `DUPLICATE_JOB`（§2）。
- 每项成功入队后获得新 order，追加在该用户队尾；返回顺序与 items 一致。
- 响应 200：`{"ok":true,"data":{"jobs":[{Job 摘要}],"rejected":[{"path","code","message"}]}}`；部分成功不报错，前端按 rejected 逐项提示。全部被拒也是 200，jobs 为空。

**压缩（单作业）**

```json
{
  "kind": "compress",
  "sources": ["/vol1/照片", "/vol1/说明.txt"],
  "dest": "/vol1/out/照片备份.7z",
  "format": "7z",
  "level": 5,
  "password": null,
  "splitSize": 0,
  "method": "lzma2",
  "solid": true,
  "dictionary": null,
  "testAfter": false,
  "deleteSource": false
}
```

| 字段 | 说明 |
| --- | --- |
| sources[] | 绝对路径，至少 1 项；文件夹递归打包。「每个来源单独打包」由前端拆成多次调用，本接口一次只建一个作业 |
| dest | 完整输出路径，含文件名与后缀；已存在按 §4④ 加序号，不覆盖 |
| format | §7.1 的 12 种之一 |
| level | `-mx` 0–9；UI 三档映射到具体数值 |
| password | 可选；走 stdin，不落日志（§14） |
| splitSize | 字节；0 表示不分卷；仅 7z/zip，其它格式传正值返回 400 `SPLIT_UNSUPPORTED` |
| method / solid / dictionary | 仅 7z 高级参数；其余格式忽略 |
| testAfter | true 时压缩完成后跑 `7zz t`，占同一槽（§7.3） |
| deleteSource | 首版固定 false；传 true 返回 400 |

响应 `{"ok":true,"data":{"job":{Job}}}`；压缩作业 phase 恒为 null，半成品与取消清理按 §15 C9。

**重排**：`POST /api/jobs/reorder`，body `{"order":["j_…","j_…"]}`。列出的 id 按新顺序排前，未列出的保持相对顺序排后；只能含本人 queued/waiting_password，出现 running、终态或他人 id 返回 409 `ORDER_FIXED`。成功返回 `{jobs:[…]}`。

**清历史**：`POST /api/jobs/clear-finished`，body `{"scope":"mine"}` 或 `{"scope":"all"}`；只删终态记录，queued/running/waiting_password 不动；all 仅管理员（§8.2）。返回 `{"removed": n}`。

### 9.3 实现约束

- 字段名可以增加，不得改名或删除；响应里未列出的字段，前端不得依赖。
- 分页：任务列表按「结束时间倒序 + job id」破平，游标是上一页最后一条的 (endedAt, id)；条目列表按条目序号分页。
- 压缩提交体在 POST /api/jobs 内按 kind 分支，不另开端点。
- 并发只在 PUT /api/admin/concurrency 改，普通用户能读、不能写。
- 诊断包、扫描、目录浏览同样走 §11.2 判定链：一次调用一次 checkUserACL，覆盖全部涉及路径。前端添加文件/目录优先调 `@trimjs/web-app` 的官方选择器，仅独立浏览器或 SDK 不可用时回落应用内目录浏览（#61）。
- WebSocket 当前不用；将来若用于推送，必须在 Upgrade 时取 UID（auth §2.4）。

## 10. 存储布局

### 10.1 路径与权限

所有用户私有数据放在 $TRIM_PKGVAR/users/<uid>/ 下，目录 0700（auth §6.2）（#5）。

| 路径 | 内容 | 权限 | 来源 |
| --- | --- | --- | --- |
| $TRIM_PKGVAR/users/<uid>/ | 该用户的私有根 | 0700 | （auth §6.2） |
| users/<uid>/vault.json | 密码库密文 | 0600 | （#14①） |
| users/<uid>/vault.key | AES-256-GCM 密钥（32 字节随机） | 0600 | （#14③） |
| users/<uid>/archive-meta.json | 按包记忆，两段：encoding（编码选择）与 passwords（内容指纹 → {entryId, lastHitAt}） | 0600 | （#12⑩）（#14㉕，合并见 §15 C3） |
| users/<uid>/jobs.json | 该用户任务分片：order、phase、终态记录，每条带 owner_uid | 0600 | （#10 Q8 Q13）（§15 C10） |
| var/logs/app.log | 主日志 | 平台默认 | （#11） |
| /tmp/easyzip-lifecycle.log | 生命周期脚本日志（启动、停止、就绪失败） | 平台默认 | （#17） |

archive-pass.json 与 archive-meta.json 已合并为一个文件（§15 C3）：只保留 archive-meta.json，两段在同一次原子替换里写入。

任务表按用户分片存放（§15 C10）：启动时读全部 users/*/jobs.json 合并到内存，写回按分片原子替换；不存在全局单一任务文件。

### 10.2 写入规则

- 小文件一律「临时文件 + rename」原子替换，0600，打开时 O_NOFOLLOW（auth §6.2）。
- 启动时校正 users/<uid>/ 权限为 0700（auth §6.2）。
- 密码库条目上限 500，密码在分类内唯一（「密码 + 分类」去重）在写入时校验，条目 id 由时间戳加随机数生成（#14①）。
- 任务表的 owner_uid 是唯一可见性依据；路径本身不参与可见性判断（#5）（#10 Q8）。

### 10.3 每用户隔离

隔离手段只有两条：网关在 socket 上注入的单值 uid，以及 users/<uid>/ 的目录归属；不使用环境变量快照做授权来源（#16）（auth §10）。owner_uid 只决定列表可见性，不替代 ACL（#5）。

## 11. 安全与多用户

### 11.1 信任边界

- 只有 unix socket 监听器上的身份头可信；若存在 TCP 监听，必须拒绝或强制单值，且**不得**采信其身份头（#5）（auth §2.2）。
- 头：X-Trim-Userid（十进制 uid）、X-Trim-Username（仅展示，绝不参与拼路径）、X-Trim-Isadmin（严格 true/false）（auth §2.1）。
- 校验：uid 必须匹配 ^[0-9]{1,10}$；三头同源（全有或全无）；Isadmin 只接受 true/false，其余按 false 记日志；socket 上无头直接 401，不降级为匿名（auth §2.4）。
- uid 永不来自 body 或 query（auth §5.4）。

### 11.2 判定链（每次文件操作）

1. 是否来自 socket 监听器（否则拒绝）。
2. 身份头是否合法、单值、同源（否则 401 / 400）。
3. 路径是否绝对、无 NUL、无 ..，realpath 是否落在授权根内。
4. 调 checkUserACL，按操作取字段：读、列、预览、下载查 readable；新建、覆盖、改名、解压目标查 writable；删除查 deletable；移动 = 源 deletable + 目标 writable（auth §5.1）（#5）。
5. 平台 ACL 明确拒绝一律 deny；平台接口不可用（未配置、调用失败或缺条目）时退回文件系统能力检查（读打开、写权限、父目录写权限），不得直接放行。不把「调用不抛错」当授权成功（auth §5.4）（auth §10）（#61）。
6. 批量操作每次调用 ACL 一次、覆盖全部路径（auth §5.4）。官方文件选择器返回的路径由 `POST /api/fs/authorize` 登记为授权根；平台明确拒绝的路径不登记（#61）。

删除查的是被删文件自身的 deletable，不是父目录的 writable；目录不存在时三字段全 false（auth §8）。

### 11.3 未验证项（#16）

#16 决定不做真机验证，三条未验证项按「答案不影响契约」处理：只在 unix socket 上信任 X-Trim-*；多值头返回 400；每次文件操作前调 checkUserACL。它们的差异只影响纵深防御厚度与授权撤销的即时体验，不影响判定成立（#16）。因此规格不因这三条待验证而留 TODO，但实现必须在代码里标出对应分支。

### 11.4 其它安全面

- 更新只通过 fpk 覆盖安装，应用不提供上传可执行文件或前端的入口（v0.6.0 起）。
- 密码：不进 argv（#14㉖）；落盘只有 vault.json 的 AES-256-GCM 密文；威胁模型只到「别的 NAS 用户」，root 不设防（#14③）。**日志与诊断包不脱敏**（#14⑤，2026-12-08 修订）——这是明确裁决，规格照登记，界面仍默认掩码。
- 子进程环境清洗，避免把身份头或 token 传进引擎（z100-src §2.2）。
- 信号只发给本任务创建的进程组（z100-src §2.2）（#10 Q4）。

## 12. UI 信息架构

版权式参照：docs/prototypes/ui-skeleton-v1.html（桌面 V1，票 #3 定版，含 #19 增量）与 docs/prototypes/ui-skeleton-mobile-v1.html（手机 A，票 #18）；只参照结构与信息层级，不复制实现代码。

### 12.1 全局

五个页面：解压、压缩、队列、密码、设置；底部五个图标 tab 常驻、当前页高亮，队列 tab 带进行中数量角标（#3⑦）。不设独立的批量页与任务页（#3②⑤）。任务一律并入队列页展示（#3⑤）。

**定版 V1 的五条硬约束（#3，桌面；手机 A 同构）**

1. **左箱右台**：左侧 300px 入箱常驻，右侧工作台；不把入箱折进弹层，不改成上下堆叠（V2 上箱下台不算数）。
2. **批量与单包同屏**：同一张入箱列表，勾 1 个是单包、勾多个是批量；选项区顶部用「当前包 / 全部 N 个」切换作用范围；不设独立批量页，不弹批量向导。
3. **预览默认折叠**：包内文件条默认收起，按钮留在条右侧（全选、反选、预览▾）；展开后才是左树右预览，不默认展开、不占首屏。
4. **压缩两栏**：左来源列表，右「压缩文件 / 加密与分卷 / 输出」三组；不改三步向导。
5. **任务并入队列**：不设任务页；队列页即任务页，筛选 chips 与任务卡都在这里，底部只有五个 tab。

不算数：手机 B 两步流（#18）、V2「上箱下台」变体（#3）。

### 12.2 解压页（桌面）

左箱右台：左侧 300px 常驻入箱，右侧工作台（#3①）。

| 区域 | 内容 | 来源 |
| --- | --- | --- |
| 入箱 | 全选、添加、清空；每包一行；分卷标「卷组 4/4」 | （#3①） |
| 包信息头 | 格式徽章、包名、路径、卷组、大小与项数、重读、移除 | （#3①） |
| 包内文件条 | 默认折叠；右侧全选、反选、预览▾；展开后左树右预览，树最高 250px 内滚动 | （#3①③） |
| 作用范围 | 顶部「当前包」/「全部 N 个」等宽分段，默认全部；混合态显示「混合」 | （#19①） |
| 解压到 | 二选一「各包所在目录（默认）」/「指定目录」；选指定目录出现路径输入与「选择…」 | （#19②） |
| 选项 | 智能解压开关、同名冲突（固定为自动加序号）、密码与密码库自动尝试（可多选分类）、文件名编码下拉、删源开关 | （#3①）（#12⑦）（#19③④） |
| 开始条 | sticky 贴底「开始解压（N）」，左侧摘要显示待解压数量、并发、落点 | （#3①）（#19⑥） |

「文件名编码」下拉是自动加六档（GB18030 / Big5 / CP932 / CP949 / CP1252 / CP437），入箱级与单包级都可用；预览顶栏同一个下拉，改完立即重算并作为解压依据（#12⑦）。手动选择即强制，徽标显示所选编码（#12⑧⑪）。

### 12.3 压缩页

两栏：左来源列表（添加文件、添加文件夹、清空、每个来源单独打包），右三组（#3④）：

1. 压缩文件：文件名与后缀、格式、压缩率、高级（折叠）；
2. 加密与分卷：密码、文件名加密（置灰占位）、分卷；
3. 输出：保存到 + 选择、完成后测试完整性、成功后删除源包（置灰占位）。

### 12.4 队列页

chips：全部、进行中、已完成、失败；任务卡含进度、速度、剩余、取消、重试、详情、日志；等待密码的任务在原位给输入框与继续按钮（#3⑤）。**不做暂停与继续**（#10 Q2）——原型上的暂停、继续按钮在本版删除或禁用。

### 12.5 设置页

两栏（#3⑥）：

- 左：常规（主题、最大并发 1–4、默认解压位置、默认开启智能解压、默认删除源包、默认文件名编码、密码库入口）、已授权目录。「中文文件名修复」开关语义作废，按 #12⑦ 的编码下拉实现（C6）。
- 右：关于（版本、运行环境、支持格式）、数据（队列与历史、清空已完成）。

### 12.5.1 密码页面

独立 tab，按密码而不是名称组织：

- 顶部搜索（密码、分类、备注、来源与时间）、导入模板、导入/导出；分类 chips 支持多选筛选，与来源筛选组合生效。
- 新增表单只需密码，分类与备注可选；密码以明文输入，提交前查重，已在库中则提示所在分类。
- 列表为完整明细表格：勾选、密码、分类（可切换）、备注、来源、使用次数、上次使用、创建时间、更新时间与操作；表头可点击排序；表格在卡片内独立滚动、表头吸顶，按可视区域虚拟渲染长列表且不影响全选，支持全选当前筛选、批量删除与批量改分类。
- 导入模板弹窗提供 JSON / CSV / TXT 模板下载；TXT 或未写分类的条目导入成功后弹出分类提示，可选已有分类或新建。
- 列表逐条明文展示密码，提供复制、删除与分类切换；分类留空或未分类统一显示为 `default`。
- 密码条目不再包含名称字段；内部唯一性由服务端按时间戳加随机数生成的 id 保障。

最大并发只有管理员可改（#10 Q3）。应用内热更新入口已移除，更新统一通过 fpk 覆盖安装。

### 12.6 移动端

只做窄屏 Web 版式，不做原生 App；解压页用 A 版式，一屏到底（#18）。自上而下：入箱横向滑动包卡（160px，右上勾选圈）→ 打开与扫描按钮行 → 当前包信息 → 包内文件条（132 项与预览▾）→ 选项区（密码行、作用范围行、解压到行、2×2 开关）→ 最近任务一条 → 贴底开始条（已选 N 个包、总容量、开始解压）（#18）（#19⑤）。预览为整页覆盖的树形列表，不做左右分栏。深色模式全局生效（#18）。不是 B 两步流（#18）。

### 12.7 关键交互

| 交互 | 规则 | 来源 |
| --- | --- | --- |
| 密码弹层 | 第一个包报缺密码或密码错时弹一次「本批还有 N 个包，密码将复用」，可勾「存入密码库」 | （#14⑦） |
| 试库进度 | 显示当前候选明文，可暂停（停止自动试）与取消 | （#14⑫） |
| 删源确认 | 勾选时弹一次，写明整组 N 个文件、约 X GB、不可恢复 | （#6⑥）（#19④） |
| 编码徽标 | 仅在需要时出现：已修复、手动所选编码、疑似某编码 | （#12⑪） |
| 落点提示 | 开始条与落点提示同步显示「各包所在目录」或指定路径 | （#19②⑥） |
| 作用范围 | 顶部「当前包 / 全部 N 个」等宽分段，默认全部；各包选项值不一致时显示「混合」，任一开关改动即写入全部并清除混合 | （#19①） |
| 统一密码 | 一次输入用于本次全部选中包；先试统一密码，失败再按 绑定 → 最近命中 → 库序，全部失败才转等待密码 | （#19③） |
| 指定目录 | 直接替换落点公式里的 <base>，不在其下再建 <包名>/；智能解压与序号规则不变 | （#19②） |
| 删源默认 | 默认关；勾选弹一次确认；仅成功且无警告的包删源，分卷整组删除 | （#6⑤⑥）（#19④） |

### 12.8 复核基准（给实施与复核）

- 产物：桌面 [ui-skeleton-v1.html](docs/prototypes/ui-skeleton-v1.html)，sha256 `19edc0751e9e7003bc65c16f55925e8ecef7225d4be15012cca86a466be710e5`；手机 [ui-skeleton-mobile-v1.html](docs/prototypes/ui-skeleton-mobile-v1.html)，sha256 `a7cf9a338f20c396361628fd0495177b17f2a2931628b275d8cafcbc2d5524a8`。
- 当时看的：桌面 1280×800（归档截图 1360×900），种子 3 个包共 4.6 GB，作用范围「全部」、落点「各包所在目录」；`?mixed=1` 看混合态。手机 390×844，同一组种子。
- 对照状态：解压空箱 / 三包入箱 / 预览展开 / 开始后进队列；手机 A 的空箱、列表、工作台、预览覆盖层。截图：[extract-v1-batch.png](docs/prototypes/shots/extract-v1-batch.png)、[extract-v1-batch-mixed.png](docs/prototypes/shots/extract-v1-batch-mixed.png)、[mobile-board-batch.png](docs/prototypes/shots/mobile-board-batch.png)。
- 不算数：手机 B 两步流；指定目录下再建 `<包名>/`；统一密码失败直接等待；用「应用到全部」勾选框承载作用域；手机混合态未单独出图（按 §12.7 同规则实现）。
- 还原标准：四屏结构与信息层级、选项行位置与顺序、开始条落点文案一致；不要求像素级。复核人：jeefyang。

## 13. 错误码与归因

### 13.1 归因顺序

引擎日志按固定顺序归因（fnsmart §5.1 的顺序参照，判据取自 #14⑱）：cancelled → password-required → wrong-password → missing-volume → permission → unsupported → data-error。带密码的任务里遇到 data error 或 crc failed 才归 PASSWORD_WRONG；无密码的任务直接归 CORRUPT（fnsmart §5.1）（#14⑳）。

### 13.2 错误码表

| 代码 | HTTP | 触发 | 界面文案 | 来源 |
| --- | --- | --- | --- | --- |
| PASSWORD_REQUIRED | 401 | 日志命中 Enter password、Cannot open encrypted archive | 「需要密码」+ 输入框 | （#14⑱）（z100-src §1.4） |
| PASSWORD_WRONG | 401 | Wrong password、Data Error、CRC failed 且本次带密码 | 「密码不正确，已试 N 个」 | （#14⑱） |
| CORRUPT | 422 | Unexpected end、Headers Error、Is not archive | 「压缩包损坏或格式不支持」 | （#14⑱）（z100-src §1.4） |
| MISSING_VOLUME | 422 | 引擎打印 Cannot find volume / Missing volume，或入队缺口快照非空 | 有快照：「缺少分卷（缺 <编号>）或包已损坏」；无快照：「缺少分卷或包已损坏」——见 §15 C1 | （#14⑱）（delete §6） |
| PATH_NOT_AUTHORIZED | 403 | 路径不在授权根内 | 「没有访问该目录的权限」 | （z100-src §1.4）（#5） |
| ACL_DENIED | 403 | checkUserACL 对应字段为 false | 「没有权限执行此操作」 | （z100-src §1.4）（#5） |
| DEST_NOT_WRITABLE | 403 | 目标目录不可写 | 「目标目录不可写」 | （z100-src §1.4） |
| PATH_NOT_FOUND | 404 | 路径不存在 | 「路径不存在」 | （z100-src §1.4） |
| JOB_NOT_FOUND | 404 | 作业不存在或不属于当前用户 | 「任务不存在」 | （z100-src §1.4）（#10 Q8） |
| UNSUPPORTED_FORMAT | 415 | 引擎矩阵无可用引擎 | 「不支持这种格式」 | （z100-src §1.4）（#7） |
| SPLIT_UNSUPPORTED | 400 | 分卷只支持 7z/zip，其它格式传了非零 splitSize | 「该格式不支持分卷」 | （§7.1）（§9.2.2） |
| DISK_FULL | 507 | 预检不足或 ENOSPC | 「磁盘空间不足」 | （z100-src §1.4）（#10 Q5） |
| JOB_CANCELLED | 409 | 作业已取消 | 「任务已取消」 | （z100-src §1.4）（#10 Q4） |
| INTERRUPTED | —（job.error） | 进程重启时 running 阶段被中断，无法按 phase 续做 | 「任务因应用重启而中断」 | （T9）（§8.2） |
| STALLED | —（job.error） | 30 分钟无任何阶段、进度、落点或删源进展 | 「任务长时间无进展，已终止」 | （T9）（§8.2） |
| JOB_STATE_CONFLICT | 409 | 当前状态不允许取消或重试（如已进入落位、终态重试） | 「当前状态不能执行该操作」 | （T8） |
| ORDER_FIXED | 409 | 重排包含 running、终态或他人作业 | 「只能调整排队中的任务」 | （#10 Q3） |
| DUPLICATE_JOB | —（rejected[]） | 同组已在 queued/running/waiting_password | 「已在队列」 | （#2⑥）（T8） |
| DEST_NOT_EMPTY | 422 | 目标已存在且策略禁止 | 本应用改用自动加序号，理论上不触发 | （z100-src §1.4）（#4④） |
| EXPANSION_LIMIT | 413 | 首版不设解压总量上限，本码保留、不触发 | 空间风险由磁盘预检提示承担 | （z100-src §1.4）（§15 C8） |
| AUTH_REQUIRED | 401 | 无身份头 | 「请从飞牛桌面打开本应用」 | （z100-src §1.4）（auth §2.4） |
| INVALID_REQUEST | 400 | 身份头重复或请求格式不合法 | 「请求格式不正确」 | （T3） |

归因失败（引擎输出不匹配任何已知模式）一律按 CORRUPT 处理并附原始日志入口，不猜（#14⑱）。

### 13.3 界面文案原则

文案不承诺做不到的事：引擎侧不声称「检测到缺卷」，因为 7z 格式与 zip .001 分卷下缺卷与真损坏在引擎输出上不可区分（delete §6）；只有我方入队编号快照能给出缺号，措辞写成「本地编号缺 X」，不写成引擎判定。区分「可重试」与「不可重试」：密码类、缺卷、权限、磁盘满给可操作出口；损坏给换包建议。

## 14. 验收清单

每条都能对应到票；实现完成时逐条勾。

### 14.1 入队与归组

- [x] 只选中间卷时，自动补齐同组全部卷并收成一条任务（#2②）。
- [x] 缺首卷拒绝入队，并说明缺哪一卷（#2③）。
- [x] 同组已在队列时跳过并提示「已在队列」（#2⑥）。
- [x] 排序为路径自然序，a2 在 a10 前（#2⑦）。
- [x] 入队不读包内清单，只查存在、非零、连续性（#2⑩）。
- [x] 缺号来自入队快照时失败详情点名缺号，快照连续时只给合并文案（§15 C1）。

### 14.2 解压与落位

- [x] 解压先落到 <base>/.easyzip-tmp-<jobid>/，完成才落位（#4①）。
- [x] 单根判定忽略五类垃圾项，落位时丢弃（#4②）。
- [x] 落点符合 §6.8 公式；关闭智能解压一律建 <包名>/（#4⑤）。
- [x] 同名冲突自动加 (2)，不合并、不覆盖、不弹窗（#4④）。
- [x] .tar.gz 等两段式只解出最终内容，中间 .tar 不留在结果中（#4③）。
- [x] 空包判失败且不建目录（#4⑦）。
- [x] 失败或取消删除临时目录并记录路径（#4⑧）。

### 14.3 密码

- [x] 候选顺序为 统一密码 → 绑定条目 → 最近 20 → 库序（#14⑨）（#19③）。
- [x] 头部探针与单条目测试两级验证，命中才整套解压（#14⑭⑮）。
- [x] 试库全局串行，不占解压槽（#14⑪）（#10 Q3）。
- [x] 全败转 waiting_password，显示「已试 N 个，均失败」（#14⑩）。
- [x] 密码不进 argv，走 stdin（#14㉖）。
- [x] 加密包不交给 libarchive（#14⑯）。
- [x] 加密 RAR 用 7zz，非加密 RAR 用 unrar（#14⑰）。
- [x] 密码库落盘 AES-256-GCM，接口回明文（#14③④）。
- [x] 重启后密码类进度不保留，重新要密码（#14㉒）（#10 Q1）。

### 14.4 编码

- [x] 只处理非合法 UTF-8 的名字（#12①）。
- [x] 七档候选与 0.7 / 0.5 阈值生效（#12②③）。
- [x] 平票按 GB18030 > Big5 > CP932 > CP949 > CP1252 > CP437（#12④）。
- [x] 以磁盘原始字节为输入，不依赖列表名（encoding §6.4）。
- [x] 手动选择即强制，解码失败保留原字节不中断（#12⑧）。
- [x] 改名写映射日志，日志不脱敏（#12①）。
- [x] 压缩端 zip 默认 UTF-8 标志，兼容模式默认关（#12⑫）。

### 14.5 删源

- [x] 只在退出码 0、落位完成、组成员 stat 一致后删除（#6④）。
- [x] 非目录文件数 > 0 才删；只有目录时保留源并提示（#6②）。
- [x] 只删组内快照，不动 .par2、说明、截图（#6③）。
- [x] 无删除权限时提前提示但仍允许解压（#6⑤）。
- [x] 删除失败算独立告警，提供手动「重试删除」（#6⑤）。
- [x] 默认关，勾选时弹一次危险确认（#6⑥）。

### 14.6 安全与存储

- [x] 只监听 unix socket（#5）。
- [x] 身份头仅由 socket 监听器解析并校验（auth §2.4）。
- [x] 每次文件操作前调 checkUserACL，失败一律 deny（#5）（auth §5.4）。
- [x] 用户数据在 users/<uid>/ 0700，文件 0600 且原子写（auth §6.2）。
- [x] 按包记忆只有 archive-meta.json 一个文件，encoding 与 passwords 两段同一次写入（§15 C3）。
- [x] 任务按 owner_uid 过滤，管理员可见全部（#10 Q8）。

### 14.7 任务与界面

- [x] 全局并发默认 2，可调 1–4，仅管理员可改（#8）（#10 Q3）。
- [x] 取消按 §8.1 的分阶段行为执行（#10 Q4）。
- [x] 无暂停与继续（#10 Q2）。
- [x] 五个页面与底部五 tab，无独立批量页（#3②⑦）。
- [x] 压缩格式下拉 12 种，与 §7.1 一致。
- [x] 编码下拉与预览共用一套选择（#12⑦）。
- [x] 移动端为 A 版式一屏到底（#18）。
- [x] 解压页作用范围「当前包 / 全部 N 个」，混合态显示「混合」，改动一次统一全部（#19①）。
- [x] 指定目录替换落点 <base>，不多建一层包名目录（#19②）。
- [x] 统一密码先试，失败再按绑定 → 最近命中 → 库序，全部失败才转等待密码（#19③）。
- [x] 删源默认关，勾选确认一次，仅成功且无警告的包删整组（#6）（#19④）。
- [x] 与 §12.8 的定版产物与对照状态一致（#3 / #18 / #19）。
- [x] 更新只通过 fpk 覆盖安装，应用内无热更新入口（v0.6.0 起）。

- [x] 崩溃后按 phase 收敛：extracting 判 INTERRUPTED 并清临时、extracted/landing 不重解压、landed/deleting 记 done + SOURCE_DELETE_INTERRUPTED（#10 Q10）。
- [x] 自动重试只覆盖临时 IO 与占用错误，延迟 2 秒、最多 1 次（#10 Q12）。
- [x] 每用户历史 10000 条、50 条/页，用户可清自己的、管理员可清全部（#10 Q13）。
- [x] 状态只有七种，其余是 error.code 或 warnings（#10 Q14）。
- [x] 作业、条目、扫描、偏好、诊断端点按 §9.2 表实现（§9.3）。
- [x] 压缩与解压共用并发池，压缩取消只删本次半成品（§15 C7/C9）。
- [x] 卸载保留 users/（§15 C10），安装/升级回调清理历史热更新遗留层。
## 15. 开放问题与票间矛盾

### 15.1 本版不做、延后与手动项

原 TODO(#9) 与 TODO(#10) 已在 2026-12-08 收口时全部落进正文（打包见 §4.2，任务模型见 §8.2、§9.2、§9.3），本表不再保留票级 TODO。

| 项 | 处置 | 依据 |
| --- | --- | --- |
| 应用自带回收站 | 不做；删除不可撤销，靠确认文案交代 | §15 C8（#6⑦） |
| EXPANSION_LIMIT 上限 | 不设，错误码保留、不触发 | §15 C8（#10 Q6） |
| 任务暂停与断点续传 | 不做 | §15 C5（#10 Q2） |
| arm64 打包与真机验证 | 首版只发 x64 | 地图 Not yet specified（#8） |
| 国际化 | 首版简中 | 地图 Not yet specified（#8） |
| 在线解压、Docker、原生移动端、WebDAV | 不做 | 地图 Out of scope |
| 真机未验证三项（伪造头、撤销即时、env 归属） | 不留实现 TODO，转维护者手动 | §11.3（#16） |

### 15.2 票间矛盾与裁决（2026-12-08 收口统一）

原则：同一事实被多张已关票写成不同结论时，按「后票覆盖前票、专门票覆盖概览票、范围票覆盖原型票」取一个，并在正文相应章节写明依据；不留下两套口径。

**C1 缺卷归因 —— 裁决：两级点名。** #2③ 要「解压报错时点名缺几号」，引擎侧做不到（delete §6：7z 与 zip .001 分卷的缺卷文案与真损坏不可区分）。但我们自己的 R0 编号快照知道期望几卷、实际缺哪几号。因此：入队快照有缺口时，失败详情写「本地编号缺 X」；快照连续仍失败时只给合并文案「缺少分卷或包已损坏」。引擎不替我们判定。已落实 §6.2、§13.2、§13.3。

**C2 拖拽持久化 —— 裁决：持久化。** #10 Q1 已定「历史与拖拽顺序持久化」，#2⑦ 又把持久化明确交给 #10；#10 末尾把它列回「未定」属遗留笔误。任务表随 jobs.json 落盘，拖拽序一并保存。§8.2 该 TODO 已删。

**C3 按包记忆的文件名 —— 裁决：只留 archive-meta.json。** #12 晚于 #14，且单文件一次原子替换避免两个写入者。两段：encoding 与 passwords（内容指纹 → {entryId, lastHitAt}）。§10.1 已合并。

**C4 压缩格式范围 —— 裁决：首版 12 种，对齐 100zip 全集。** #8 是范围票并明确「功能对齐 100zip」，用户也要求「功能上尽可能参考 100zip」；#3④ 的 7z/zip/tar/tar.gz/tar.zst 五种是原型简化。zst/lz4/br 用 Go 原生库（z100-src §2.2），不增加二进制。§7.1 已改。

**C5 暂停与继续 —— 裁决：按 #10 Q2，不做。** 界面票的按钮删除或禁用；原型文件未回改不影响规格。

**C6 编码入口形态 —— 裁决：按 #12⑦ 的文件名编码下拉。** 「中文文件名修复」开关语义作废；§12.2 已写。

**C7 并发作用域 —— 裁决：按 #10 Q3，全局并发 2、所有用户共享、按用户轮转。** 压缩作业与解压作业共用这一个池，压缩不参与试库的免槽例外；§8.1 与 §7.3 已写。

**C8 回收站与解压上限 —— 裁决：都不做硬承诺。** #6⑦ 把「是否做应用自带回收站」留待拍板；fnOS 无回收站、无删除 API，应用内回收站等于把用户文件挪进私有目录再定时清理，风险与收益不成比例，首版不做，删除仍不可撤销（§15.1）。EXPANSION_LIMIT 首版不设上限（个人使用，#10 Q6 也不设大包上限），错误码保留、不触发；空间风险由 §8.1 的磁盘预检与提示承担。已落实 §13.2、§15.1。

**C9 压缩取消的产物 —— 裁决：写临时名，取消即删本次产物。** 压缩输出先写 `<目标名>.easyzip-part`，成功后原子 rename 到目标名；取消或失败只删本次新建的临时文件，不碰同名已存在文件（目标已存在时按 §4④ 加序号，不会撞）。§7.3 已写。

**C10 任务存储与卸载 —— 裁决：按用户分片，卸载留数据。** 任务表放 users/<uid>/jobs.json（§10.1），调度器启动时合并到内存、写回按分片原子替换；进程重启后重载。卸载保留 users/ 下的密码库、按包记忆、历史——卸载重装不该丢密码；安装/升级回调清理历史热更新遗留的 versions/、current 与热更前端。

**C11 运行中进度 —— 裁决：不落盘。** 进度、速度、当前文件只在内存；重启后按 phase 收敛（§8.2），不试图恢复百分比，任务详情只显示终态与原因（#10 Q9）。

**C12 热更遗留的三条 —— 裁决：应用内热更新已移除（v0.6.0）。** #17 当时把三条留在“#15 定”：签名强度、fpk 升级与热更谁优先、前后端版本匹配。第一条按 #9 的维护者裁决不做签名（手动安装）；后两条随热更新入口一并作废。更新只通过 fpk 覆盖安装，安装/升级回调清理历史遗留的 `versions/`、`current` 与热更前端；包内前后端同版本发布，前端发现版本不一致时只提示重新加载，不提供切换入口。ADR 0005 已标记为 Superseded。

### 15.3 仍需真机复核的技术点

以下不阻塞契约，但实现前应复核（engine-matrix §9）（encoding §7）：.z01 族能否由 7zz 直开；libarchive 的 rar 多卷行为；7zz 解 tar.zst 是否要两层；zipx Deflate64；ZIP 加密包的中央目录可读性；unrar 静态链接体积；Go cgo 静态链接；fnOS 默认 locale；libarchive 是否带 liblz4 与 crypto；fnOS 上 7zz i 的基线输出。
