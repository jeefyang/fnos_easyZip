# 多用户与文件授权：谁在什么条件下能读写哪个路径

> 票：#5「多用户与文件授权：谁能看谁的文件」（wayfinder:research）
> 日期：2026-12-08
> 目的：为 fnos_easyZip 规格提供可判定的授权表与 API 清单，不是教程。
> 引用规则：官方文档给 URL + 本地快照行号；代码事实给参考树相对路径 + 行号（`.scratch/refs/` 只读）。
> 主要来源：developer.fnnas.com 官方文档快照（`.scratch/open-api.md`、`.scratch/all-docs.md`、`.scratch/docs/package-model.md`、`.scratch/security-review.md`、`.scratch/current-updates.md`）；参考实现 100zip v0.5.20（`.scratch/refs/100zip`）与 FnSmartZIP 1.2.0（`.scratch/refs/FnSmartZIP`）。

---

## 0. 结论速览

1. **平台只回答两个问题**：「这个 uid 现在对这条路径能不能读/写/删」（`trim.file.checkUserACL`）和「这个 uid 授权过哪些目录」（`trim.file.getUserAccessibleFolders`）。平台**不回答**「这条路径属于谁」——归属必须应用自己记账。
2. `X-Trim-Userid/Username/Isadmin` 只在**统一网关**转发时可信；原始端口/本地 TCP 上没有任何登录态（all-docs.md:2219、current-updates.md:110）。同一进程若同时监听 unix socket 与 TCP，必须**按监听器**决定是否读取这些头。
3. 官方文档**从未承诺**网关会剥离客户端自带的 `X-Trim-*`。这是必须真机验证的缺口；规格里按「重复即拒绝」实现即可闭合。
4. `pickUserFile`/文件入口授予的是**平台侧持久授权**，应用侧不落盘；应用只能按 uid 查询目录列表。文件级授权不进目录列表，必须自己记住路径（per uid）。
5. `authorizeKnownPath` **不是平台 API**，是 FnSmartZIP 自己的封装（fnos-bridge.js:74-103）。平台只有 `authorizeUserFile(path)` 与 `pickUserFile(options)`。
6. 100zip 的 `/api/authorize/register` 是**应用自定义协议**，用来把刚拿到的目录塞进进程内白名单（因为 `TRIM_DATA_ACCESSIBLE_PATHS` 只在进程启动时注入）。它无鉴权、内存态、重启即丢，不能照抄进规格。
7. `checkUserACL` 必须**每次读写删前**调用。100zip 声明了 `trim.file.userAcl` 却 0 调用（全仓 grep），任何登录用户可操作应用能碰的所有路径——这是要避免的反面样本。
8. `TRIM_PKGVAR` 是**单目录、单运行 uid**，所有 NAS 用户共享同一文件身份。按用户隔离只能应用层做：`$TRIM_PKGVAR/users/<uid>/`，0700，uid 只从可信身份取。

---

## 1. 三层权限 + 一层归属（本规格的基本模型）

| 层 | 决定什么 | 由谁执行 | 依据 |
| --- | --- | --- | --- |
| L1 OS 身份 | 进程能打开哪些 inode | 内核（POSIX ACL / 属主） | 应用以 `run-as=package` 的 `TRIM_RUN_UID` 运行（all-docs.md:1618-1627；package-model.md:166-186） |
| L2 路径授权 | 应用被允许碰哪些**根** | fnOS 网关 + 平台授权库 | `trim.file.userAccess`、`trim.file.sharedAccess`、`TRIM_DATA_ACCESSIBLE_PATHS`（open-api.md:164-290） |
| L3 请求级 ACL | 这个 uid 对这条路径的 read/write/delete | `trim.file.checkUserACL` | 每次操作前实时查询（open-api.md:292-332） |
| L4 归属/业务 | 这条记录属于谁、能不能出现在 B 的列表里 | **应用自己** | 平台无此能力，必须自建 `owner_uid` |

关键不等式：**授权 ≠ 权限**。用户能 pick 到某路径，只说明 L2 放行；L3 仍可能返回 `writable:false`。三层都过才算允许。L4 只影响「是否展示/是否复用」，不能用来放行文件操作。

---

## 2. 网关注入的身份头

### 2.1 语义与取值

