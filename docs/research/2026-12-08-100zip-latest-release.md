# 100zip 最新发布包（v0.5.29）对比笔记

- 日期：2026-12-08
- 对象：Alicace/100zip-releases 最新 release v0.5.29（x86_64 FPK）
- 基线：本地 .scratch/refs/100zip 的 v0.5.20 MIT 源码
- 方法：gh 下载 → 逐层解包 FPK / app.tgz → 静态读取 manifest、脚本、许可证、二进制字符串；前端资源不在包内，界面部分用官方截图、README、CHANGELOG 交叉验证
- 约束：未执行包内二进制；未修改 .scratch/refs/100zip 与 docs/research/2026-12-08-100zip-source.md

## 0. 结论摘要

1. 最新版是 v0.5.29，发布于 2026-12-04T06:07:24Z；仓库可见 6 个 release（v0.5.24–v0.5.29），每个都有 x86_64 与 arm64 FPK（v0.5.24 只有 x86_64）。证据：.scratch/refs/100zip-latest/releases-list.txt:1-6、releases.json。
2. 包内没有 app/www，也没有任何 .html/.js/.css；前端已内嵌进 bin/100zip 的加密 bundle。app.tgz 只有 19 个条目，全部列在 .scratch/refs/100zip-latest/app-tgz-files.txt:1-19。这是本次调研最重要的发现，也是“读前端源码”无法按原计划完成的原因。
3. 界面仍是单页应用 + 5 个底部浮动 tab：解压 / 压缩 / 批量 / 任务 / 设置。官方截图来自 v0.5.23（README.md:24 明确说截图未随版本更新），所以 0.5.29 的新交互只能从 changelog 与二进制字段推断。
4. v0.5.29 的实质变化集中在解压工作台：包内列表改为多级目录树，支持目录递归勾选、搜索、十万级条目虚拟滚动；新增“直接解压到目标根目录”（自动去掉公共父目录、关闭包名子目录）；修复设置页右栏在三端被裁切/被底栏遮挡。证据：version.json:5、screens/CHANGELOG.md:3-8、unpacked/manifest:16。
5. 请求契约的结构体字段里出现 root / stripRoot（旧源码的 root 只是 /api/scan 响应 map 的键，不是结构体 JSON tag），与“直接解压到根目录”语义吻合；另有 allowLarge、crossDir、ownerId、users、shared、signature_ok、suspectTail 等旧源码没有的 JSON 字段。证据：二进制 .go.type 偏移 0x181a106、0x181a1f9、0x1817459、0x181be0c、0x181adea 等；旧源码 grep 结果为 0。
6. 不能 fork 最新版：LICENSE.txt:5-21 明确写“v0.5.23 及以后”为专有许可，禁止修改、逆向、派生作品；技术上也没有源码，前端加密、后端符号/字符串混淆。唯一可合法 fork 的是 v0.5.20 的 MIT 源码（.scratch/refs/100zip/LICENSE:1），但它比最新版落后很多。

## 1. Release 清单与版本

gh release list 只返回 6 个 release，均为正式版（非 draft / prerelease）：

| Release | 发布时间（UTC） | x86_64 资产 | 大小（B） | arm64 资产 | 大小（B） |
|---|---|---|---|---|---|
| v0.5.29 | 2026-12-04T06:07:24Z | 100zip_0.5.29_x86_64.fpk | 14,192,123 | 100zip_0.5.29_arm64.fpk | 13,490,735 |
| v0.5.28 | 2026-12-04T05:47:51Z | 100zip_0.5.28_x86_64.fpk | 14,203,955 | 100zip_0.5.28_arm64.fpk | 13,424,472 |
| v0.5.27 | 2026-12-03T03:53:15Z | 100zip_0.5.27_x86_64.fpk | 14,095,905 | 100zip_0.5.27_arm64.fpk | 13,155,496 |
| v0.5.26 | 2026-12-02T10:13:47Z | 100zip_0.5.26_x86_64.fpk | 14,143,085 | 100zip_0.5.26_arm64.fpk | 13,185,996 |
| v0.5.25 | 2026-11-25T02:23:56Z | 100zip_0.5.25_x86_64.fpk | 13,605,076 | 100zip_0.5.25_arm64.fpk | 12,578,214 |
| v0.5.24 | 2026-11-24T09:35:51Z | 100zip_0.5.24_x86_64.fpk | 13,531,759 | — | — |

证据：.scratch/refs/100zip-latest/releases-list.txt:1-6（标签、Latest 标记、时间）；资产名与大小来自 gh api repos/Alicace/100zip-releases/releases 的解析结果（.scratch/refs/100zip-latest/releases.json）。v0.5.24 只有 x86_64，v0.5.25 起双架构。

选择 v0.5.29 作为“最新”的依据：它是 gh release list 的第一条且带 Latest；发布时间 2026-12-04T06:07:24Z，晚于 v0.5.28 的 05:47:51Z。下载到 .scratch/refs/100zip-latest/100zip_0.5.29_x86_64.fpk，大小与 release asset 一致（14,192,123 B）。

旧基线：.scratch/refs/100zip/version.json 为 v0.5.20，发布日期 2026-09-15；MIT 许可。

## 2. 包结构与 manifest

### 2.1 层级

