import type { AppState, FsEntry, PickerPurpose } from "../types";
import { ENCODINGS } from "../types";
import { encodingLabel, esc, fmtBytes, icon } from "../ui";
import { vaultTemplates, type VaultTemplateFormat } from "../vaultTemplates";

const archivePattern = /\.(7z|zip|rar|tar|gz|tgz|bz2|tbz2?|xz|txz|zst|tzst|lz4|br|001|gpg|pgp|asc|z\d{2}|r\d{2}|part\d+\.(rar|7z|zip))$/i;

function isArchiveFile(name: string): boolean {
  return archivePattern.test(name);
}

function pickerRows(entries: FsEntry[], purpose: PickerPurpose): FsEntry[] {
  const files = purpose === "archive"
    ? entries.filter((entry) => entry.isDir || isArchiveFile(entry.name))
    : entries;
  return files;
}

function pickerRow(entry: FsEntry, mode: "file" | "folder", purpose: PickerPurpose, selected: string[]): string {
  if (entry.isDir) {
    return '<button class="picker-row dir" data-action="picker-dir" data-path="' + esc(entry.path) + '">' +
      icon("folder") + '<span class="picker-name">' + esc(entry.name) + "</span>" +
      icon("chevronDown", "rot") + "</button>";
  }
  const checkable = mode === "file" && (purpose === "archive" || purpose === "compress-files");
  if (!checkable) {
    return '<div class="picker-row file muted">' + icon("file") +
      '<span class="picker-name">' + esc(entry.name) + "</span>" +
      '<span class="picker-size">' + fmtBytes(entry.size) + "</span></div>";
  }
  const checked = selected.includes(entry.path);
  return '<label class="picker-row file">' +
    '<input type="checkbox" data-action="picker-toggle-file" data-path="' + esc(entry.path) + '"' + (checked ? " checked" : "") + ">" +
    icon("archive") + '<span class="picker-name">' + esc(entry.name) + "</span>" +
    '<span class="picker-size">' + fmtBytes(entry.size) + "</span></label>";
}

function pickerTitle(purpose: PickerPurpose): string {
  switch (purpose) {
    case "archive": return "添加压缩包";
    case "scan": return "扫描文件夹";
    case "compress-files": return "添加文件";
    case "compress-folder": return "选择文件夹";
    case "dest-extract":
    case "dest-compress": return "选择目录";
  }
}

function pickerConfirmLabel(picker: AppState["picker"]): string {
  switch (picker.purpose) {
    case "archive":
      return picker.selected.length ? "加入入箱（" + picker.selected.length + "）" : "加入入箱";
    case "scan": return "扫描此目录";
    case "compress-files":
      return picker.selected.length ? "添加（" + picker.selected.length + "）" : "添加";
    case "compress-folder": return "添加此文件夹";
    case "dest-extract":
    case "dest-compress": return "选择此目录";
  }
}

export function renderPicker(s: AppState): string {
  const picker = s.picker;
  if (!picker.open) return "";
  const title = pickerTitle(picker.purpose);
  const entries = pickerRows(picker.entries, picker.purpose);
  const rows = picker.loading
    ? '<div class="picker-state">' + icon("clock") + "<span>正在读取目录…</span></div>"
    : picker.error
      ? '<div class="picker-state error">' + icon("alert") + "<span>" + esc(picker.error) + "</span></div>"
      : entries.length
        ? entries.map((entry) => pickerRow(entry, picker.mode, picker.purpose, picker.selected)).join("")
        : '<div class="picker-state">' + icon("info") + "<span>这个目录是空的</span></div>";
  const confirmLabel = pickerConfirmLabel(picker);
  const foot = picker.purpose === "dest-extract" || picker.purpose === "dest-compress" || picker.purpose === "compress-folder"
    ? "当前目录：" + picker.path
    : picker.purpose === "scan"
      ? "扫描目录第一层，分卷包自动归组"
      : picker.purpose === "compress-files"
        ? "可勾选多个文件，稍后可继续追加"
        : "选择多个压缩包一起加入";
  return '<div class="modal" role="dialog" aria-modal="true" aria-label="' + title + '">' +
    '<div class="modal-card picker-card">' +
    '<div class="modal-h"><b>' + title + "</b>" +
    '<button class="icon-btn" data-action="picker-close" aria-label="关闭">' + icon("x") + "</button></div>" +
    '<div class="picker-path">' +
    '<button class="btn small" data-action="picker-up" title="上一级">' + icon("chevronDown", "rot") + "上一级</button>" +
    '<input id="picker-path" type="text" value="' + esc(picker.path) + '" placeholder="/vol1/下载" aria-label="目录路径">' +
    '<button class="btn small" data-action="picker-go">转到</button></div>' +
    '<div class="picker-list">' + rows + "</div>" +
    '<div class="modal-foot">' +
    '<span class="muted">' + esc(foot) + "</span>" +
    '<span class="grow"></span>' +
    '<button class="btn" data-action="picker-close">取消</button>' +
    '<button class="btn primary" data-action="picker-confirm">' + confirmLabel + "</button>" +
    "</div></div></div>";
}