| Header | 值 | 说明 |
| --- | --- | --- |
| `X-Trim-Userid` | 当前登录用户 UID，十进制，示例 `1000` | 身份主键，规格中处处以它为准 |
| `X-Trim-Username` | 示例 `admin` | 仅用于展示；**不要**拼路径、不要当唯一键 |
| `X-Trim-Isadmin` | 字符串 `true` / `false` | 严格比较，不要 `!= "false"` 之类 |

依据：all-docs.md:2292-2331（网关先校验会话再转发，L2331「这些值可以作为网关提供的可信身份上下文使用，但应用仍需要执行自己的业务鉴权」）；package-model.md:355-361；security-review.md:25-32。

WebSocket：建连时获得同样上下文，连接建立后**绑定**该 `X-Trim-Userid`；消息体里的 uid 一律不采信（all-docs.md:2361-2363）。

### 2.2 只在网关路径上存在

- 端口服务不接入 NAS 登录态：all-docs.md:2219（表格「端口服务=不接入」）、all-docs.md:2187「端口服务和 NAS 用户登录态无关」。
- current-updates.md:110：「独立端口不接入 NAS 登录态，必须自行鉴权与授权……网关入口受保护不代表同时存在的原始端口也受保护」。
- security-review.md:76-91：独立端口必须自鉴权；socket 权限只给必要主体。

结论：应用同时有「网关 socket」与「本地调试 TCP」两个监听器时，**只有 socket 监听器**可以把这三个头当身份；TCP 监听器必须直接 401，或改用自签 token。

### 2.3 伪造面：三个具体攻击

1. **直连 TCP 伪造身份**：100zip 的 `stripGatewayPrefix` 让同一套路由同时服务 `/app/100zip/...` 与本地 `127.0.0.1:8737`（httpapi.go:86-97、server/main.go:143-163），而 `/api/context` 在**任何**监听器上都读 `X-Trim-Userid`（httpapi.go:203-214）。本机任意进程执行 `curl -H "X-Trim-Userid: 1000" 127.0.0.1:8737/api/context` 即被当成用户 1000。
2. **重复头**：官方文档没说网关会剥离客户端自带的同名头。若网关是「追加」而非「覆盖」，客户端发 `X-Trim-Userid: 1001` 就会让应用看到两个值——Go 的 `Header.Get` 返回第一个，PHP/Node 可能取最后一个，行为不可控。规格要求：`len(r.Header.Values("X-Trim-Userid")) != 1` 直接 400。
3. **白名单投毒**：100zip 的 `/api/authorize/register` 接受任意 `{"paths":[...]}` 并 `Guard.AddRoot`（httpapi.go:1505-1531、paths.go:57-87）。配合 (1)，本地任意进程可把 `/vol1/1000/私人` 加进应用白名单。规格里这个端点必须是 socket-only + 身份校验，或干脆不要。

社区实现佐证：Mi-Bee-Studio/MiBeeNvr `internal/middleware/gateway.go:19-23` 注释「mounts GatewayAuthMiddleware ONLY on the Unix-socket listener… On the TCP listener the same headers are ignored」；另有项目（kwinkvault）明确「端口上出现的 X-Trim-* 头一律不采信（局域网可伪造）」。

### 2.4 规格要求（可直接抄进实现）

- 身份只在 `net.Listener` 为 unix socket 时解析；解析函数与监听器绑定，不读全局。
- `X-Trim-Userid` 必须匹配 `^[0-9]{1,10}$`，否则 401；三个头必须来自同一次注入（要么全有要么全无）。
- `X-Trim-Isadmin` 只接受 `true`/`false`，其余按 `false` 处理并记日志。
- 没有身份头且监听器是 socket → 401（说明网关配置错了，不要降级成「匿名用户」）。
- 管理接口额外校验 `isAdmin`（security-review.md:29）；`allUsers` 只是入口可见性，不是访问控制（all-docs.md:2038、2126）。
- WebSocket 在 `Upgrade` 时取 UID 存入连接上下文，之后不再读头。

---

## 3. `trim.file.userAccess`：用户授权怎么生效、存在哪、何时失效

### 3.1 三种获得授权的途径

