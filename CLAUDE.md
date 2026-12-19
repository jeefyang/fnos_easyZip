# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## 项目是什么

飞牛 fnOS 的智能解压 / 压缩应用：一个 Go 常驻服务（同时托管静态前端）加三个随包引擎（7zz、unrar、bsdtar）。规格以根目录 `SPEC.md` 为唯一事实来源；术语以 `GLOSSARY.md` 为准；架构决策见 `docs/adr/`。界面、文档、代码注释与用户可见文案均使用简体中文。

## 常用命令

仓库自带 Go 工具链（`.tools/go`），系统 PATH 里通常没有 `go`，用相对/绝对路径调用。命令在 `server/` 下执行：

```bash
cd server
../.tools/go/bin/go.exe build ./...
../.tools/go/bin/go.exe test ./...
../.tools/go/bin/go.exe test ./internal/engine -run TestIntegrationTarGz -v
../.tools/go/bin/go.exe vet ./...
```

- Windows 上 `go test ./...` 会在根包 `easyzip`（`server/main_test.go`）与 `internal/platform` 失败：这些测试依赖 unix socket，Windows 不支持。其余包应全绿；完整套件请在 WSL/Linux 上跑，或在 Windows 上跳过这两个包。
- 引擎集成测试默认跳过；提供二进制路径后才真正执行：

```bash
EASYZIP_7ZZ=/path/to/7zz EASYZIP_UNRAR=/path/to/unrar EASYZIP_BSDTAR=/path/to/bsdtar \
  ../.tools/go/bin/go.exe test ./internal/engine -run Integration -v
```

- 交叉编译到 fnOS（x86_64、静态、无 cgo）：

```bash
cd server
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 ../.tools/go/bin/go.exe build -trimpath -o easyzip .
```

前端（Vite + TypeScript，包管理器 pnpm）：

```bash
cd web
pnpm install
pnpm dev      # 5173，/api 与 /healthz 代理到 127.0.0.1:8737
pnpm build    # tsc --noEmit + vite build，产物 web/dist
```

本地联调服务（仅回环 TCP；`--allow-root` 可重复，需真实存在的绝对目录）：

```bash
cd server
../.tools/go/bin/go.exe run . --addr 127.0.0.1:8737 \
  --data ../tmp/data --www ../web/dist \
  --dev-user 1000 --dev-name dev --dev-admin \
  --allow-root D:/my/fnos_easyZip
```

生产由 `server/cmd/main`（生命周期脚本）以 `--socket $TRIM_APPDEST/app.sock` 启动；打包方案见 `SPEC.md` §4.2，仓库目前没有 Makefile 或打包脚本，不要臆造。

## 架构

**运行模型。** 单进程：HTTP 服务 + 静态前端 + 未来的任务调度都在同一进程内。生产只监听 unix socket，由飞牛网关加 `/app/easyzip` 前缀转发；开发模式才允许回环 TCP。前端轮询 1–2 秒，无 SSE/WebSocket。数据目录为 `$TRIM_PKGVAR`，用户数据按 `users/<uid>/` 隔离；静态前端来自 `$TRIM_APPDEST/www`。

**请求链。** `internal/httpapi` 的 `Routes()` 是唯一装配点，中间件顺序为：

`stripGatewayPrefix` → `withRecover` → `limitBody` → `authenticate` → 路由。

身份头（`X-Trim-Userid/Username/Isadmin`）**只在 unix socket 监听器上可信**；TCP 一律忽略头，只接受 `--dev-user` 合成身份。uid 永不来自 body/query。所有响应使用统一信封 `{ok, data, error:{code,message,hint,detail}}`。未注册的 `/api` 路径返回 404 信封，新增端点在自己的 PR 里注册到 `Routes()`。

**文件访问判定链。** 每次文件操作先过 `paths.Guard`（绝对路径、realpath、授权根边界、条目名净化），再由 `authz.Authorizer` 调平台 `checkUserACL`，按操作查 readable / writable / deletable。平台明确拒绝即拒绝；平台接口不可用时退回文件系统能力检查。任何一步失败即拒绝，不做无检查的放行。`httpapi.Server.authorize` 是业务路由复用的入口。前端添加文件/目录优先调 `@trimjs/web-app` 的官方选择器，选中后 `POST /api/fs/authorize` 登记；仅独立浏览器或 SDK 不可用时回落应用内目录浏览。

