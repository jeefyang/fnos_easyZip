import type { AppState } from "../types";
import { esc, formatLabel, icon, levelLabel, switchEl } from "../ui";

const formats = ["7z", "zip", "tar", "gz", "bz2", "xz", "tar.zst", "tar.lz4", "tar.br", "zst", "lz4", "br"];
const splits = [
  { value: "0", label: "不分卷" },
  { value: "700 MB", label: "700 MB" },
  { value: "1 GB", label: "1 GB" },
  { value: "4 GB", label: "4 GB" }
];

function pageHead(): string {
  return '<div class="pagehead"><div><h1>压缩</h1><p>把文件或文件夹打成一个包</p></div>' +
    '<div class="pagehead-note">7z / zip / tar 家族 · AES-256 · 分卷</div></div>';
}

function sourcesCard(s: AppState): string {
  const c = s.compress;
  const rows = c.sources.length
    ? c.sources.map((source, index) => '<div class="source-row">' +
      '<span class="source-ic">' + icon(source.includes(".") ? "file" : "folder") + "</span>" +
      '<span class="source-path" title="' + esc(source) + '">' + esc(source) + "</span>" +
      '<button class="icon-btn danger" data-action="remove-source" data-id="' + index + '" title="移除">' + icon("x") + "</button>" +
      "</div>").join("")
    : '<div class="empty-hint">' + icon("info") + "<span>还没有来源，添加文件或文件夹。</span></div>";
  return '<section class="card sources-card">' +
    '<div class="card-h"><div><b>来源</b> <span class="muted">' + c.sources.length + " 个</span></div>" +
    '<span class="grow"></span><button class="btn small ghost" data-action="clear-sources">清空</button></div>' +
    '<div class="source-list">' + rows + "</div>" +
    '<div class="source-actions">' +
    '<button class="btn small" data-action="compress-add-files">' + icon("plus") + "添加文件</button>" +
    '<button class="btn small" data-action="compress-add-folder">' + icon("folder") + "添加文件夹</button>" +
    "</div>" +
    '<div class="source-foot"><div class="opt-copy"><b>每个来源单独打包</b><small>关闭时合并为一个包</small></div>' +
    switchEl({ field: "compress-separate", checked: c.separate }) + "</div>" +
    "</section>";
}

function formatCard(s: AppState): string {
  const c = s.compress;
  const formatOptions = formats.map((format) => '<option value="' + format + '"' +
    (c.format === format ? " selected" : "") + ">" + formatLabel(format) + "</option>").join("");
  const levels = [
    { value: 0, label: "存储" },
    { value: 5, label: "标准" },
    { value: 9, label: "极限" }
  ];
  return '<section class="card form-card">' +
    '<div class="form-h"><h3>压缩文件</h3><span class="badge soft">' + formatLabel(c.format) + " · " + levelLabel(c.level) + "</span></div>" +
    '<div class="form-row"><label>文件名</label><div class="name-field">' +
    '<input type="text" data-field="compress-name" value="' + esc(c.name) + '" placeholder="未命名"' +
    (c.separate ? ' disabled title="已开启每个来源单独打包"' : "") + ">" +
    '<span class="suffix">.' + esc(c.format) + "</span></div></div>" +
    '<div class="form-row"><label>格式</label><select class="select" data-field="compress-format">' + formatOptions + "</select></div>" +
    '<div class="form-row"><label>压缩率</label><div class="segmented">' +
    levels.map((level) => '<button class="seg' + (c.level === level.value ? " on" : "") +
      '" data-action="level" data-level="' + level.value + '">' + level.label + "</button>").join("") +
    "</div></div>" +
    '<details class="advanced"><summary>高级</summary><div class="advanced-body">' +
    '<div class="opt-row compact"><div class="opt-copy"><b>固实压缩</b><small>7z 更省空间，随机读取更慢</small></div>' +
    switchEl({ field: "compress-solid", checked: c.solid, disabled: c.format !== "7z" }) + "</div>" +
    '<div class="form-row tight"><label>字典大小</label><input type="text" data-field="compress-dict" value="' +
    esc(c.dictionary) + '" placeholder="自动"' + (c.format === "7z" ? "" : " disabled") + "></div></div></details>" +
    "</section>";
}

