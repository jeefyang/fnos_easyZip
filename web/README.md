# easyzip Web（T11 前端骨架）

四屏可点的前端骨架：**解压 / 压缩 / 队列 / 设置**。这一版只做界面、状态与 mock 契约，不接真实引擎；真实 API 的字段形状已按 [SPEC.md](../SPEC.md) §9.2 预埋。

## 运行

要求 Node.js 20+、pnpm 11。

```bash
cd web
pnpm install --frozen-lockfile
pnpm dev          # http://127.0.0.1:5173
pnpm typecheck    # tsc --noEmit
pnpm build        # 输出 web/dist
```

`pnpm dev` 默认使用 mock（Vite 开发模式）。可用以下方式切换：

- URL：`?mock=1` 强制 mock，`?mock=0` 强制真实 API；
- 设置页「开发 Mock」按钮：切换后原地重新 bootstrap，不刷新页面；
- localStorage：`easyzip.mock` 记住上次选择。

真实模式下启动时并发请求：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/api/context` | 用户、权限、可访问目录、版本 |
| GET | `/api/prefs` | 本机偏好 |
| GET | `/api/vault` | 密码库（返回 `{entries: []}` 或数组） |
| GET | `/api/jobs` | 任务列表（返回 `{jobs: []}` 或数组） |

解压/压缩提交、取消、重试、密码、清空等写接口按 SPEC §9.2.1 / §9.2.2 发送。真实接口未实现时启动会回退 mock，并给出 toast，避免白屏。

## 目录

```
web/
  index.html          启动壳与首屏加载态
  src/
    main.ts           启动、事件委托、动作处理
    types.ts          SPEC §9.2 的 Job / Bootstrap / 表单状态类型
    store.ts          单一 typed store 与 hash 路由
    api.ts            mock / 真实 API 双通道
    mock.ts           四屏演示数据与内存任务队列
    archive.ts        文件树遍历辅助
    ui.ts             转义、格式、内联 SVG 图标、开关
    views/            extract / compress / queue / settings / 外壳
    style.css         设计令牌与四屏样式（浅色/深色/窄屏）
  screenshots/        1360px 桌面四屏与 390px 手机解压页
```

设计令牌取自 #3 定版原型（V1 左箱右台、批量与单包同屏、预览默认折叠、任务并入队列、底部四个 tab）。实现上刻意**零运行时依赖**：vanilla TypeScript + 一个 store + 根节点事件委托，避免为骨架引入框架，后续页面复杂到需要组件化时再换。

## 已覆盖的交互

- 解压：入箱多选/全选/清空、当前包切换、包内文件树（默认折叠，展开时懒加载）、预览折叠与展开、作用域「当前包 / 全部 N 个」、解压位置 here/custom、智能解压/同名冲突/编码/删源、统一密码与密码库自动尝试、从密码库手动选密码、开始解压后清空界面并入队跳转队列。
- 压缩：来源增删、每个来源单独打包、12 种格式、压缩率、高级固实/字典、密码与确认、文件名加密置灰、分卷仅 7z/zip、输出目录、完成后测试、删源置灰、开始压缩。
- 队列：全部/进行中/已完成/失败筛选与计数、进度/速度/剩余/当前文件、等待密码原位输入、失败错误与重试、详情面板、取消、清空已完成；队列 tab 显示进行中角标。
- 设置：浅/深主题、最大并发（仅管理员）、默认解压位置、默认智能解压、默认修复中文名、密码库掩码/显示/复制/分类/删除/新增、已授权目录只读展示、运行环境、数据清理、Mock 切换。

## 验证

```bash
pnpm typecheck
pnpm build
```

本机实测：`tsc --noEmit` 通过；`vite build` 产物约 55 kB JS / 25 kB CSS（gzip 18 kB / 5 kB）。用 headless Chrome 走查：四屏均可渲染；预览展开后出现文件树 + 预览栏；开始解压入队并跳 `#/queue`；队列筛选、详情、压缩提交、深色主题、mock ↔ live 切换均可用；切换 mock 时页面导航次数保持 1（不刷新）。

## 截图

| 解压（V1 左箱右台） | 压缩 |
| --- | --- |
| ![解压](screenshots/extract.png) | ![压缩](screenshots/compress.png) |

| 队列 | 设置 |
| --- | --- |
| ![队列](screenshots/queue.png) | ![设置](screenshots/settings.png) |

手机 390px：

![手机解压](screenshots/extract-mobile.png)

## 边界

- 文件/文件夹选择沿用浏览器原生 `<input type="file">`；fnOS 授权目录选择器在后续票接入。
- 包内文件树、预览内容、任务进度为 mock 数据；预览图片/二进制为占位。
- 真实 API 尚未实现，live 模式只验证了契约通路；引擎、队列持久化与指纹校验不在本票范围。
- `web/dist` 按 `.gitignore` 不入库，由 fpk 打包流程执行 `pnpm build` 生成；服务端挂载该目录即可。