| 途径 | 触发 | 作用范围 | 证据 |
| --- | --- | --- | --- |
| 用户手选 | 前端 `pickUserFile({directory:true})` / `authorizeUserFile(path)` | 选中的目录或其下文件 | open-api.md:230-237；fnos-bridge.js:84-122 |
| 文件入口自动授权 | 入口声明 `fileTypes` 且资源含 `trim.file.userAccess`，用户从文件管理器用本应用打开该文件 | **仅该单个文件** | package-model.md:296；current-updates.md:146-148 |
| 历史路径重授权 | 应用拿着以前记住的路径再调 `authorizeUserFile(path)` | 该路径 | FnSmartZIP fnos-bridge.js:74-103 |

### 3.2 存在哪、什么时候失效

- **存在平台侧，不在应用侧**。应用没有任何 API 能写授权库，只能：`pickUserFile`（拉起选择器）/ `authorizeUserFile`（对已知路径授权）/ 查询。没有文档说明存储格式与位置——规格不要把「读某个文件」当授权来源。
- 应用侧唯一的只读快照是环境变量：`TRIM_DATA_ACCESSIBLE_PATHS`（冒号分隔，all-docs.md:1633；package-model.md:141-142），**进程启动时注入**。100zip 因此要在设置变更后重启服务（`cmd/config_callback:1-12`，注释写明原因）。
- **失效语义文档缺失**：没有「过期/自动撤销」的描述，只有显式的 `trim.file.delUserAccessibleFolder`（open-api.md:265-290）。因此规格必须每次请求实时查 `checkUserACL`，不能把「授权过」当永久通行证。
- 环境变量对多用户是**进程级快照**，文档没写它对应哪个 uid。规格禁止用它做授权判定，只能用于启动预热或 UI 初始列表；判定一律走 L3。

### 3.3 能拿到某个用户的授权目录列表吗

能，但只有**目录**：

```
req: trim.file.getUserAccessibleFolders
data: { "uid": 1000 }
resp: { "paths": ["/vol1/1000/data", "/vol1/1000/downloads"] }
```

`uid` 必须来自可信网关上下文，**不能**来自前端参数（否则 B 能枚举 A 的授权目录）。删除用 `trim.file.delUserAccessibleFolder {uid, path}`（open-api.md:265-290）。

文件级授权**不会**出现在这个列表里（open-api.md:262-263、package-model.md:296），只能靠选择器/回调返回的路径自己记住——记住时按 uid 分键，否则 A 的授权会被 B 复用。

### 3.4 `authorizeUserFile` / `pickUserFile` / `authorizeKnownPath` 的区别

| 名称 | 来源 | 是否要用户交互 | 返回 | 用途 |
| --- | --- | --- | --- | --- |
| `pickUserFile(opts)` | 平台 SDK | 是（弹选择器） | 选中的路径/布尔 | 首次授权、用户改选 |
| `authorizeUserFile(path)` | 平台 SDK | 否（静默） | 布尔或路径数组 | 对**已知**路径重新授权 |
| `authorizeKnownPath(path,{directory})` | **FnSmartZIP 自建封装**（fnos-bridge.js:74-103） | 目录时是 | `{method, path}` | 把「路径被拒」的错误转成一次授权尝试 |

`authorizeKnownPath` 的实现就是 if/else：目录走 `pickUserFile({directory:true, path})`，文件先试 `authorizeUserFile`，失败再退回选择器。平台没有这个 API，规格里若需要「重授权」应直接写等价逻辑并显式处理用户取消。

---

## 4. `/api/authorize/register` 是什么协议（反推）

**结论：100zip 自定义的进程内白名单登记口，不是平台约定。**

| 项 | 事实 | 证据 |
| --- | --- | --- |
| 注册 | `mux.HandleFunc("POST /api/authorize/register", s.handleRegisterPaths)` | httpapi.go:70 |
| 实现 | 解析 `{"paths":[...]}`，逐个 `Guard.AddRoot`，返回登记/拒绝/当前根 | httpapi.go:1505-1531 |
| 请求 | `{"paths":["/vol1/1000/a","/vol1/1000/b"]}` | 同上 |
| 响应 | `{"registered":[...],"rejected":[{"path":..,"code":..}],"accessibleFolders":[...]}` | 同上 |
| 鉴权 | 无（任何能访问该监听的调用方） | 路由无中间件 |
| 前端调用 | 选完目录/文件后、授权门、启动回填 | app.js:1340、1879、1928、1944、1953、1967、1984、2221 |

