import type { AppState } from "../types";
import { ENCODINGS } from "../types";
import { encodingLabel, esc, fmtWhen, icon, switchEl } from "../ui";

function pageHead(): string {
  return '<div class="pagehead"><div><h1>设置</h1><p>本机偏好、密码库与数据管理</p></div>' +
    '<div class="pagehead-note">设置按用户保存</div></div>';
}

function generalCard(s: AppState): string {
  const p = s.prefs;
  const concurrencyOptions = [1, 2, 3, 4].map((value) =>
    '<option value="' + value + '"' + (s.concurrency === value ? " selected" : "") + ">" + value + "</option>").join("");
  const encodings = ENCODINGS;
  const encodingOptions = encodings.map((value) =>
    '<option value="' + value + '"' + (p.encoding === value ? " selected" : "") + ">" +
    esc(encodingLabel(value)) + "</option>").join("");
  return '<section class="card settings-card">' +
    '<div class="card-h"><div><b>常规</b></div></div>' +
    '<div class="settings-row"><div class="settings-copy"><b>主题</b><small>跟随本机，不跟随系统</small></div>' +
    '<div class="segmented"><button class="seg' + (p.theme === "light" ? " on" : "") +
    '" data-action="set-theme" data-theme="light">浅色</button>' +
    '<button class="seg' + (p.theme === "dark" ? " on" : "") +
    '" data-action="set-theme" data-theme="dark">深色</button></div></div>' +
    '<div class="settings-row"><div class="settings-copy"><b>最大并发</b><small>' +
    (s.context.isAdmin ? "1–4，默认 2，全局生效" : "仅管理员可改") + "</small></div>" +
    '<select class="select narrow" data-field="concurrency"' + (s.context.isAdmin ? "" : " disabled") + ">" +
    concurrencyOptions + "</select></div>" +
    '<div class="settings-row"><div class="settings-copy"><b>默认解压位置</b><small>「指定目录」时的预填值</small></div>' +
    '<input class="path-input" type="text" data-field="default-dir" value="' + esc(p.defaultDir) + '"></div>' +
    '<div class="settings-row"><div class="settings-copy"><b>默认开启智能解压</b><small>新入箱的包沿用这个默认值</small></div>' +
    switchEl({ field: "pref-smart", checked: p.smartExtract }) + "</div>" +
    '<div class="settings-row"><div class="settings-copy"><b>默认删除源包</b><small>新入箱的包沿用；提交前仍会确认</small></div>' +
    switchEl({ field: "pref-delete", checked: p.deleteAfter }) + "</div>" +
    '<div class="settings-row"><div class="settings-copy"><b>默认文件名编码</b><small>中文乱码时手动指定，自动检测为默认</small></div>' +
    '<select class="select small-select" data-field="pref-encoding">' + encodingOptions + "</select></div>" +
    "</section>";
}