**引擎层。** `internal/engine` 用 `Manager` 按「格式 + 是否加密 + 是否分卷」确定性路由到 7zz / unrar / bsdtar / 纯 Go native，固定回退顺序见 ADR-0002。GPG（`.gpg/.pgp/.asc`）由纯 Go openpgp 处理：先解密到临时文件，内层若仍是压缩包就交给同一路由继续解，否则按单文件落盘；只支持口令加密，公钥加密需私钥时返回 `PASSWORD_REQUIRED`。硬约束：

- 密码只走 stdin，永不进 argv；解压侧**不传** `-p`，压缩侧才用裸 `-p`。
- 加密包不得交给 libarchive（会先落 0 字节文件）；7z 与 RAR5 不传 `-mcp`。
- 子进程清洗环境、独立进程组，取消时先 SIGTERM 再 SIGKILL。
- 错误按固定顺序归因（取消 → 超时 → 磁盘满 → 密码 → 缺卷 → 权限 → 不支持 → 损坏）；识别不了的失败按 `ENGINE_FAILED` 返回，不猜测。

引擎按原始字节返回文件名；编码探测与改名不在引擎层。`internal/codepage` 负责七档解码与打分（UTF-8 / GB18030 / Big5 / CP932 / CP949 / CP1252 / CP437，0.7 自动改名、0.5–0.7 只提示，平票用包名主干联合投票），`internal/apperr` 定义全局错误码（必须与 `SPEC.md` §13 同步，新增码要改文档）。`internal/extract` 在引擎之上执行单包 R1/R3/R4/R5/R6/R7：卷组解析（`paths.ResolveVolumeGroup`）、空间预检、`.easyzip-tmp-<jobid>`、临时目录内按落盘原始字节修复编码、智能落位与删源；它不持有队列、不写任务元数据、不暴露 HTTP，阶段通过 `OnPhase` 交给任务层落盘。`internal/job` 在 extract 之上维护 `users/<uid>/jobs.json`、全局并发池、按用户轮转的队列与七态状态机，并实现 `/api/jobs` 的提交、列表、取消、重试、重排、删源重试与清历史；编码选项按内容指纹记忆在 `archive-meta.json`。启动时它会扫描全部用户分片，按 ADR-0006 / SPEC §8.2 的 phase 矩阵收敛中断任务（`extracting` 判 `INTERRUPTED` 并清本 job 临时目录，`extracted`/`landing` 只重做落位，`landed`/`deleting` 记 done + `SOURCE_DELETE_INTERRUPTED`），并有 30 分钟无进展的 `STALLED` 看门狗与每用户 10000 条终态历史上限。试库期间任务保持 queued；进程重启后按分片恢复并重新试库。应用不支持热更新，启动时固定运行安装包内的二进制与前端。

**密码库与试库。** `internal/vault` 负责每用户 `vault.json`（AES-256-GCM）与 `vault.key` 的生成/校验、条目 CRUD、JSON/CSV/TXT 导入与导出；密码非空且同一分类内唯一（「密码 + 分类」去重，同一密码可在不同分类共存），条目 id 由服务端按时间戳加随机数生成，未填分类按 `default` 保存。`internal/password` 按「显式密码 → 绑定条目 → 最近命中 → 库序」生成候选，可按分类多选过滤（未分类条目算 `default`），全局串行，先列表探针再单条目测试，命中后更新 `lastUsedAt` 并写入 `archive-meta` 绑定。job 层在进入解压槽前调用试库：命中才带密码解压，全败转 `waiting_password`；候选验证由 `password.Service` 全局串行、不占并发槽，补密码先在 queued 内验证再占槽。`POST /api/jobs/password` 批量补密码并回原 order，`save` 为真时写入密码库。