**为什么存在**：`TRIM_DATA_ACCESSIBLE_PATHS` 只在进程启动时注入，用户刚 pick 的目录不会立刻出现在环境变量里，所以应用需要一条「把刚拿到的路径同步进内存白名单」的通道。100zip 用 `/api/authorize/register`，FnSmartZIP 用「写 `$TRIM_PKGVAR/authorized-paths.json` 快照」（app/server/lib/authorization-paths.js:71-104、cmd/sync_authorized_paths:21-29）——两者都是同一个问题的应用侧补丁。

**对本规格的处置**：不要这个端点。正确做法是每个请求用 `checkUserACL(uid, path)` 判定，路径边界用固定白名单 + 符号链接解析做，不依赖「用户刚授权过」的内存状态。若确实需要缓存，缓存键必须是 `(uid, path, op)`，TTL 不超过单次请求，且在 403/撤销信号时失效。

---

## 5. `trim.file.checkUserACL`：什么时候必须调

### 5.1 操作 → 字段映射

| 操作 | 必查字段 | 备注 |
| --- | --- | --- |
| 列目录、预览、下载、读取、作为解压源/压缩源 | `readable` | 列表接口对每个条目批量查 |
| 新建、覆盖、改名、解压到目标目录、写入 | `writable` | 目标目录查；新文件继承 |
| 删除、清理、移动的源端 | `deletable` | 删除**父目录内条目**时查该条目 |
| 移动/重命名 | 源 `deletable` + 目标目录 `writable` | 跨卷时还要求两次都真实可写 |
| 复制 | 源 `readable` + 目标 `writable` | |
| 仅展示路径（不碰文件） | 不必查 | 用 `convertPath` 做语义化 |

接口：`trim.file.checkUserACL`，`data: {uid, path}`，`path` 支持字符串或数组，返回 `[{path, readable, writable, deletable}]`（open-api.md:292-332）。路径不存在或无法 stat → 三个值全 false。

### 5.2 不调的后果（100zip 实证）

- `config/resource:1-8` 声明了 `trim.file.userAcl`，但全仓 0 次调用 `checkUserACL`；`internal/engine/engine.go:353` 只是把 7-Zip 的 `ERROR: Permission denied` 翻译成 `ACL_DENIED`。
- 结果是：只要路径落在 Guard 根内（或能被 `Resolve` 自学，见 paths.go:107-132），**任何登录用户**都能对它读、写、删。多用户 NAS 上等于把 A 的目录暴露给 B。
- 同时 `/api/context` 返回的 uid 没有任何调用方使用（httpapi.go:203-214）——身份读了但没用。规格验收时应有一条「所有文件写操作都出现在 ACL 调用日志里」。

### 5.3 与 Unix 权限、`TRIM_RUN_UID` 的关系

三者是**独立且都必须通过**的门：

1. **OS 权限**（L1）：应用进程以 `TRIM_RUN_UID` 运行（`run-as=package` 的包用户；特权阶段可能临时切 root，见 all-docs.md:1618-1627）。它决定 `open()` 能不能成功，是最后一道物理防线。
2. **路径授权**（L2）：决定应用「有权尝试」哪些根；越界路径即使 OS 允许也不能碰（这是防止应用被利用去读 SSH 私钥之类的边界）。
3. **请求级 ACL**（L3）：决定**当前登录用户**（不是进程用户）能不能对这条路径做这个操作。`checkUserACL` 的 `uid` 取可信身份，不是 `os.Getuid()`。

因此：L1 通过 ≠ 允许；L3 返回 true 但 L1 失败（进程无法打开）仍然是失败——要如实返回 500/403，不要吞掉。

### 5.4 调用规则

- 每次操作前查，批量路径一次调用（减少 RPC）。
- 先做边界校验（绝对路径、EvalSymlinks、根内、无 `..`），再查 ACL；顺序反了会泄露「某路径是否存在」。
- 任何错误（超时、200006、返回条目不匹配）一律 deny，不得 fail-open。
- 结果只用于当前请求；跨请求缓存必须按 `(uid,path,op)` 且能被撤销事件击穿。
- `uid` 从可信上下文来，永不从 body/query 来（security-review.md:25-32）。

---

## 6. `TRIM_PKGVAR` 与按用户隔离

### 6.1 事实

