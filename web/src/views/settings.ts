import type { AppState } from "../types";
import { ENCODINGS } from "../types";
import { encodingLabel, esc, icon, switchEl } from "../ui";

function pageHead(): string {
  return '<div class="pagehead"><div><h1>设置</h1><p>本机偏好与数据管理</p></div>' +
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
    '<input class="path-input" type="text" data-field="default-dir" aria-label="默认解压位置" value="' + esc(p.defaultDir) + '"></div>' +
    '<div class="settings-row"><div class="settings-copy"><b>默认开启智能解压</b><small>新入箱的包沿用这个默认值</small></div>' +
    switchEl({ field: "pref-smart", checked: p.smartExtract }) + "</div>" +
    '<div class="settings-row"><div class="settings-copy"><b>默认删除源包</b><small>新入箱的包沿用；提交前仍会确认</small></div>' +
    switchEl({ field: "pref-delete", checked: p.deleteAfter }) + "</div>" +
    '<div class="settings-row"><div class="settings-copy"><b>默认文件名编码</b><small>中文乱码时手动指定，自动检测为默认</small></div>' +
    '<select class="select small-select" data-field="pref-encoding">' + encodingOptions + "</select></div>" +
    '<div class="settings-row"><div class="settings-copy"><b>密码库</b><small>' + s.vault.length + " 条，独立页面管理</small></div>" +
    '<button class="btn small ghost" data-action="open-vault">' + icon("lock") + "打开</button></div>" +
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
    '<div><span>支持格式</span><b>7z / zip / rar / tar 家族 / gz / bz2 / xz / zst / lz4 / br / gpg</b></div>' +
    "</div>" +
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

export function renderSettings(s: AppState): string {
  return '<div class="page">' + pageHead() +
    '<div class="settings-layout"><div class="settings-col">' +
    generalCard(s) + foldersCard(s) +
    '</div><div class="settings-col">' +
    aboutCard(s) + dataCard(s) +
    "</div></div></div>";
}
