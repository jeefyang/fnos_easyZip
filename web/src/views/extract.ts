import type { AppState, ArchiveItem, FileNode } from "../types";
import { ENCODINGS, PREVIEW_MAX_BYTES } from "../types";
import { currentArchive } from "../store";
import { findNode, fileSizeLabel } from "../archive";
import {
  encodingLabel, esc, fmtBytes, fmtWhen, formatClass, formatLabel, icon, jobStateMeta, switchEl
} from "../ui";

function pageHead(withActions = false): string {
  const right = withActions
    ? '<div class="pagehead-actions pagehead-extract">' +
      '<button class="btn small" data-action="add-folder">' + icon("folder") + "扫描文件夹</button>" +
      '<button class="btn small primary" data-action="add-files">' + icon("plus") + "打开压缩包</button></div>"
    : '<div class="pagehead-note">智能解压 · 分卷归并 · 密码库</div>';
  return '<div class="pagehead"><div><h1>解压</h1><p>把包放进箱子，按当前包或整批解压</p></div>' +
    right + "</div>";
}

function emptyView(): string {
  return pageHead() +
    '<section class="empty">' +
    '<div class="empty-art">' + icon("archive") + "</div>" +
    "<h2>还没有压缩包</h2>" +
    "<p>添加压缩包，或扫描一个文件夹。分卷包会自动归组。</p>" +
    '<div class="empty-actions">' +
    '<button class="btn primary" data-action="add-files">' + icon("plus") + "添加压缩包</button>" +
    '<button class="btn" data-action="add-folder">' + icon("folder") + "扫描文件夹</button>" +
    "</div>" +
    '<p class="empty-hint">支持 7z / zip / rar / tar 家族，以及 gz、bz2、xz、zst、lz4、br。</p>' +
    "</section>";
}

function inboxPanel(s: AppState): string {
  const allSelected = s.inbox.length > 0 && s.selectedIds.length === s.inbox.length;
  const someSelected = s.selectedIds.length > 0 && !allSelected;
  const total = s.inbox.reduce((sum, archive) => sum + archive.sizeBytes, 0);
  return '<section class="card inbox">' +
    '<div class="card-h"><div><b>入箱</b> <span class="muted">' + s.inbox.length + " 个包 · " +
    fmtBytes(total) + "</span></div>" +
    '<span class="grow"></span>' +
    '<span class="inbox-hint desktop-only">拖拽可排序</span>' +
    '<label class="checkline"><input type="checkbox" data-action="select-all"' +
    (allSelected ? " checked" : "") + (someSelected ? ' data-indeterminate="1"' : "") + "> 全选</label>" +
    "</div>" +
    '<div class="inbox-tools">' +
    '<button class="btn small mobile-only" data-action="add-files">' + icon("plus") + "打开压缩包</button>" +
    '<button class="btn small mobile-only" data-action="add-folder">' + icon("folder") + "扫描目录</button>" +
    '<button class="btn small desktop-only" data-action="add-files">' + icon("plus") + "添加</button>" +
    '<span class="grow"></span>' +
    '<button class="btn small ghost" data-action="clear-inbox">' + icon("trash") + "清空</button>" +
    "</div>" +
    '<div class="pkg-list">' + s.inbox.map((archive) => packageRow(s, archive)).join("") + "</div>" +
    "</section>";
}

function packageRow(s: AppState, archive: ArchiveItem): string {
  const active = s.currentId === archive.id;
  const checked = s.selectedIds.includes(archive.id);
  const volume = archive.volumes
    ? '<span class="vol">卷组 ' + archive.volumes.first + "/" + archive.volumes.total + "</span>"
    : "";
  const status = archive.loading && !archive.loaded
    ? " · 读取中"
    : (archive.error && !archive.loaded ? " · " + archive.error : "");
  return '<div class="pkg' + (active ? " active" : "") + '" draggable="true" data-action="select-package" data-id="' + esc(archive.id) + '">' +
    '<input class="pkg-check" type="checkbox" data-action="toggle-select" data-id="' + esc(archive.id) + '"' + (checked ? " checked" : "") + ">" +
    '<span class="fmt ' + formatClass(archive.format) + '">' + formatLabel(archive.format) + "</span>" +
    '<div class="pkg-body">' +
    '<div class="pkg-name">' + esc(archive.name) + volume + "</div>" +
    '<div class="pkg-meta">' + sizeLabel(archive) + " · " + itemCountLabel(archive) + esc(status) + "</div>" +
    "</div></div>";
}