| 事实 | 证据 |
| --- | --- |
| `TRIM_PKGVAR` = 运行时数据目录，实体位于 `/vol{n}/@appdata/{appname}` | all-docs.md:1608、all-docs.md:573 |
| `TRIM_PKGHOME` = 应用用户数据目录 | all-docs.md:1610 |
| 由安装创建，归应用运行用户；**没有按用户的子目录** | 官方文档无此机制；两个参考实现都是单目录（server/main.go:61-65 只用 `--data`/`$TRIM_PKGVAR`，0700） |
| 数据共享目录（`TRIM_DATA_SHARE_PATHS`）安装时创建，系统给运行用户授 ACL（Windows ACL 模型） | all-docs.md:1886-1890、3329；package-model.md:203 |

所有 NAS 用户访问同一个应用进程，进程只有一个文件身份 → **`TRIM_PKGVAR` 下任何文件默认对全体用户可见**（通过应用接口），隔离必须应用层做。

### 6.2 规格要求

- 布局：`$TRIM_PKGVAR/users/<uid>/`，目录 `0700`，父目录 `0700`；`<uid>` 只接受十进制数字。
- 用户私有数据（队列、密码库、偏好、任务历史）一律放该目录；不得放共享根，不得用用户名做目录名（可改名、可重复）。
- 写入：临时文件 + `rename` 原子替换，`0600`；打开时 `O_NOFOLLOW`，拒绝符号链接。
- 路径拼接前校验 uid 格式，禁止 `os.path.join(var, "users", uid_input)` 直接使用前端值。
- 启动时 `chmod 0700` 校正已有目录（升级场景），不要 `chmod -R 777`。
- 需要跨用户共享的内容放 data-share 目录，并且**仍然**按 uid 分子目录；共享目录根禁止写。

### 6.3 反面样本

100zip 的 prefs/vault/jobs 全部直接在 `$TRIM_PKGVAR` 下（server/main.go:95-99），没有任何 uid 维度（`internal/vault` grep uid = 0 命中；`internal` 全目录只有 httpapi.go:205 一处 `uid`）。后果见第 7 节。

---

## 7. 跨用户场景

| 场景 | 默认结果 | 需要什么 | 证据/理由 |
| --- | --- | --- | --- |
| B 登录后看 A 的队列/任务历史 | **不可见** | 应用按 uid 分库；B 只能看自己 | 队列在 `TRIM_PKGVAR`，进程共享文件身份，平台不隔离 |
| B 看 A 的密码库/设置 | **不可见** | 同上，且密码库加密密钥按用户派生 | 同上 |
| A 解压到自己的目录 | 允许 | `checkUserACL(A, destDir, writable)` | 授权 ≠ 权限，仍要查 |
| A 解压到 B 的私有目录 | **拒绝** | A 对目标 `writable:true`（B 的目录通常不满足） | ACL 由 OS 决定；A 的 pick 授权不覆盖 B 的 ACL |
| A 打开 B 分享给他的共享目录 | 允许（若管理员授权） | `sharedAccess` + `checkUserACL(A, path)` | 管理员授权只给路径边界，不给 ACL 豁免 |
| 共享目录 `/vol1/共享` 下并发写 | 允许但需应用层归属 | 文件名冲突由应用处理，仍按 uid 记录归属 | 平台不做锁 |
| 管理员看别人的文件 | **不额外放行** | `isAdmin` 只用于管理接口；文件仍走 ACL | security-review.md:29；管理员也是普通文件主体 |
| 文件入口打开 A 的文件 | 仅 A 可用 | 自动授权是单文件级、per user | package-model.md:296 |
| 同一路径 A、B 都授权过 | 各自的授权独立 | 应用记录「谁创建/导入」的 `owner_uid` 决定列表可见性 | 平台只给路径级 ACL |

补充：`sharedAccess` 面向「管理员为全体用户预授权目录」（open-api.md:164-224，仅管理员、仅目录）。它是**路径边界**的放宽，不改变某个用户对该目录内文件的 ACL——所以共享目录里照样要按 uid 调 `checkUserACL`。

---

## 8. 判定表：谁在什么条件下能读/写/删哪个路径

路径类别：