FPK 顶层 23 个条目（.scratch/refs/100zip-latest/fpk-files.txt:1-23）：

    app.tgz
    cmd/{config_callback,config_init,install_callback,install_init,main,
         uninstall_callback,uninstall_init,upgrade_callback,upgrade_init}
    config/{privilege,resource}
    ICON.PNG, ICON_256.PNG
    manifest
    wizard/uninstall
    META-INF/{checksums.json,developer.crt,signature.json}

app.tgz 解开后 19 个条目（.scratch/refs/100zip-latest/app-tgz-files.txt:1-19）：

    LICENSE.txt
    THIRD_PARTY_LICENSES.txt
    bin/100zip                     # 28,627,068 B, ELF64 x86-64
    integrity.json
    ui/config
    ui/images/icon_256.png, icon_64.png
    vendor/7zip/linux-x64/7zzs     # 3,767,416 B
    vendor/7zip/linux-x64/{History.txt,License.txt}
    config/{privilege,resource}

关键结论：没有 app/www，没有 index.html、js/*.js、css/*.css，没有 Go 源码，也没有 source map。cmd/main:62 的注释直接写明“生产构建已内嵌加密 bundle，可选”；cmd/main:63-69 只在 $DEST/www 或 $DEST/app/www 存在时才设置 WWW；cmd/main:144-149 没有 --www 时照常启动。v0.5.24 的 changelog 也写明“前端混淆加密内嵌”（screens/CHANGELOG.md:40）。

因此本次无法像 v0.5.20 那样逐行读 app/www；下文的界面、API、存储键结论会明确区分“源码可见”“官方文案可见”“二进制字段推断”。

### 2.2 manifest 对比

| 字段 | v0.5.20（旧源码 manifest） | v0.5.29（unpacked/manifest） | 变化 |
|---|---|---|---|
| appname | 100zip（:1） | 100zip（:1） | 不变 |
| version | 0.5.20（:2） | 0.5.29（:2） | 升级 |
| display_name | 100解压（:3） | 100解压（:3） | 不变 |
| platform | x86（:5） | x86（:5） | 不变 |
| source | thirdparty（:6） | thirdparty（:6） | 不变 |
| maintainer / distributor | 100zip（旧 :7,:9） | Alicace（新 :7,:9） | 改为作者 GitHub 名 |
| os_min_version | 1.2.0401（旧 :11） | 1.2.0401（新 :11） | 不变 |
| desktop_uidir | ui（旧 :12） | ui（新 :12） | 不变 |
| desktop_applaunchname | 100zip.main（旧 :13） | 100zip.main（新 :13） | 不变 |
| micro_app | true（旧 :14） | true（新 :14） | 不变 |
| ctl_stop | true（旧 :15） | true（新 :15） | 不变 |
| checksum | 无 | 11e26c1787ae2aa2e17fe1b1c2be6b51（新 :17） | 新增 |
| dependency | 无 | 无 | 两版都没有该字段 |

证据：旧 .scratch/refs/100zip/manifest:1-16；新 .scratch/refs/100zip-latest/unpacked/manifest:1-17。两版都没有 dependency 键，config/resource 的 4 项 API scope 也完全一致（新旧都是 trim.file.userAccess、trim.file.userAcl、trim.file.path、trim.system.getPlatformConfig；见新 unpacked/config/resource:1-8、旧 config/resource:1-8）。config/privilege 也都是 run-as: package、username/groupname: zip100（新 unpacked/config/privilege:1-7、旧 config/privilege:1-7）。所以“依赖声明”层面没有新增系统依赖；7zzs 仍随包自带。

新 manifest 的 desc 也更新了能力清单：40+ 格式、.dz/.dzip 原生解码、20GB+ 分卷、LZMA2/PPMd/Deflate、AES-256 与文件名加密、校验删源、批量独立打包、百级并发、密码库、万级预览、GBK 修复、NAS 文件浏览、右键直开、两档卸载（unpacked/manifest:4）。其中“校验删源”“两档卸载”“原生 .dz/.dzip”是 v0.5.20 desc 没有的（旧 manifest:4 只写解压 40+、创建 7z/zip/tar/gz/bz2/xz、编码/密码/任务队列）。

### 2.3 入口配置与 fileTypes

新 app/ui/config：

- 100zip.main：type iframe、gatewayPrefix /app/100zip、gatewaySocket app.sock、url /app/100zip/?v=0.5.29、allUsers true、control.accessPerm editable（unpacked/app/ui/config:3-15）。
- 100zip.open：同样的 gateway/url，noDisplay true，fileTypes 28 项（unpacked/app/ui/config:16-31）。

和旧版对比（.scratch/refs/100zip/app/ui/config:1-29）：

- URL 从 /app/100zip/ 变为 /app/100zip/?v=0.5.29，用于破缓存；v0.5.27 的 changelog 也明确写了 ?v=0.5.27（screens/CHANGELOG.md:21）。
- 新增 control.accessPerm: editable（旧版没有）。
- fileTypes 从 20 项增至 28 项，新增 zstd、br、cpio、wim、vhd、vhdx、dzip、dz；其余 20 项不变（旧 app/ui/config:22-25，新 unpacked/app/ui/config:25-29）。
- gateway 前缀和 socket 名不变，说明仍走 fnOS 统一网关的 iframe 模式。

### 2.4 完整性

app/integrity.json：schema 100zip-integrity/1、algo ed25519、version 0.5.29、root app、generated 2026-12-04T06:05:26Z，对 LICENSE.txt、bin/100zip、ui/config、图标、7zzs 等列 SHA-256，并有 sig（unpacked/app/integrity.json:1-19）。v0.5.26 changelog 说增加了 app/integrity.json 与内嵌前端 bundle.bin 的 Ed25519 + SHA-256 校验（screens/CHANGELOG.md:30）。包内没有明文 bundle.bin，说明它被嵌进二进制或已加密。

## 3. 前端信息架构

### 3.1 证据限制

包内没有前端源码（见 2.1）。以下结构来自：

- 官方 README 的 7 张截图说明图，README 明确说它们来自 v0.5.23 浅色界面且未更新（README.md:24，图片路径 README.md:30-35,42-44；本地副本 .scratch/refs/100zip-latest/screens/*.png）。
- README 的功能表（README.md:68-79）与 v0.5.29 亮点（README.md:51-54）。
- CHANGELOG v0.5.23–v0.5.29（screens/CHANGELOG.md:3-49）。
- 二进制里仍可读的类型/字段名（见第 5 节）。

所以：“5 个 tab、页面骨架、v0.5.23 的空态文案”可信；“v0.5.29 的每个按钮位置/弹窗数量”只能推断，不能当源码事实。

### 3.2 信息架构（层级）

    100解压（单页应用，iframe 嵌入 fnOS 网关）
    ├─ 顶栏
    │  ├─ 左：应用图标 + 100解压 + 版本号（v0.5.23 截图）
    │  └─ 右：当前视图标识（100ZIP / 解压）+ 主题切换（月亮/太阳）
    ├─ 主内容区（同一时间只显示一个 tab 的 view）
    │  ├─ 解压
    │  │  ├─ 空态：ZIP 大图标 + “打开一个压缩包开始” + 打开压缩包/批量扫描 + 路径输入
    │  │  └─ 工作态：包信息摘要 → 包内条目树/预览 → 输出目录与覆盖策略 → 开始解压
    │  ├─ 压缩
    │  │  ├─ 空态：选择要打包的内容 + 添加文件/添加文件夹/批量导入路径
    │  │  └─ 工作态：来源列表 → 格式与选项（格式/等级/分卷/密码/文件名加密）→ 目标目录 → 开始压缩
    │  ├─ 批量
    │  │  ├─ 左栏：扫描目录（路径、递归、仅压缩包、扫描结果、全选/反选）
    │  │  └─ 右栏：批量解压策略（目标子目录、并发数、密码库、删源、开始）
    │  ├─ 任务
    │  │  ├─ 状态筛选/计数（进行中/已完成/失败）
    │  │  └─ 任务卡片（进度、速度、剩余时间、暂停/取消/重试、详情）
    │  └─ 设置
    │     ├─ 左栏：常规设置（主题、最大并发、诊断、保存）
    │     ├─ 左栏：安全与本地存储（AES-256-GCM 密码库、已授权目录）
    │     └─ 右栏：关于/版本/检查更新/设备信息/格式徽章
    └─ 浮层
       ├─ 包内预览（全屏、图片/文本/PDF/Office/音视频）
       ├─ 密码输入（等待密码/手动续跑、保存到密码库）
       ├─ 确认对话框（替代原生 confirm）
       ├─ 首次授权引导（弱化，v0.5.23“不再强弹”）
       └─ 来源浏览（旧版）；v0.5.25 起优先调用飞牛原生文件管理 SDK

### 3.3 五个 tab 的具体内容

解压：默认 tab。空态在 v0.5.23 截图里已经产品化：大 ZIP 图标、“打开一个压缩包开始”、“支持 40+ 格式、分卷包自动合并与中文文件名乱码自动修复”，两个按钮“打开压缩包”/“批量扫描”，路径输入 placeholder 为“粘贴压缩包绝对路径，例如 /vol1/1000/download/sample.7z”，下面四组能力徽章：7z / ZIP AES-256 / RAR / TAR.ZST、GBK / Big5 中文文件名修复、包内图片 / 文档 / 代码直接预览、AES-256 本地密码库自动匹配。证据：.scratch/refs/100zip-latest/screens/web-01-extract-light.png；README 功能表 README.md:70 也列了同一组能力（选择包、切分卷、选部分文件、输出目录、覆盖/跳过、自动子目录）。

工作态的核心是“包信息 + 条目列表 + 输出选项 + 开始按钮”。v0.5.29 把条目列表从平铺改成可展开/折叠的多级目录树，支持目录递归勾选、文件搜索、十万级条目虚拟滚动（screens/CHANGELOG.md:5）。双击条目仍打开预览（README.md:74,110），预览支持放大、全屏、滚动（README.md:110）。

压缩：空态文案为“选择要打包的内容”、“支持文件夹与多个文件混合打包；可选 AES-256 加密、自定义分卷与多级压缩率”，三个入口“添加文件”、“添加文件夹...”、“批量导入路径...”，能力徽章 7z / ZIP / TAR.ZST / LZ4 / Brotli、ZIP AES-256 & 7z 图文加密、支持 MB / GB / TB 分卷切分、支持多线程调度与原子重写（screens/web-02-compress-light.png）。README 的压缩流程是“添加文件/文件夹 → 格式与选项 → 目标目录 → 开始”（README.md:104-106）。

批量：v0.5.23 截图是明确的两栏。左栏“扫描目录”：路径 + “扫描”，复选框“递归扫描子目录”、“仅扫描压缩包”，结果卡片有“全选 / 反选”；空态提示“在上方选择或输入目录并点击「扫描」，发现的压缩包将在此处列出”。右栏“批量解压策略”：“解压到”（以包名新建子文件夹）、“并发数”（2 个任务同时执行（推荐））、“自动尝试密码库”、“解压成功后删除源包”，底部“开始批量解压”（screens/web-03-batch-light.png）。v0.5.26 修复了“超百个批量任务时状态计数、筛选切换（进行中/已完成/失败）与目录扫描完整性”（screens/CHANGELOG.md:28），说明批量任务在 0.5.26 后针对超百任务做过专门修复。

任务：README 的“任务中心”描述为“排队、并发数设置、实时速度、剩余时间、暂停/取消、重试、历史记录和失败详情”（README.md:78）。v0.5.26 的 changelog 明确提到“状态计数、筛选切换（进行中/已完成/失败）”（screens/CHANGELOG.md:28）。结合旧版任务卡片，可以确认任务 tab 仍是卡片/列表 + 进度 + 操作，不是新页面。

设置：两栏。左栏“常规设置”（“下载诊断报告”、“保存设置”；“外观主题”浅色/深色，描述“切换浅色或深色液态玻璃界面风格”；“最大并发任务”8，描述“同时执行的压缩与解压任务上限”；提示“检测到 NAS 10 个 CPU 核心，建议并发 8...”）；左栏下部“安全与本地存储”（“AES-256-GCM 本地密码库”、“显示/删除所选”、“已授权目录（重新进入无需重复授权）”、“新增授权目录”）；右栏“100解压 v0.5.23 x86_64”、“检查更新”、“当前已是最新版本 v0.5.23”、“飞牛 NAS 本地运行 · 10 个 CPU 核心 · 任务与密码数据保存在本机”、格式徽章（screens/web-04-settings-light.png）。v0.5.29 专门修复右栏在电脑/平板/手机被压缩、裁切或与底部导航遮挡（screens/CHANGELOG.md:7）。

移动端：同一套 5 tab，底部固定；顶部只保留 100ZIP、当前视图、主题按钮；设置页从两栏堆叠为一栏（screens/mobile-01-extract-light.png、mobile-02-compress-light.png、mobile-03-settings-light.png；README README.md:42-44）。v0.5.27 的 changelog 也明确说“电脑端、平板端与手机端的响应式页面布局”（screens/CHANGELOG.md:21）。

### 3.4 弹窗/浮层

v0.5.20 源码有 5 个弹窗，均可在 index.html 定位：

| 弹窗 | 作用 | 旧源码证据 |
|---|---|---|
| previewModal | 包内预览，全屏按钮 | app/www/index.html:464-476 |
| passwordModal | 输入密码、保存密码库、继续解压 | app/www/index.html:479-498 |
| browseModal | 压缩来源目录树，多选加入来源 | app/www/index.html:501-521 |
| confirmModal | 替代原生 confirm | app/www/index.html:524-533 |
| authGate | 首次授权引导，含 8 步手动授权 | app/www/index.html:536-550 |

新版可确认仍在的浮层/弹窗：

- 密码输入：v0.5.26 修 Microsoft Edge 自动填充把凭据注入“解压路径、压缩密码与密码库输入框”（screens/CHANGELOG.md:29），说明三类输入仍在，密码弹窗大概率保留。
- 包内预览：README 明确“双击打开预览”“图片、PDF、Office 支持放大与滚动”（README.md:74,110），预览浮层保留。
- 授权引导：v0.5.23 “优化首次打开不再强弹授权弹窗”（screens/CHANGELOG.md:49），说明弹窗仍在但弱化。
- 确认框：旧版为替代原生 confirm 而存在；新版是否仍用自定义框无法从包内确认，但“删除源包/彻底清除”这类危险操作仍需要确认。
- 来源浏览：v0.5.25 起“调用飞牛原生文件管理 SDK 选择压缩包与待压缩文件并自动赋权”（screens/CHANGELOG.md:34），旧 browseModal 可能被原生选择器取代或降为兜底；这一点无法从加密前端确认。

## 4. 与 v0.5.20 的差异

### 4.1 布局与交互

1. 主导航从顶部 tabs 改为底部浮动胶囊。旧版 header.topbar 内是 nav.tabs，5 个按钮横排在顶部（app/www/index.html:33-53）；新版截图中是底部居中的 5 图标 + 文字胶囊，当前 tab 高亮（screens/web-01-extract-light.png、web-04-settings-light.png）。5 个 tab 名称未变：解压/压缩/批量/任务/设置。
2. 视觉从普通卡片改为浅色“液态玻璃”。设置页描述直接写“浅色或深色液态玻璃界面风格”（screens/web-04-settings-light.png），背景有蓝紫渐变与半透明卡片；旧版是更朴素的顶栏 + 卡片（app/www/index.html:33-53）。
3. 设置页从单列变成两栏 + 关于卡片。旧版设置也是单页 section，但新版明确把“常规/安全”和“关于/版本/设备”分成左右两栏；移动端再堆叠（screens/web-04-settings-light.png、mobile-03-settings-light.png）。v0.5.29 修复右栏被底栏遮挡（screens/CHANGELOG.md:7）。
4. 解压空态产品化。旧版空态只有图标、标题、两句说明、两个按钮和路径输入（app/www/index.html:72-88）；新版增加四组能力徽章、示例路径、更长的价值说明（screens/web-01-extract-light.png）。v0.5.24 又“精简界面文案并突出核心功能按钮”（screens/CHANGELOG.md:39），说明 0.5.23 截图里的长文案在 0.5.24 后已被压缩，不能把截图文案当成 0.5.29 最终文案。
5. 包内列表从平铺改为目录树。v0.5.29 新增多级目录树、目录递归勾选、搜索、十万级虚拟滚动（screens/CHANGELOG.md:5）。旧版是平铺 entries 列表 + 全选/反选（app/www/index.html:145；旧版源码 app.js 的 entries 渲染）。
6. 解压选项新增“直接解压到目标根目录”。选择部分文件/文件夹时自动移除公共父目录，并关闭包名子目录（screens/CHANGELOG.md:6；version.json:5）。旧版只有 destMode: here/subdir/custom 与 createSubdir（旧 internal/httpapi/httpapi.go:341-345），没有“去公共父目录”的语义。
7. 文件选择交互改为原生 SDK 优先。v0.5.25 起调用飞牛原生文件管理 SDK 选择压缩包与待压缩文件并自动赋权（screens/CHANGELOG.md:34）；旧版虽有 fnos-bridge.js 的 pickFiles/pickDirectory，但压缩来源还有自建 browseModal 目录树（app/www/index.html:501-521）。新版 likely 减少自建浏览弹窗，但无法从包内确认保留情况。
8. 设置项改为即改即存。v0.5.25 “设置项改为即改即存”（screens/CHANGELOG.md:35）；但官方截图仍是 v0.5.23，画面里保留显式“保存设置”按钮，因此无法确认 0.5.25 后该按钮是否被移除，也不能把“即改即存”理解成所有项都立即写盘。

### 4.2 API 端点

#### 旧版到底有多少条

前一份源码笔记按“业务端点”记为 21 条（不含 GET /healthz，同路径 GET/POST 合写；见 docs/research/2026-12-08-100zip-source.md:49-78）。但 Routes() 里实际是 25 个 method+path 注册（internal/httpapi/httpapi.go:54-78）：

    GET    /healthz
    GET    /api/capabilities
    GET    /api/time
    GET    /api/context
    POST   /api/archive/list
    POST   /api/archive/extract
    POST   /api/archive/compress
    POST   /api/archive/test
    GET    /api/jobs
    GET    /api/jobs/{id}
    POST   /api/jobs/{id}/cancel
    POST   /api/jobs/{id}/password
    DELETE /api/jobs/{id}
    POST   /api/jobs/clear-finished
    GET    /api/prefs
    POST   /api/prefs
    POST   /api/authorize/register
    GET    /api/vault
    POST   /api/vault
    GET    /api/vault/{label}
    DELETE /api/vault/{label}
    GET    /api/diagnostics
    POST   /api/archive/preview
    POST   /api/scan
    POST   /api/archive/estimate

所以更准确的说法是：旧版 21 条业务 API + 1 条 healthz；按 method+path 展开是 25 条。

#### 新版能确认什么

不能确认新增/删除/改名了哪些路由。原因：

- 前端 JS 不在包内，API URL 字面量无法 grep。
- 二进制里路由常量被混淆；全文件只有一处可读的 /api/ 片段（bin/100zip 偏移 0x10735a8），后面紧跟的是 name:.html.jsonjobId... 等缝合字符串，不是完整路由表。
- Go 的 http.ServeMux 注册串在加密/混淆区，静态字符串里没有 /api/archive/list、/api/jobs 等完整路径。

可确认的请求/响应契约变化（来自二进制 .go.type 的 JSON tag 与旧源码全量 diff）：

| 新字段 | 旧源码是否存在 | 可能语义 | 证据 |
|---|---|---|---|
| root | 否（旧 scan 响应用 map[string]any{"root":...}，不是结构体 tag） | 扫描根/解压根 | 0x181a1f9；旧 httpapi.go:741 |
| stripRoot | 否 | 去掉公共父目录，直接落到目标根 | 0x181a106；changelog CHANGELOG.md:6 |
| allowLarge | 否 | 大文件/大任务放行（语义未证实） | 0x1817459 |
| crossDir | 否 | 跨目录分卷扫描（语义未证实） | 0x181be0c |
| ownerId / users / shared | 否 | 多用户/共享授权（语义未证实） | 0x181adea 等 |
| signature_ok | 否 | 签名校验结果 | 0x181a7bc |
| suspectTail | 否 | 分卷尾部/截断检测（语义未证实） | 0x181deae |

另外，旧版 capabilities 响应里的 createFormats、extractFormats、features、engine、entries 这几个 tag 在新二进制里完全找不到；新增的是 accepted/active/cancelled/done/failed/queued/running/waiting/states 等任务状态字段。合理推断是 capabilities/任务 schema 被重构，但不能据此断言具体路由改名，因为字段消失也可能来自序列化结构变化或死代码裁剪。

功能层面，.dz/.dzip 不需要新路由：二进制里能读到 ListDzip、TestDzip、ExtractDzip 三个函数名（偏移 0x11307b9、0x11307d4、0x11307ef），对应既有的 list/test/extract 三条 archive 路径；v0.5.28 的 changelog 也说是“完整解压、列表、预览、测试与 HTTP 解压全流程”（screens/CHANGELOG.md:14）。

### 4.3 localStorage / sessionStorage 键名

旧版源码可完整枚举：

| 键 | 存储 | 用途 | 证据 |
|---|---|---|---|
| 100zip.uiState | localStorage | 解压目标、压缩目标/文件名/来源/格式/时间戳 | app/www/js/app.js:1369,1372,1385 |
| 100zip.theme | localStorage | light/dark | app/www/js/app.js:1413,1419 |
| 100zip.activity | localStorage | 最近 300 条操作日志，随诊断导出 | app/www/js/app.js:152,158 |
| 100zip.browsePath | localStorage | 上次浏览目录 | app/www/js/app.js:2004,2031 |
| 100zip.pendingAuthPaths | sessionStorage | 独立浏览器授权回调前暂存路径 | app/www/js/fnos-bridge.js:13,186-193 |
| 100zip.authState | sessionStorage | OAuth state | app/www/js/fnos-bridge.js:75,104 |

新版无法枚举：前端加密，包内没有 JS。能确认的只有两点：

1. 命名空间仍是 100zip.*。v0.5.27 changelog 说“重装后根据服务端 install_id 自动重置浏览器本地缓存（100zip.*）”（screens/CHANGELOG.md:19），v0.5.26 也提到同一机制（screens/CHANGELOG.md:26）。
2. 静态资源缓存参数从无到 ?v=0.5.27 / ?v=0.5.29（screens/CHANGELOG.md:21；unpacked/app/ui/config:10）。

因此不能声称键名“没变”：只能确认前缀和失效机制；新增/删除/重命名（例如目录树展开状态、搜索词、直接解压根目录选项）没有证据。若新应用要兼容旧数据，应按“读到就迁移、读不到就重建”处理，而不是假设旧 schema 可复用。

### 4.4 文案：智能解压 / 删源 / 编码 / 多选扫描 / 密码库遍历

| 关键词 | 旧版（v0.5.20） | 新版（v0.5.29 可见文案） | 判断 |
|---|---|---|---|
| 智能解压 | 未出现 | 未出现。全包可读文案没有“智能解压”四个字；二进制里唯一的“智能”在 0x19f50fa 的多语言词表，不是 UI 标签 | 没有这个新功能/新文案 |
| 删源 | 批量页有“解压成功后删除源包”（app/www/index.html:389），请求字段 autoDelete（httpapi.go:342） | manifest 写“校验删源”（unpacked/manifest:4）；批量页仍可见“解压成功后删除源包”（screens/web-03-batch-light.png） | 旧功能延续，措辞升级为“校验删源”，不是新增 |
| 编码/乱码 | “支持 40+ 格式、分卷包与中文文件名自动修复”（index.html:75）；列表提示检测到 GBK 编码 | “GBK / Big5 中文文件名修复”（screens/web-01-extract-light.png）；manifest“GBK 中文乱码修复”（unpacked/manifest:4）；README“自动识别常见代码页，修复 GBK、Big5、日文”（README.md:76） | 旧能力扩展了 Big5/日文文案，不是全新能力 |
| 多选/文件夹扫描 | “全选 / 反选”（index.html:145,361,513）、“递归扫描子目录”、“仅扫描压缩包”（index.html:352-353） | “目录递归勾选、文件搜索和十万级条目虚拟滚动”（screens/CHANGELOG.md:5）；批量页仍有递归/仅压缩包/全选反选（web-03-batch-light.png） | 旧批量扫描 + 新目录树递归勾选，属于交互升级 |
| 密码库遍历 | 批量页“自动尝试密码库”（index.html:388）；请求 tryVault，注释“失败时自动尝试密码库中的其它密码”（httpapi.go:343） | 截图仍有“自动尝试密码库”（web-03-batch-light.png）；二进制仍有 tryVault / passwordPrompts（0x181e2bc） | 旧能力延续；“密码库遍历”不是新版独有文案 |

补充：v0.5.29 真正的新文案是“直接解压到目标根目录”（version.json:5；CHANGELOG.md:6）和“目录树 / 递归勾选 / 搜索 / 虚拟滚动”（CHANGELOG.md:5）。没有发现“智能解压”“智能编码”“智能分卷”这类新标签。

## 5. 二进制线索

包内 bin/100zip 是 28,627,068 B 的 x86-64 ELF；Go 符号/字符串被混淆，但仍能捞出以下信息（偏移均为文件内十六进制）：

| # | 字符串/字段 | 偏移 | 说明 |
|---|---|---|---|
| 1 | 7-Zip (z) 26.03 (x64) : Copyright (c) 1999-2026 Igor Pavlov : 2026-09-03 | vendor/7zip/linux-x64/7zzs | 7zzs 版本；旧 v0.5.20 同文件同大小同版本，说明引擎没换 |
| 2 | tar.bz2tar.zsttar.lz4.tar.gz.tar.xz.tar.br | 0x1076c87 | 可创建格式列表（tar 系列） |
| 3 | extract解压 .part1.archivedeletedremovedlogTailsrcMetadetailssandbox | 0x1076ce2 | 任务/状态/日志词汇，含“解压”中文 |
| 4 | /api/ 后缀缝合串 name:.html.jsonjobIdlimititemssplitsolidtitleprefsisDirmtime... | 0x10735a8 | 全文件唯一可读的 /api/ 片段，不足以还原路由 |
| 5 | 7zzs / 7-Zip | 0x1072ad6 / 0x1073558 | 引擎路径与名称 |
| 6 | ListDzip / TestDzip / ExtractDzip | 0x11307b9 / 0x11307d4 / 0x11307ef | .dz/.dzip 的 list/test/extract 函数，v0.5.28 原生解码 |
| 7 | RunWithPassword | 0x11308ab | 带密码续跑 |
| 8 | NewCBCEncrypter / encryptionKey | 0x111ad09 / 0x180b0f3 等 | AES-CBC/加密密钥相关符号 |
| 9 | installTableSplit | 0x180ec47 | 安装/分卷表相关符号（语义未证实） |
| 10 | passwordPrompts | 0x181e2bc | 密码提示计数（旧 jobs.go:62 已有同名字段） |
| 11 | Rar! | 0x1911640 | RAR 魔数 |
| 12 | json:"stripRoot" | 0x181a106 | 新请求字段，对应“直接解压到根目录” |
| 13 | json:"root,omitempty" | 0x181a1f9 | 新字段；旧源码无结构体 tag |
| 14 | json:"allowLarge" | 0x1817459 | 新字段，旧源码无 |
| 15 | json:"crossDir" | 0x181be0c | 新字段，旧源码无 |
| 16 | json:"ownerId" / json:"users" / json:"shared" | 0x181adea 等 | 多用户/共享相关（语义未证实） |
| 17 | json:"signature_ok" / json:"suspectTail" | 0x181a7bc / 0x181deae | 完整性/分卷尾部检测（语义未证实） |

另外两条“反向线索”也有信息量：

- 明文搜不到 Quake、DEM、PAK、crc32、bundle.bin、install_id、integrity.json，尽管 changelog 明确说 v0.5.28 支持 Quake Dzip 的 DEM/PAK/CRC32。这说明后端字符串确实被混淆/加密，不能把“搜不到”当成“没有”。
- 前端 bundle 是一段 671,145 B 的高熵数据：文件偏移 0x1a2d7c4，对应 .noptrdata 里的 slice（头在 .data 0x1aec680：ptr=0x1e2d7c4，len=0xa3da9），开头字节 2f6ed63b9d86c647...；没有 zlib/gzip/brotli/zstd/bzip2/xz/lzma 头。结合 v0.5.24 “前端混淆加密内嵌”（CHANGELOG.md:40），判断是加密后的前端 bundle，不是可直接解压的静态资源。未进一步逆向其加密格式。

## 6. 许可证

### 6.1 包内声明

app/LICENSE.txt 是 100zip Proprietary License：

- 标题：100zip Proprietary License（:1）
- 版权：Copyright (c) 2026 100zip contributors（:3）
- 适用范围：This license applies to 100zip v0.5.23 and later；v0.5.23 之前的版本仍按各自随附条款（:5-7）
- 禁止行为：复制/发布/分发/再许可/出租/出售；修改/改编/翻译/逆向/反编译/反汇编/创建派生作品（法律强制允许的除外）；移除版权/商标/许可/归属声明；用其构建/训练/分发竞争产品（:12-21）
- 免责：AS IS（:23-26）
- 第三方组件仍按各自许可证（:28-30）

### 6.2 旧版与仓库声明

- 旧 v0.5.20 源码 .scratch/refs/100zip/LICENSE:1 是 MIT License，版权同样是 2026 100zip contributors。MIT 允许复制、修改、再分发、再许可、销售，只需保留版权与许可声明。
- release 仓库 README 的 badge 写 License-Proprietary（README.md:14），与包内 LICENSE 一致。
- 第三方：7zzs 是 LGPL2.1+ 并带 unRAR 限制；@trimjs/web-app v0.4.2 是飞牛 Web App SDK（随前端发布包内嵌）；Go 依赖 brotli/compress/lz4/xz/text 均为 MIT/BSD；Dzip 参考实现为 zlib/libpng（app/THIRD_PARTY_LICENSES.txt）。这些只覆盖第三方组件，不改变 100zip 自身代码的专有许可。

### 6.3 能不能 fork 最新版

结论：不能。

- 法律上：v0.5.23 起的许可证明确禁止修改、逆向、派生作品，也禁止用其构建竞争产品。Fork 最新版（v0.5.29）并继续开发，直接落入禁止条款；即使只改 UI 也属于 derivative work。
- 技术上：包内没有源码；前端是加密 bundle；Go 二进制符号/字符串混淆，路由和业务字符串不可读。没有可 fork 的代码。
- 唯一可 fork 的基线：v0.5.20 的 MIT 源码（.scratch/refs/100zip）。MIT 允许 fork/修改/商用，但它是 2026-09-15 的旧版，缺少 0.5.23+ 的底部导航/液态玻璃、0.5.24 的文案精简、0.5.25 的原生选择器、0.5.26 的批量筛选与完整性、0.5.27 的两档卸载、0.5.28 的 Dzip、0.5.29 的目录树/直接解压根目录。拿它当“最新版替代”会明显落后。
- 注意：MIT 只覆盖 v0.5.20 当时的代码；不能把 v0.5.23+ 的新代码/新资源倒灌进 fork，也不能把最新版的 CSS/图标/文案复制过去。功能与交互思路可以独立实现，但具体表达（代码、图片、文案、视觉细节）不要照搬。以上是工程判断，不是法律意见。

## 7. 对我们（要做的新应用）意味着什么

### 7.1 产品与工程判断

1. 不要把“fork 最新 100zip”放进路线图。最新版是闭源竞品，既无源码也无许可；把时间花在逆向/解密上既有法律风险，也不可持续。
2. v0.5.20 MIT 源码可以作为“架构参考/旧基线”，但不建议直接当产品底座：
   - 优点是 Go + 7zzs + fnOS iframe/gateway + 任务队列的骨架完整，MIT 可商用。
   - 缺点是 UI 与交互已落后两代，且旧代码存在当时的安全/质量问题（前一份源码笔记已记录明文密码回前端等）；直接 fork 后要补的洞可能比自研还多。
3. 最新版已经把“目录树、搜索、虚拟滚动、直接解压到根目录、批量筛选、原生文件选择器、三端响应式”做成基线。我们的新应用如果做解压工作台，这些应视为必备能力，而不是差异化亮点。
4. API 设计可以独立做，但不要假设能复用 100zip 的契约。可确认的新字段只有 root/stripRoot 等；旧版 21 条业务 API 的语义可参考，但路由/字段/错误码都可能已变，且没有文档承诺兼容。
5. 存储与缓存：如果未来要导入 100zip 用户数据，只能按“未知 schema、读到就迁移”处理；不要依赖 100zip.uiState 的字段稳定。新版用 install_id 主动清 100zip.*，说明作者自己也不保证跨版本兼容。
6. 打包/分发：fnOS 的 manifest + ui/config + cmd/main + gateway socket 这套壳可以学习；7zzs 若随包分发，要遵守 LGPL2.1 + unRAR 限制并附 LICENSE；@trimjs/web-app 若使用，要单独确认 SDK 许可。
7. 研究边界：把最新版当黑盒竞品做 UX/功能对标可以；不要解密 bundle.bin、不要反编译 Go 二进制、不要复制其文案/图标/CSS。需要实现同样功能时，用公开的 7-Zip/压缩格式规范和我们自己的设计。

### 7.2 建议的下一步

- 若目标是“做一个更好的 fnOS 压缩应用”：以 v0.5.20 MIT 源码为架构参考，重写前端（或至少重做 UI 层），后端按我们自己的领域模型设计；不要试图合并 0.5.29 的闭源实现。
- 若目标是“验证能否复用 100zip 最新版”：答案是 no；最多做功能清单/交互对标，产出一份“必备能力列表”（目录树、直接解压根目录、批量筛选、原生选择器、三端布局、密码库、完整性校验）。
- 若目标是“法务合规”：保留 v0.5.20 的 MIT 声明与第三方许可；最新版只做只读研究，不分发、不修改、不衍生。

## 附录 A：证据文件与命令

- Release 清单：.scratch/refs/100zip-latest/releases-list.txt:1-6；完整 JSON：.scratch/refs/100zip-latest/releases.json
- FPK 条目：.scratch/refs/100zip-latest/fpk-files.txt:1-23
- app.tgz 条目：.scratch/refs/100zip-latest/app-tgz-files.txt:1-19
- manifest：.scratch/refs/100zip-latest/unpacked/manifest:1-17
- ui/config：.scratch/refs/100zip-latest/unpacked/app/ui/config:1-32
- LICENSE：.scratch/refs/100zip-latest/unpacked/app/LICENSE.txt:1-30
- integrity：.scratch/refs/100zip-latest/unpacked/app/integrity.json:1-19
- 生命周期：.scratch/refs/100zip-latest/unpacked/cmd/main:62-69,144-149,160-184,187-215
- 卸载向导：.scratch/refs/100zip-latest/unpacked/wizard/uninstall:1-27
- README：.scratch/refs/100zip-latest/README.md:14,24,30-35,42-44,51-54,60,64,68-79,85,89,97-110,118,127
- CHANGELOG：.scratch/refs/100zip-latest/screens/CHANGELOG.md:3-49
- 官方截图：.scratch/refs/100zip-latest/screens/web-01-extract-light.png、web-02-compress-light.png、web-03-batch-light.png、web-04-settings-light.png、mobile-01-extract-light.png、mobile-02-compress-light.png、mobile-03-settings-light.png
- 旧源码：.scratch/refs/100zip/{LICENSE,manifest,config/resource,config/privilege,app/ui/config,app/www/index.html,app/www/js/app.js,app/www/js/fnos-bridge.js,internal/httpapi/httpapi.go}
- 旧版截图/路由口径参考：docs/research/2026-12-08-100zip-source.md:49-78,369

关键命令（均在 .scratch/refs/100zip-latest 下执行）：

    gh release list -R Alicace/100zip-releases --limit 20
    gh api repos/Alicace/100zip-releases/releases > releases.json
    gh release download -R Alicace/100zip-releases -p '100zip_0.5.29_x86_64.fpk' -D .
    tar -xzf 100zip_0.5.29_x86_64.fpk -C unpacked
    tar -xzf unpacked/app.tgz -C unpacked/app
    tar -tzf 100zip_0.5.29_x86_64.fpk > fpk-files.txt
    tar -tzf unpacked/app.tgz > app-tgz-files.txt
    gh api repos/Alicace/100zip-releases/contents/README.md -H 'Accept: application/vnd.github.raw' > README.md
    gh api repos/Alicace/100zip-releases/contents/version.json -H 'Accept: application/vnd.github.raw' > version.json

未执行 bin/100zip 或 7zzs；未修改旧源码树与旧笔记。