function encodingBadge(archive: ArchiveItem): string {
  const meta = archive.encodingMeta;
  if (!meta) return "";
  if (meta.manual) {
    return '<span class="badge enc">手动 ' + esc(encodingLabel(archive.options.encoding)) + "</span>";
  }
  if (meta.needsFix) {
    return '<span class="badge enc">' + esc(encodingLabel(meta.detected)) + "·已修复</span>";
  }
  if (meta.detected && meta.detected !== "utf-8" && meta.confidence >= 0.5) {
    return '<span class="badge enc warn">疑似 ' + esc(encodingLabel(meta.detected)) + "</span>";
  }
  return "";
}

function packageHead(archive: ArchiveItem): string {
  const volume = archive.volumes
    ? '<span class="badge">卷组 ' + archive.volumes.first + "/" + archive.volumes.total + "</span>"
    : "";
  return '<section class="card pkg-head">' +
    '<div class="pkg-head-main">' +
    '<span class="fmt xl ' + formatClass(archive.format) + '">' + formatLabel(archive.format) + "</span>" +
    '<div class="pkg-title"><h2>' + esc(archive.name) + "</h2>" +
    '<div class="path">' + icon("folder") + esc(archive.path) + "</div></div>" +
    "</div>" +
    '<div class="pkg-head-meta">' + volume + encodingBadge(archive) +
    "<span>" + sizeLabel(archive) + " · " + itemCountLabel(archive) + "</span></div>" +
    '<div class="head-actions">' +
    '<button class="btn small ghost" data-action="reread">' + icon("refresh") + "重读</button>" +
    '<button class="btn small ghost" data-action="remove-current">' + icon("x") + "移除</button>" +
    "</div></section>";
}

function treeRows(nodes: FileNode[], depth: number, selectedId: string | null): string {
  return nodes.map((node) => {
    const selected = selectedId === node.id;
    const caret = node.kind === "dir" ? icon("chevronDown") : '<span class="tree-dot"></span>';
    const size = node.kind === "file" ? '<span class="tree-size">' + fileSizeLabel(node.size) + "</span>" : "";
    const row = '<button class="tree-row' + (selected ? " selected" : "") + '" data-action="preview-entry" data-id="' +
      esc(node.id) + '" style="padding-left:' + (10 + depth * 15) + 'px">' + caret +
      '<span class="tree-name">' + esc(node.name) + "</span>" + size + "</button>";
    const children = node.children ? treeRows(node.children, depth + 1, selectedId) : "";
    return row + children;
  }).join("");
}

function encodingSelect(current: string): string {
  return '<select class="select small-select" data-field="encoding" title="文件名编码">' +
    ENCODINGS.map((value) => '<option value="' + value + '"' + (current === value ? " selected" : "") + ">" +
      esc(encodingLabel(value)) + "</option>").join("") + "</select>";
}

function previewPane(s: AppState, archive: ArchiveItem): string {
  const node = findNode(archive.files, s.previewEntryId);
  const head = node
    ? '<div class="preview-h"><div><b>' + esc(node.name) + "</b><small>" +
      (node.kind === "dir" ? "文件夹" : fileSizeLabel(node.size)) + "</small></div>" +
      encodingSelect(archive.options.encoding) +
      '<button class="btn small ghost preview-close" data-action="preview-toggle">关闭</button></div>'
    : "";
  if (!node) {
    return '<div class="preview-pane"><div class="preview-h"><b>预览</b>' +
      '<button class="btn small ghost preview-close" data-action="preview-toggle">关闭</button></div>' +
      '<div class="preview-empty">' + icon("file") +
      "<p>选择左侧文件查看内容</p><small>预览不会解压到磁盘</small></div></div>";
  }
  if (node.kind === "dir") {
    return '<div class="preview-pane">' + head +
      '<div class="preview-empty">' + icon("folder") + "<p>文件夹不能预览</p></div></div>";
  }
  let body = '<div class="preview-empty">' + icon("file") + "<p>此文件暂不支持预览</p></div>";
  if (s.previewLoading) {
    body = '<div class="preview-empty">' + icon("clock") + "<p>正在读取预览…</p></div>";
  } else if (node.previewError) {
    body = '<div class="preview-empty">' + icon("alert") + "<p>预览失败</p><small>" +
      esc(node.previewError) + '</small><button class="btn small" data-action="preview-retry">重试</button></div>';
  } else if (node.preview) {
    const preview = node.preview;
    if (preview.kind === "text") {
      body = '<pre class="preview-text">' + esc(preview.content || "") + "</pre>" +
        (preview.encoding ? '<p class="preview-note">按 ' + esc(encodingLabel(preview.encoding)) + " 解码</p>" : "") +
        (preview.truncated ? '<p class="preview-note">内容过大，已截断显示前 ' + fmtBytes(PREVIEW_MAX_BYTES) + "</p>" : "");
    } else if (preview.kind === "image") {
      const mime = preview.mime || "image/png";
      body = '<div class="preview-image"><img class="preview-img" alt="' + esc(preview.name || node.name) +
        '" src="data:' + esc(mime) + ";base64," + esc(preview.content || "") + '">' +
        (preview.truncated ? "<small>图片较大，仅预览前 " + fmtBytes(PREVIEW_MAX_BYTES) + "，可能显示不全</small>" : "") + "</div>";
    } else {
      body = '<div class="preview-empty">' + icon("image") + "<p>二进制文件</p><small>" +
        esc(preview.mime || "application/octet-stream") + " · " +
        fileSizeLabel(preview.size ?? node.size) + "</small></div>";
    }
  }
  return '<div class="preview-pane">' + head + body + "</div>";
}