| 代号 | 类别 | 例子 |
| --- | --- | --- |
| P1 | 应用私有 | `$TRIM_PKGVAR`、安装目录、`/vol{n}/@appdata/{app}` |
| P2 | 应用数据共享 | `TRIM_DATA_SHARE_PATHS`、`/var/apps/{app}/share/*` |
| P3 | 当前用户已授权 | A 通过 picker 选的目录、文件入口打开的文件 |
| P4 | 其他用户已授权（未授权给当前用户） | B 的授权路径 |
| P5 | 管理员共享授权 | sharedAccess 目录 |
| P6 | 系统/其他应用 | `/etc`、`/vol1/other_app` |

| 主体 | P1 | P2 | P3 | P4 | P5 | P6 |
| --- | --- | --- | --- | --- | --- | --- |
| 网关用户 U（普通） | R/W/D 仅 `users/U`；其他子目录拒绝 | R 全；W/D 仅 `users/U` 子目录 | R/W/D 需 `checkUserACL(U)` 对应字段为 true | 拒绝（403） | R/W/D 需 `checkUserACL(U)` true | 拒绝 |
| 网关用户 U（管理员） | 同普通用户 | 同普通用户 | 同普通用户 | 拒绝 | 需 `checkUserACL(U)` true | 拒绝 |
| 本地 TCP/直连 | 拒绝写，仅健康检查 | 拒绝 | 拒绝 | 拒绝 | 拒绝 | 拒绝 |
| 无身份（socket 上缺头） | 401 | 401 | 401 | 401 | 401 | 401 |

「允许」的完整条件（缺一不可）：

```
allow(op, path) =
     listener_is_unix_socket
  && exactly_one_uid_header && uid =~ ^[0-9]+$
  && path_is_absolute && no_nul && no_dotdot
  && realpath(path).under(any_root)          // L2 边界
  && roots = private || appshare || userAccess(uid) || shared(admin)
  && checkUserACL(uid, path).{readable|writable|deletable}[op] == true   // L3
  && business: owner(uid, resource) 或 明确共享               // L4，仅影响列表/复用
```

补充判定：

- 删除目录项时，ACL 查的是**该项自身**的 `deletable`，不是父目录的 `writable`。
- 新建文件没有 ACL 记录，查目标目录的 `writable`。
- 目录不存在时 `checkUserACL` 全 false；「要创建的目录」只能校验最近存在的祖先。
- 单文件授权（auto/入口）只对该文件有效；其父目录的 `readable` 不会因此为 true，列表里不要展示未授权父目录内容。

---

## 9. 必须调用的 API 清单

| # | 时机 | 调用 | 失败处理 |
| --- | --- | --- | --- |
| 1 | 每个请求入口 | 解析并校验 `X-Trim-Userid/Username/Isadmin`（仅 socket 监听器） | 缺/多/非法 → 401 |
| 2 | 渲染「授权目录」、进入选择器面板 | `trim.file.getUserAccessibleFolders {uid}` | 空列表 + 提示；不要回退到 env 变量当权限 |
| 3 | 每次读（列表/预览/下载/解压源） | `trim.file.checkUserACL {uid, path[]}`，看 `readable` | 该条目隐藏或 403 |
| 4 | 每次写（解压目标/新建/覆盖/改名） | 同上，看目标目录 `writable` | 403 `DEST_NOT_WRITABLE` |
| 5 | 每次删 | 同上，看 `deletable` | 403 `NOT_DELETABLE` |
| 6 | 管理员配置共享目录 | `trim.file.getSharedAccessibleFolders` / `delSharedAccessibleFolder` | 仅 `isAdmin`；失败提示 |
| 7 | 用户撤销某个授权 | `trim.file.delUserAccessibleFolder {uid, path}` | 记录到审计日志 |
| 8 | 展示路径 | `trim.file.convertPath {path[], language}`（`language` 必填） | 降级显示原始路径 |
| 9 | 前端授权 UI | `pickUserFile({directory:true})` / `authorizeUserFile(path)` | 用户取消 → 静默返回；不要循环弹窗 |
| 10 | 包声明 | `api-scope: trim.file.userAccess, trim.file.userAcl, trim.file.path`；文件入口配 `fileTypes` | 缺失会 403 `200003` |
| 11 | 进程启动 | 校验 `TRIM_PKGVAR` 存在且 0700；建立 `users/<uid>/` | 失败拒绝启动 |
| 12 | 落盘 | 原子写 + `0600` + `O_NOFOLLOW`，路径不含用户可控片段 | 失败即回滚 |

