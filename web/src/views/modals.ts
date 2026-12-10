import type { AppState, FsEntry } from "../types";
import { esc, fmtBytes, icon } from "../ui";

function pickerRow(entry: FsEntry, mode: "file" | "folder", selected: string[]): string {
  if (entry.isDir) {
    return '<button class="picker-row dir" data-action="picker-dir" data-path="' + esc(entry.path) + '">' +
      icon("folder") + '<span class="picker-name">' + esc(entry.name) + "</span>" +
      icon("chevronDown", "rot") + "</button>";
  }
  if (mode === "folder") {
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

export function renderPicker(s: AppState): string {
  const picker = s.picker;
  if (!picker.open) return "";
  const title = picker.purpose === "dest" ? "选择目录" : picker.mode === "file" ? "添加压缩包" : "扫描文件夹";
  const rows = picker.loading
    ? '<div class="picker-state">' + icon("clock") + "<span>正在读取目录…</span></div>"
    : picker.error
      ? '<div class="picker-state error">' + icon("alert") + "<span>" + esc(picker.error) + "</span></div>"
      : picker.entries.length
        ? picker.entries.map((entry) => pickerRow(entry, picker.mode, picker.selected)).join("")
        : '<div class="picker-state">' + icon("info") + "<span>这个目录是空的</span></div>";
  const confirmLabel = picker.purpose === "dest"
    ? "选择此目录"
    : picker.mode === "file"
      ? (picker.selected.length ? "加入入箱（" + picker.selected.length + "）" : "加入入箱")
      : "扫描此目录";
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
    '<span class="muted">' + (picker.purpose === "dest"
      ? "当前目录：" + picker.path
      : picker.mode === "folder"
        ? "扫描目录第一层，分卷包自动归组"
        : "选择多个压缩包一起加入") + "</span>" +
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
    '<label class="checkline"><input type="checkbox" name="save"> 存入密码库</label>' +
    '<div class="modal-foot">' +
    '<button class="btn" type="button" data-action="password-cancel">取消</button>' +
    '<button class="btn primary" type="submit">解锁</button>' +
    "</div></form></div>";
}