**压缩。** `internal/compress` 与 extract 对称地执行单作业压缩：复核源可读与输出目录可写、目标重名时按 `X (2)` 加序号、先写 `<目标>.easyzip-part`，可选 `Test` 通过后原子 rename；分卷时 7zz 产出 `<半成品>.001…`，成功后逐个改名为 `<目标>.001…`，首卷路径写入任务的 `Dest`。12 种格式按 `internal/engine` 路由：7zz 出 7z/zip/tar/gz/bz2/xz，bsdtar 出 tar.gz/tar.bz2/tar.xz/tar.zst，纯 Go 出 zst/lz4/br 与 tar.lz4/tar.br（`internal/engine/native.go`，zstd/lz4/brotli 流式写并报未压缩字节进度）；解压侧 Go 原生库也读 zst/lz4/br 与 tar.lz4/tar.br，顺序见 SPEC §5.1。分卷与密码只对 7z/zip 生效，zip 加密固定 `-mem=AES256`；密码仍只走 stdin。任务层 `KindCompress` 复用全局并发池与用户轮转队列，`CompressFormat/Level/Method/Solid/Dictionary/SplitSize/TestAfter` 落在 `jobs.json`，`PartPath` 由 `OnPrepare` 记下供取消与重启清理；重启后加密压缩任务因密码不落盘直接失败为 `PASSWORD_REQUIRED`。首版压缩后删源返回 `INVALID_REQUEST`。

**已实现的端点**：`internal/httpapi` 已有 healthz、info、context、fs/list、fs/scan、`/api/archives/entries`、`/api/archives/preview`、`PATCH /api/archives/encoding`、`GET/POST /api/jobs/{id}/encoding`（补救入口：dry-run 前 200 条与执行重识别）、`/api/prefs`（smartExtract / deleteAfter / tryVault / theme / defaultDir / encoding）、diagnostics、`/api/jobs` 系列（含压缩与补密码）与密码库端点；实现新端点时先读对应 ADR 与 `SPEC.md` 章节，不要另起口径。

## 领域文档与协作流程

- `GLOSSARY.md` 与 `docs/adr/` 是单上下文领域文档；动手前先读相关 ADR，输出中沿用术语表词汇。与 ADR 冲突要显式指出，不要静默覆盖。
- `SPEC.md` 是规格总表；`docs/research/` 是调研证据；`docs/prototypes/` 的 HTML 与截图只作信息架构参照，不复制其实现。
- issue 与规格都以 GitHub issue 存在于 `jeefyang/fnos_easyZip`，用 `gh` 操作；创建、读取、阻塞关系、子 issue 的写法见 `docs/agents/issue-tracker.md`。PR 不作为需求入口。
- 分诊标签固定五类：`needs-triage`、`needs-info`、`ready-for-agent`、`ready-for-human`、`wontfix`，见 `docs/agents/triage-labels.md`。
- 提交信息沿用 `type(scope): 中文摘要 (#票号)`，例如 `feat(server): HTTP 骨架与身份授权判定链 (#22)`。

## 版本与变更记录

- 每次打包前在 `CHANGELOG.md` 顶部追加一条，最新在前；标题固定 `## <版本> - YYYY-MM-DD`，正文用 `-` 列点写用户可见变化。
- 版本号按内容调整：大改动（新功能面、架构调整、不兼容变更）升主版本；小改动（修复、优化、文案）升次版本；内容不变的重打包只升修订号。
- 版本号同时改 `server/manifest` 与 `web/package.json`。`server/scripts/build-fpk.ps1` 会校验 `CHANGELOG.md` 最新条目与 `manifest` 版本一致，并把变更记录渲染进 fpk 的 `desc`；不一致直接打包失败。

## 约定与坑

- `server/cmd/main` 会被平台以 sh(dash) 或 bash 调用，**必须保持 POSIX sh 语法**：不用数组、`[[ ]]`、`$'...'`。历史上用 bash 数组导致脚本解析失败、应用无法启动。
- `.gitattributes` 强制 `*.go`、`*.sh`、`server/cmd/*`、`*.md` 为 LF；编辑时不要改成 CRLF。
- 错误码新增/改名必须同步 `SPEC.md` §13 与 `internal/apperr`，错误归因顺序在 `internal/engine/classify.go`。
- 代码底座只取自 100zip v0.5.20（MIT）。v0.5.23 起为 Proprietary，只能参照行为与信息架构，不得复制代码、CSS、图标或文案；导入边界见 `NOTICE.md`。
- `.scratch/`、`.tools/` 是本地探路与工具链目录，已被 gitignore，不要提交；`server/internal/engine/testdata` 中的测试夹具及其许可记录在 `NOTICE.md`。
- 不要为「生产可能用 TCP」写兼容分支：生产无 TCP 是有意设计。