export function renderPasswordPrompt(s: AppState): string {
  const prompt = s.passwordPrompt;
  if (!prompt.open) return "";
  return '<div class="modal" role="dialog" aria-modal="true" aria-label="压缩包需要密码">' +
    '<form class="modal-card narrow" data-form="archive-password" data-id="' + esc(prompt.archiveId) + '">' +
    '<div class="modal-h"><b>压缩包需要密码</b></div>' +
    '<p class="muted">' + esc(prompt.message || "输入密码后重新读取包内文件。") + "</p>" +
    '<input type="password" name="password" placeholder="密码" autocomplete="off" autofocus>' +
    '<label class="checkline"><input type="checkbox" name="save" checked> 存入密码库（推荐）</label>' +
    '<div class="modal-foot">' +
    '<button class="btn" type="button" data-action="password-cancel">取消</button>' +
    '<button class="btn primary" type="submit">解锁</button>' +
    "</div></form></div>";
}

export function renderVaultCategoryPrompt(s: AppState): string {
  const prompt = s.vaultCategoryPrompt;
  if (!prompt.open) return "";
  const categories = [...new Set(s.vault.flatMap((entry) => entry.tags.length ? entry.tags : ["default"]))]
    .sort((a, b) => a.localeCompare(b, "zh-CN"));
  const chips = categories.map((tag) =>
    '<button type="button" class="vault-chip' + (prompt.category === tag ? " on" : "") +
    '" data-action="vault-category-pick" data-category="' + esc(tag) + '">' + esc(tag) + "</button>").join("");
  const options = categories.map((tag) => '<option value="' + esc(tag) + '">').join("");
  return '<div class="modal" role="dialog" aria-modal="true" aria-label="选择导入分类">' +
    '<form class="modal-card narrow" data-form="vault-import-category">' +
    '<div class="modal-h"><b>导入成功 · 选择分类</b></div>' +
    '<p class="muted">已导入 ' + prompt.imported + " 条密码" +
    (prompt.fileName ? "（" + esc(prompt.fileName) + "）" : "") +
    "。选择一个已有分类，或输入新分类名称；留空则保存为 default。</p>" +
    (chips ? '<div class="vault-chips vault-pick-chips">' + chips + "</div>" : "") +
    '<label class="vault-field"><span>分类</span>' +
    '<input type="text" name="category" data-field="vault-category-prompt" value="' + esc(prompt.category) +
    '" list="vault-categories-prompt" placeholder="选择已有分类或输入新分类" autocomplete="off" autofocus>' +
    '<datalist id="vault-categories-prompt">' + options + "</datalist></label>" +
    '<div class="modal-foot">' +
    '<button class="btn" type="button" data-action="vault-category-skip">保留 default</button>' +
    '<span class="grow"></span>' +
    '<button class="btn primary" type="submit">应用分类</button>' +
    "</div></form></div>";
}