function itemCountLabel(archive: ArchiveItem): string {
  return archive.loaded ? archive.itemCount + " 项" : "未读取";
}

function sizeLabel(archive: ArchiveItem): string {
  return archive.sizeBytes > 0 ? fmtBytes(archive.sizeBytes) : "大小未知";
}

function filesCard(s: AppState, archive: ArchiveItem): string {
  const open = s.filesOpen;
  const toggle = '<button class="btn small' + (open ? " ghost" : " accent-ghost") + '" data-action="toggle-files">' +
    icon(open ? "chevronDown" : "folder") + (open ? "收起" : "浏览包内文件") + "</button>";
  const bar = '<div class="files-bar">' +
    '<div class="files-title">' + icon("folder") + "<b>包内文件</b>" +
    '<span class="muted">' + itemCountLabel(archive) + "</span></div>" +
    '<div class="files-actions">' +
    (open && archive.loaded ? '<button class="btn small ghost" data-action="preview-toggle">' + icon("eye") +
      "预览 " + icon("chevronDown", s.previewOpen ? "rot" : "") + "</button>" : "") +
    toggle + "</div></div>";
  if (!open) {
    return '<section class="card files-card collapsed">' + bar +
      '<p class="files-hint">为节省性能默认不读取包内列表；需要预览时再展开。</p></section>';
  }
  let body: string;
  if (archive.loading && !archive.loaded) {
    body = '<div class="tree-state">' + icon("clock") + "<span>正在读取包内文件…</span></div>";
  } else if (archive.error && !archive.loaded) {
    body = '<div class="tree-state error">' + icon("alert") + "<span>" + esc(archive.error) +
      '</span><button class="btn small" data-action="archive-retry" data-id="' + esc(archive.id) + '">重试</button></div>';
  } else if (!archive.loaded) {
    body = '<div class="tree-state">' + icon("info") + "<span>尚未读取包内列表</span></div>";
  } else if (!archive.files.length) {
    body = '<div class="tree-state">' + icon("info") + "<span>这个包是空的</span></div>";
  } else {
    body = '<div class="files-body' + (s.previewOpen ? "" : " solo") + '">' +
      '<div class="tree">' + treeRows(archive.files, 0, s.previewEntryId) + "</div>" +
      (s.previewOpen ? previewPane(s, archive) : "") + "</div>";
  }
  return '<section class="card files-card">' + bar + body + "</section>";
}

function scopeBatch(s: AppState, current: ArchiveItem | undefined): ArchiveItem[] {
  if (s.scope === "current") return current ? [current] : [];
  return s.inbox.filter((archive) => s.selectedIds.includes(archive.id));
}