调用通道：`POST /api/v1/trimapp`，Unix socket `/var/run/trim_open_gateway_apiscope.socket`，`Authorization: Bearer $TRIM_API_TOKEN`，body `{reqId, req, appName, data}`，响应 `{reqId, code, msg, data}`（open-api.md:59-69、438-444；security-review.md:18-23）。错误码：`200001` 参数、`200003` Scope/403、`200004` Token/401、`200005` req 拼错/404、`200006` 内部（open-api.md:422-432）。**这个接口只能服务端调，前端永远不直连**。

---

## 10. 反模式清单（来自两个参考实现）

| 反模式 | 出处 | 正确做法 |
| --- | --- | --- |
| `Resolve` 对「进程能打开的路径」自动加白名单 | paths.go:107-132 | 白名单只来自授权 API/固定配置 |
| 全局单一 allow-list，无 uid 维度 | paths.go:21-25、server/main.go:79-82 | 授权根按 uid 分组，或改为每请求查 ACL |
| 读身份头不区分监听器 | httpapi.go:203-214 | 身份解析绑定 socket 监听器 |
| 声明 `userAcl` 但 0 调用 | config/resource:1-8 vs 全仓 | 每个文件操作前调用 |
| 自定义 `/api/authorize/register` 无鉴权 | httpapi.go:70、1505-1531 | 不要该端点；用 ACL |
| 把启动时 env 快照当授权来源 | 100zip cmd/config_callback:1-12 | env 只做预热 |
| 把「调用不抛错」当授权成功 | FnSmartZIP main.js:1623 | 调用后仍要服务端复核 |
| 用户数据不按 uid 分目录 | 100zip prefs/vault | `users/<uid>/` 0700 |

---

## 11. 未验证 / 必须真机确认

> 2026-12-08 更新：#16 决议为**不在 agent 侧做真机验证**，改由维护者手动跑；下列条目保持「未验证」，不写成事实。规格按「答案不影响契约」设计：只在 unix socket 上信任 `X-Trim-*`、多值头 400、每次文件操作前调 `checkUserACL`，因此第 1、3、4 条无论答案如何都不改变接口与存储；第 2、5、6 条只影响体验（授权目录列表是否需重启刷新）。决议原文见 https://github.com/jeefyang/fnos_easyZip/issues/16 。

1. 网关是否剥离客户端自带的 `X-Trim-*`（发两个头，看应用收到几个）。**最高优先级**。
2. `TRIM_DATA_ACCESSIBLE_PATHS` 在多用户下的语义：是启动用户自己的授权，还是全体并集？
3. `pickUserFile` 能否选到其他用户私有目录（取决于 OS ACL），选到后 `checkUserACL` 是否立即为 false。
4. 用户撤销授权（`delUserAccessibleFolder`）后，`checkUserACL` 是否即时生效，env 快照何时刷新。
5. `sharedAccess` 授予的是「全体用户可读」还是「按用户 ACL 各自判定」。
6. 文件入口自动授权是否随「最近打开」持久存在，重启后是否仍有效。

真机脚本（可执行，验证 1）：登录 fnOS → 打开应用 → 浏览器 devtools 里看不到头，因此需在网关侧或应用侧打点；应用侧打印 `r.Header["X-Trim-Userid"]` 长度即可。

---

## 12. 来源

- https://developer.fnnas.com/api/calling/ （调用通道、错误码）
- https://developer.fnnas.com/api/authorization/overview/
- https://developer.fnnas.com/api/authorization/user-access/ （`getUserAccessibleFolders`、`delUserAccessibleFolder`）
- https://developer.fnnas.com/api/authorization/shared-access/ （管理员共享）
- https://developer.fnnas.com/api/authorization/file-acl/ （`checkUserACL`）
- https://developer.fnnas.com/api/authorization/path-convert/
- https://developer.fnnas.com/api/error-codes/
- 本地快照：`.scratch/all-docs.md`（网关身份、端口不接入登录态、TRIM_* 环境变量）、`.scratch/docs/package-model.md`（权限、共享目录、文件入口）、`.scratch/security-review.md`（身份与端口清单）、`.scratch/current-updates.md`（独立端口不复用登录态）、`.scratch/open-api.md`（API 契约与错误码）。
- 参考实现：`.scratch/refs/100zip`（v0.5.20）、`.scratch/refs/FnSmartZIP`（1.2.0）。社区佐证：MiBeeNvr `internal/middleware/gateway.go`。