export function renderVaultTemplates(s: AppState): string {
  if (!s.vaultTemplatesOpen) return "";
  const order: VaultTemplateFormat[] = ["json", "csv", "txt"];
  const rows = order.map((key) => {
    const tpl = vaultTemplates[key];
    const examples = tpl.examples.map((line) => "<code>" + esc(line) + "</code>").join("");
    return '<div class="vault-template">' +
      '<div class="vault-template-head"><b>' + esc(tpl.label) + '</b><span class="muted tiny">' + esc(tpl.fileName) + "</span>" +
      '<span class="grow"></span>' +
      '<button class="btn small" type="button" data-action="vault-template-download" data-tpl="' + key + '">' +
      icon("download") + "下载模板</button></div>" +
      '<p class="muted">' + esc(tpl.description) + "</p>" +
      '<div class="vault-template-example">' + examples + "</div></div>";
  }).join("");
  return '<div class="modal" role="dialog" aria-modal="true" aria-label="导入模板">' +
    '<div class="modal-card templates-card">' +
    '<div class="modal-h"><b>导入模板</b>' +
    '<button class="icon-btn" data-action="vault-templates-close" aria-label="关闭">' + icon("x") + "</button></div>" +
    '<p class="muted">按模板准备文件后点击「导入」选择文件。JSON 与 CSV 中写了分类的条目会直接归入对应分类；未写分类的条目导入后可统一选择分类。</p>' +
    '<div class="vault-template-list">' + rows + "</div>" +
    '<div class="modal-foot"><span class="grow"></span>' +
    '<button class="btn" type="button" data-action="vault-templates-close">关闭</button></div>' +
    "</div></div>";
}

export function renderEncodingPrompt(s: AppState): string {
  const prompt = s.encodingPrompt;
  if (!prompt.open) return "";
  const plan = prompt.plan;
  const encodingOptions = ENCODINGS.map((value) =>
    '<option value="' + value + '"' + (prompt.encoding === value || (!prompt.encoding && value === "auto") ? " selected" : "") +
    ">" + esc(encodingLabel(value)) + "</option>").join("");
  let status = "";
  if (plan && !prompt.loading) {
    const detection = plan.manual
      ? "手动指定 · 跳过自动检测"
      : "自动检测 " + esc(encodingLabel(plan.encoding)) + " · 置信度 " + Math.round(plan.confidence * 100) + "%";
    status = '<div class="muted tiny">' + detection + "</div>" +
      (plan.allowed
        ? '<p class="muted">共 ' + plan.total + " 个条目待改名，下面显示前 " + plan.items.length + " 条。</p>"
        : '<p class="muted">' + esc(plan.message || "看起来不像乱码，暂不需要修复。") + "</p>");
  }
  let list = "";
  if (prompt.loading) {
    status = '<p class="muted">正在扫描解压目录…</p>';
  } else if (prompt.error) {
    status = '<p class="tree-state error">' + icon("alert") + esc(prompt.error) + "</p>";
  } else if (plan && plan.allowed) {
    list = '<div class="remedy-list">' + plan.items.map((item) =>
      '<div class="remedy-row"><code title="原始字节（base64）">' + esc(item.nameRaw.slice(0, 16)) + "…</code>" +
      '<span class="remedy-arrow">→</span><span>' + esc(item.to) + "</span></div>").join("") + "</div>";
  }
  const canApply = Boolean(plan?.allowed) && !prompt.loading && !prompt.applying;
  return '<div class="modal" role="dialog" aria-modal="true" aria-label="修复文件名编码">' +
    '<form class="modal-card remedy-card" data-form="encoding-remedy" data-id="' + esc(prompt.jobId) + '">' +
    '<div class="modal-h"><b>修复文件名编码</b>' +
    '<button class="icon-btn" type="button" data-action="encoding-remedy-close" aria-label="关闭">' + icon("x") + "</button></div>" +
    '<div class="remedy-meta"><div class="muted tiny">任务：' + esc(prompt.jobName) + "</div>" +
    (plan ? '<div class="muted tiny">范围：' + esc(plan.target) + "</div>" : "") + "</div>" +
    '<div class="form-row"><label>文件名编码</label><select class="select small-select" name="encoding" data-field="remedy-encoding"' +
    (prompt.loading || prompt.applying ? " disabled" : "") + ">" + encodingOptions + "</select></div>" +
    status + list +
    '<div class="modal-foot"><span class="grow"></span>' +
    '<button class="btn" type="button" data-action="encoding-remedy-close">取消</button>' +
    '<button class="btn primary" type="submit"' + (canApply ? "" : " disabled") + ">" +
    (prompt.applying ? "正在重命名…" : "确认修复") + "</button></div>" +
    "</form></div>";
}