function securityCard(s: AppState): string {
  const c = s.compress;
  const cryptoAllowed = c.format === "7z" || c.format === "zip";
  const splitAllowed = cryptoAllowed;
  const mismatch = c.password && c.password2 && c.password !== c.password2;
  const splitOptions = splits.map((split) => '<option value="' + split.value + '"' +
    (c.split === split.value ? " selected" : "") + ">" + split.label + "</option>").join("");
  return '<section class="card form-card">' +
    '<div class="form-h"><h3>加密与分卷</h3><span class="badge soft">可选</span></div>' +
    '<div class="form-row"><label>密码</label><input type="password" data-field="compress-password" value="' +
    esc(c.password) + '" placeholder="留空不加密"' + (cryptoAllowed ? "" : " disabled") + ">" +
    (cryptoAllowed && c.password ? '<label class="checkline"><input type="checkbox" data-field="compress-save-password"' +
      (c.savePassword ? " checked" : "") + "> 存入密码库</label>" : "") + "</div>" +
    '<div class="form-row"><label>确认密码</label><input type="password" data-field="compress-password2" value="' +
    esc(c.password2) + '" placeholder="再输一次"' + (cryptoAllowed ? "" : " disabled") + ">" +
    (mismatch ? '<span class="field-error">两次密码不一致</span>' : "") + "</div>" +
    (cryptoAllowed ? "" : '<p class="field-hint">只有 7z 与 zip 支持密码与分卷</p>') +
    '<div class="form-row"><label>文件名加密</label><div class="opt-row compact no-border">' +
    '<div class="opt-copy"><small>首版仅支持加密数据，文件名保持可读</small></div>' +
    switchEl({ checked: false, disabled: true, title: "首版不可用" }) + "</div></div>" +
    '<div class="form-row"><label>分卷</label><select class="select" data-field="compress-split"' +
    (splitAllowed ? "" : " disabled") + ">" + splitOptions + "</select>" +
    (splitAllowed ? "" : '<span class="field-hint">仅 7z 与 zip 支持分卷</span>') + "</div>" +
    "</section>";
}

function outputCard(s: AppState): string {
  const c = s.compress;
  return '<section class="card form-card">' +
    '<div class="form-h"><h3>输出</h3></div>' +
    '<div class="form-row"><label>保存到</label><div class="path-field">' +
    '<input type="text" data-field="compress-dest" value="' + esc(c.dest) + '">' +
    '<button class="btn small" data-action="pick-dest" data-target="compress">选择</button></div></div>' +
    '<div class="opt-row"><div class="opt-copy"><b>完成后测试</b><small>压缩后跑一次 CRC / 引擎校验</small></div>' +
    switchEl({ field: "compress-test", checked: c.testAfter }) + "</div>" +
    '<div class="opt-row disabled-row"><div class="opt-copy"><b>成功后删除源文件</b><small>首版不做，避免误删</small></div>' +
    switchEl({ checked: false, disabled: true }) + "</div>" +
    "</section>";
}

export function renderCompress(s: AppState): string {
  const c = s.compress;
  const canStart = c.sources.length > 0 && (c.separate || c.name.trim().length > 0) && c.dest.trim().length > 0;
  return '<div class="page">' + pageHead() +
    '<div class="compress-layout">' + sourcesCard(s) +
    '<div class="form-stack">' + formatCard(s) + securityCard(s) + outputCard(s) +
    '<div class="startbar"><div class="start-summary"><b>' + c.sources.length + " 个来源</b>" +
    "<span>" + formatLabel(c.format) + " · " + levelLabel(c.level) + " · " +
    (c.split === "0" ? "不分卷" : "分卷 " + c.split) + "</span></div>" +
    '<span class="grow"></span><button class="btn primary lg" data-action="start-compress"' +
    (canStart && !s.submittingCompress ? "" : " disabled") + ">" + icon("play") +
    (s.submittingCompress ? "正在提交…" : "开始压缩") + "</button></div>" +
    "</div></div></div>";
}