function vaultCard(s: AppState): string {
  const categories = [...new Set(s.vault.flatMap((entry) => entry.tags))];
  const rows = s.vault.length
    ? s.vault.map((entry) => {
      const revealed = s.revealedVaultIds.includes(entry.id);
      const categoryOptions = '<option value="">未分类</option>' + categories.map((tag) =>
        '<option value="' + esc(tag) + '"' + (entry.tags[0] === tag ? " selected" : "") + ">" + esc(tag) + "</option>").join("");
      return '<div class="vault-row"><div class="vault-main"><b>' + esc(entry.name) + "</b><small>" +
        (entry.tags.length ? entry.tags.map((tag) => "#" + esc(tag)).join(" ") + " · " : "") +
        (entry.lastUsedAt ? "上次使用 " + fmtWhen(entry.lastUsedAt) : "尚未使用") + "</small></div>" +
        '<select class="select vault-cat-select" data-action="vault-category" data-id="' + esc(entry.id) + '" title="分类">' +
        categoryOptions + "</select>" +
        '<code class="vault-secret">' + (revealed ? esc(entry.password) : "••••••••") + "</code>" +
        '<button class="icon-btn" data-action="vault-reveal" data-id="' + esc(entry.id) + '" title="' +
        (revealed ? "隐藏" : "显示") + '">' + icon(revealed ? "eyeOff" : "eye") + "</button>" +
        '<button class="icon-btn" data-action="vault-copy" data-id="' + esc(entry.id) + '" title="复制密码">' +
        icon("copy") + "</button>" +
        '<button class="icon-btn danger" data-action="vault-delete" data-id="' + esc(entry.id) + '" title="删除">' +
        icon("trash") + "</button></div>";
    }).join("")
    : '<div class="empty-hint">' + icon("lock") + "<span>密码库还是空的，添加常用密码。</span></div>";
  const categoryList = categories.length
    ? '<datalist id="vault-categories">' + categories.map((tag) => '<option value="' + esc(tag) + '">').join("") + "</datalist>"
    : "";
  return '<section class="card settings-card" id="vault-card">' +
    '<div class="card-h"><div><b>密码库</b> <span class="muted">' + s.vault.length + " 条</span></div>" +
    '<span class="badge soft">本地加密</span></div>' +
    '<div class="vault-list">' + rows + "</div>" +
    '<form class="vault-add" data-form="vault-add">' +
    '<input type="text" name="name" placeholder="名称，如 家里 NAS" autocomplete="off">' +
    '<input type="password" name="password" placeholder="密码" autocomplete="new-password">' +
    '<input type="text" name="category" class="vault-cat" list="vault-categories" placeholder="分类（可选）" autocomplete="off">' +
    categoryList +
    '<button class="btn small" type="submit">' + icon("plus") + "新增</button></form>" +
    '<div class="vault-tools">' +
    '<label class="btn small ghost" for="vault-import">' + icon("plus") + "导入 JSON/CSV/TXT</label>" +
    '<input id="vault-import" type="file" accept=".json,.csv,.txt" hidden>' +
    '<button class="btn small ghost" data-action="vault-export">导出 JSON</button>' +
    "</div>" +
    '<p class="tiny">分类可留空；同名条目按名称区分。解压时密码经 stdin 传给引擎；界面默认只显示掩码。导出文件包含明文密码。</p>' +
    "</section>";
}

function foldersCard(s: AppState): string {
  return '<section class="card settings-card">' +
    '<div class="card-h"><div><b>已授权目录</b> <span class="muted">' + s.context.accessibleFolders.length + " 个</span></div></div>" +
    '<div class="folder-chips">' + s.context.accessibleFolders.map((folder) =>
      '<span class="folder-chip">' + icon("folder") + esc(folder) + "</span>").join("") + "</div>" +
    '<p class="tiny">授权在 fnOS 桌面端完成，这里只读展示。</p></section>';
}

function aboutCard(s: AppState): string {
  return '<section class="card settings-card">' +
    '<div class="card-h"><div><b>关于</b></div><span class="badge soft">v' + esc(s.context.version.app) + "</span></div>" +
    '<div class="kv-list">' +
    '<div><span>运行环境</span><b>' + esc(s.context.version.os) + "</b></div>" +
    '<div><span>账号</span><b>' + esc(s.context.username) + (s.context.isAdmin ? " · 管理员" : "") + "</b></div>" +
    '<div><span>支持格式</span><b>7z / zip / rar / tar 家族 / gz / bz2 / xz / zst / lz4 / br</b></div>' +
    "</div>" +
    '<div class="settings-row"><div class="settings-copy"><b>版本状态</b><small>热更版本、回滚记录与自动回滚结果</small></div>' +
    '<button class="btn small" data-action="check-update">' + icon("refresh") + "刷新</button></div>" +
    "</section>";
}