function optionsCard(s: AppState, current: ArchiveItem | undefined): string {
  const batch = scopeBatch(s, current);
  const selectedCount = s.inbox.filter((archive) => s.selectedIds.includes(archive.id)).length;
  const smartValues = new Set(batch.map((archive) => archive.options.smartExtract));
  const smartMixed = smartValues.size > 1;
  const smartChecked = smartValues.size ? smartValues.has(true) : Boolean(current?.options.smartExtract);
  const deleteValues = new Set(batch.map((archive) => archive.options.deleteSource));
  const deleteMixed = deleteValues.size > 1;
  const deleteChecked = deleteValues.size ? deleteValues.has(true) : Boolean(current?.options.deleteSource);
  const encodings = [...new Set(batch.map((archive) => archive.options.encoding))];
  const encoding = encodings.length === 1 ? encodings[0] : "";
  const encodingOptions = (encoding ? "" : '<option value="" selected>混合（保持不变）</option>') +
    ENCODINGS.map((value) => '<option value="' + value + '"' + (encoding === value ? " selected" : "") + ">" +
      esc(encodingLabel(value)) + "</option>").join("");
  const destInput = s.extract.destMode === "custom"
    ? '<input class="path-input" type="text" data-field="dest" aria-label="解压目录" value="' + esc(s.extract.dest) + '" placeholder="/vol1/下载">' +
      '<button class="btn small" data-action="pick-dest" data-target="extract">选择…</button>'
    : '<span class="hint">单根包自动落到包旁，非单根落到 &lt;包名&gt;/</span>';
  const vaultGroups = new Map<string, typeof s.vault>();
  for (const entry of s.vault) {
    const category = entry.tags[0] || "未分类";
    const list = vaultGroups.get(category) || [];
    list.push(entry);
    vaultGroups.set(category, list);
  }
  const orderedGroups = [...vaultGroups.entries()].sort(([a], [b]) => {
    if (a === "未分类") return 1;
    if (b === "未分类") return -1;
    return a.localeCompare(b, "zh-CN");
  });
  const vaultPick = s.vault.length
    ? '<select class="select small-select vault-pick" data-field="vault-password" title="从密码库选择密码">' +
      '<option value="">从密码库选择…</option>' +
      orderedGroups.map(([category, entries]) => '<optgroup label="' + esc(category) + '">' +
        entries.map((entry) => '<option value="' + esc(entry.id) + '">' + esc(entry.password) + "</option>").join("") +
        "</optgroup>").join("") +
      "</select>"
    : '<select class="select small-select vault-pick" disabled title="密码库为空"><option>密码库为空</option></select>';
  const vaultCategories = [...new Set(s.vault.flatMap((entry) => entry.tags.length ? entry.tags : ["default"]))]
    .sort((a, b) => a.localeCompare(b, "zh-CN"));
  const selectedCategories = s.extract.tryVaultCategories;
  const categoryPick = s.vault.length
    ? '<div class="vault-cat-picker"><span>试库分类</span>' +
      '<button class="vault-chip mini' + (selectedCategories.length === 0 ? " on" : "") +
      '" data-action="try-vault-cat" data-category="">全部</button>' +
      vaultCategories.map((tag) => '<button class="vault-chip mini' +
        (selectedCategories.includes(tag) ? " on" : "") + '" data-action="try-vault-cat" data-category="' +
        esc(tag) + '">' + esc(tag) + "</button>").join("") + "</div>"
    : "";
  return '<section class="card options">' +
    '<div class="options-h"><h3>解压选项</h3><span class="badge soft">作用于 ' + batch.length + " 个包</span></div>" +
    '<div class="scope-row"><span class="label">作用范围</span><div class="segmented">' +
    '<button class="seg' + (s.scope === "current" ? " on" : "") + '" data-action="scope" data-scope="current">当前包</button>' +
    '<button class="seg' + (s.scope === "all" ? " on" : "") + '" data-action="scope" data-scope="all">全部 ' + selectedCount + " 个</button>" +
    "</div></div>" +
    '<div class="dest-row"><span class="label">解压到</span><div class="segmented">' +
    '<button class="seg' + (s.extract.destMode === "here" ? " on" : "") + '" data-action="dest-mode" data-mode="here">各包所在目录</button>' +
    '<button class="seg' + (s.extract.destMode === "custom" ? " on" : "") + '" data-action="dest-mode" data-mode="custom">指定目录</button>' +
    "</div>" + destInput + "</div>" +
    '<div class="opt-grid">' +
    '<div class="opt-row"><div class="opt-copy"><b>智能解压</b><small>识别单根目录，少套一层</small></div>' +
    switchEl({ field: "smart", checked: smartChecked, mixed: smartMixed }) + "</div>" +
    '<div class="opt-row"><div class="opt-copy"><b>同名冲突</b><small>不覆盖、不合并、不弹窗</small></div>' +
    '<span class="fixed-value">自动加序号 X (2)</span></div>' +
    '<div class="opt-row password-opt"><div class="opt-copy"><b>统一密码</b><small>可选；先试这个，失败再走密码库</small></div>' +
    '<div class="password-field"><input type="password" data-field="password" aria-label="统一密码" value="' + esc(s.extract.password) +
    '" placeholder="可选，先试这个密码" autocomplete="off">' + vaultPick +
    '<div class="vault-toggle">' + switchEl({ field: "try-vault", checked: s.extract.tryVault }) +
    "<span>密码库自动尝试</span></div>" + categoryPick +
    '<div class="vault-toggle">' + switchEl({ field: "save-password", checked: s.extract.savePassword }) +
    "<span>记住到密码库</span></div>" +
    '<div class="password-links">' +
    '<button class="link-btn" data-action="use-password">用此密码重读</button>' +
    '<button class="link-btn" data-action="open-vault">查看密码库</button></div></div></div>' +
    '<div class="opt-row"><div class="opt-copy"><b>文件名编码</b><small>中文乱码时手动指定</small></div>' +
    '<select class="select small-select" data-field="encoding" aria-label="文件名编码">' + encodingOptions + "</select></div>" +
    '<div class="opt-row"><div class="opt-copy"><b>成功后删除源包</b><small>整组源文件一起删除</small></div>' +
    switchEl({ field: "delete", checked: deleteChecked, mixed: deleteMixed }) + "</div>" +
    "</div>" +
    "</section>";
}