function dataCard(s: AppState): string {
  const finished = s.jobs.filter((job) => ["done", "failed", "cancelled"].includes(job.state)).length;
  return '<section class="card settings-card">' +
    '<div class="card-h"><div><b>数据</b></div></div>' +
    '<div class="kv-list">' +
    '<div><span>队列与历史</span><b>' + s.jobs.length + " 个任务</b></div>" +
    '<div><span>可清理</span><b>' + finished + " 个已结束</b></div>" +
    "</div>" +
    '<div class="settings-row"><div class="settings-copy"><b>清空已完成</b><small>只删记录，不动磁盘文件</small></div>' +
    '<button class="btn small ghost" data-action="clear-finished">' + icon("trash") + "清空</button></div>" +
    (s.context.isAdmin ? '<div class="settings-row"><div class="settings-copy"><b>清空全部历史</b><small>管理员操作，清理所有用户的已结束任务记录</small></div>' +
      '<button class="btn small ghost" data-action="clear-finished-all">' + icon("trash") + "清空全部</button></div>" : "") +
    '<div class="settings-row"><div class="settings-copy"><b>诊断信息</b><small>版本、运行环境、状态快照与不脱敏日志</small></div>' +
    '<button class="btn small ghost" data-action="download-diagnostics">' + icon("fileText") + "下载</button></div>" +
    (import.meta.env.DEV || s.mock
      ? '<div class="settings-row"><div class="settings-copy"><b>开发 Mock</b><small>' +
        (s.mock ? "当前显示演示数据" : "当前连接真实 API") + "</small></div>" +
        '<button class="btn small" data-action="toggle-mock">' + (s.mock ? "切换到真实 API" : "切换到 Mock") + "</button></div>"
      : "") +
    "</section>";
}

function updateCard(s: AppState): string {
  if (!s.context.isAdmin) return "";
  const st = s.updateStatus;
  const current = st?.current || s.context.version.app;
  const previous = st?.previous;
  const canRollback = Boolean(st?.canRollback);
  const rollbackText = st?.rolledBack
    ? "已于 " + (st.rollbackAt ? fmtWhen(st.rollbackAt) : "最近一次") + " 从 v" + (st.rollbackFrom || "?") +
      " 回滚到 " + (st.rollbackTo === "builtin" || !st.rollbackTo ? "内置版本" : "v" + st.rollbackTo)
    : "暂无回滚记录";
  const pendingText = st?.pending ? '<div><span>待确认版本</span><b>v' + esc(st.pending) + "（30 秒内未就绪将自动回滚）</b></div>" : "";
  return '<section class="card settings-card">' +
    '<div class="card-h"><div><b>热更新</b></div><span class="badge soft">仅管理员</span></div>' +
    '<form data-form="admin-update">' +
    '<div class="form-row"><label>更新包</label><input type="file" name="file" accept=".zip,.bin,application/zip,application/octet-stream"></div>' +
    '<div class="form-row"><label>SHA-256</label><input type="text" name="sha256" placeholder="可选，粘贴校验值" autocomplete="off"></div>' +
    '<div class="form-row"><label></label><div class="update-actions">' +
    '<button class="btn small primary" type="submit">上传并更新</button>' +
    '<button class="btn small ghost" type="button" data-action="rollback-update"' +
    (canRollback ? "" : " disabled") + ' title="' + (canRollback ? "切回上一版" : "没有可回退的热更版本") +
    '">回滚到上一版</button></div></div>' +
    "</form>" +
    '<div class="kv-list">' +
    '<div><span>当前版本</span><b>v' + esc(s.context.version.app) + (st && st.current !== s.context.version.app ? "（热更 v" + esc(current) + "）" : "") + "</b></div>" +
    '<div><span>可回退版本</span><b>' + (previous ? "v" + esc(previous) : "内置版本") + "</b></div>" +
    pendingText +
    '<div><span>回滚状态</span><b>' + esc(rollbackText) + "</b></div>" +
    "</div>" +
    '<p class="tiny">上传 zip（manifest.json + easyzip + www/）或单个二进制，最大 200MB；有运行中的任务时会等其结束后再切换。切换后 30 秒内 healthz 不通会自动回滚。</p></section>';
}

export function renderSettings(s: AppState): string {
  return '<div class="page">' + pageHead() +
    '<div class="settings-layout"><div class="settings-col">' +
    generalCard(s) + vaultCard(s) + foldersCard(s) +
    '</div><div class="settings-col">' +
    aboutCard(s) + dataCard(s) + updateCard(s) +
    "</div></div></div>";
}