function recentCard(s: AppState): string {
  const job = s.jobs[0];
  if (!job) return "";
  const meta = jobStateMeta(job.state);
  const detail = job.progress
    ? job.progress.percent + "%" + (job.progress.bytesTotal > 0
      ? " · " + fmtBytes(job.progress.bytesDone) + " / " + fmtBytes(job.progress.bytesTotal)
      : "")
    : (job.dest || job.source[0] || "");
  return '<section class="card recent">' +
    '<div class="card-h"><b>最近</b><span class="grow"></span>' +
    '<button class="btn small ghost" data-action="nav" data-route="queue">全部</button></div>' +
    '<div class="recent-row">' +
    '<span class="job-icon ' + job.kind + '">' + icon(job.kind === "extract" ? "archive" : "compress") + "</span>" +
    '<div class="recent-main"><div class="recent-name">' + esc(job.name) + "</div>" +
    '<div class="recent-meta">' + fmtWhen(job.createdAt) + (detail ? " · " + esc(detail) : "") + "</div></div>" +
    '<span class="job-state ' + meta.cls + '">' + meta.label + "</span>" +
    "</div></section>";
}

function startBar(s: AppState, current: ArchiveItem | undefined): string {
  const batch = scopeBatch(s, current);
  const total = batch.reduce((sum, archive) => sum + archive.sizeBytes, 0);
  const destText = s.extract.destMode === "here" ? "各包所在目录" : (s.extract.dest || "指定目录");
  return '<div class="startbar">' +
    '<div class="start-summary"><b>' +
    (batch.length ? batch.length + " 个包待解压" : "先勾选要解压的包") + "</b>" +
    "<span>共 " + fmtBytes(total) + " · 并发 " + s.concurrency + " · 落点：" + esc(destText) + "</span></div>" +
    '<span class="grow"></span>' +
    '<button class="btn primary lg" data-action="start-extract"' +
    (batch.length && !s.submittingExtract ? "" : " disabled") + ">" +
    icon("play") + (s.submittingExtract ? "正在提交…" : "开始解压" + (batch.length ? "（" + batch.length + "）" : "")) +
    "</button></div>";
}

function workPanel(s: AppState, current: ArchiveItem | undefined): string {
  if (!current) {
    return '<div class="work"><section class="empty compact"><h2>选择一个包</h2><p>从左侧入箱里选一个压缩包。</p></section></div>';
  }
  return '<div class="work">' + packageHead(current) + filesCard(s, current) +
    optionsCard(s, current) + recentCard(s) + startBar(s, current) + "</div>";
}

export function renderExtract(s: AppState): string {
  if (!s.inbox.length) return '<div class="page">' + emptyView() + "</div>";
  const current = currentArchive(s);
  return '<div class="page">' + pageHead(true) +
    '<div class="extract-layout">' + inboxPanel(s) + workPanel(s, current) + "</div></div>";
}
