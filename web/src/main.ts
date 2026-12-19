import "./style.css";
import type {
  AppState, ArchiveEntry, ArchiveItem, FileNode, Job, JobFilter, PickerPurpose, Prefs, Route,
  ScanPackage, Theme, VaultSortKey
} from "./types";
import {
  addVaultEntry, ApiError, applyEncodingFix, authorizePaths, bootstrap as bootstrapApi, cancelJob, clearFinished,
  createCompressJob, createExtractJobs, deleteVaultEntries, deleteVaultEntry, exportVault, fetchDiagnostics,
  fetchEncodingPlan, importVault, listDir, listJobs, loadEntries, loadPreview,
  loadVault, rememberEncoding, reorderJobs, retryDeleteSource, retryJob, saveConcurrency, savePrefs,
  scanFolder, setMockMode, setVaultCategory, submitJobPassword
} from "./api";
import { pickArchiveFiles, pickFolder, pickSourceFiles } from "./fnos";
import { findNode } from "./archive";
import {
  createStore, currentArchive, makeInitialState, routeFromHash, type Store
} from "./store";
import { esc, fmtBytes } from "./ui";
import { consumeVaultScrollReset, filteredVault, renderVaultBulkBar, resetVaultScroll, setVaultScrollViewport, syncVaultTable } from "./views/vault";
import { vaultTemplates, type VaultTemplateFormat } from "./vaultTemplates";
import { renderApp } from "./views";

const appEl = document.querySelector<HTMLElement>("#app")!;

// 导入文件选择器常驻在 #app 之外：整页重绘会替换页面内的 input，
// 导致文件对话框打开期间选中的文件触发不了 change 事件。
const vaultImportInput = document.createElement("input");
vaultImportInput.type = "file";
vaultImportInput.accept = ".json,.csv,.txt";
vaultImportInput.hidden = true;
document.body.appendChild(vaultImportInput);
vaultImportInput.addEventListener("change", () => {
  const file = vaultImportInput.files?.[0];
  vaultImportInput.value = "";
  if (file) void handleVaultImport(file);
});

let store: Store;
let toastTimer: number | undefined;
let pickerSeq = 0;
let previewSeq = 0;
let picking = false;
let dragArchiveId = "";
let dragJobId = "";

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error) return error.message;
  return String(error);
}

function readMockPreference(): boolean {
  const query = new URLSearchParams(window.location.search).get("mock");
  if (query === "1") return true;
  // 生产构建不读取本地 Mock 偏好：避免把演示数据当成真实数据。
  if (!import.meta.env.DEV) return false;
  try {
    const saved = window.localStorage.getItem("easyzip.mock");
    if (saved === "1") return true;
    if (saved === "0") return false;
  } catch {
    // localStorage 在隐私模式下可能不可用，忽略即可。
  }
  return true;
}

function persistMockPreference(value: boolean): void {
  try {
    window.localStorage.setItem("easyzip.mock", value ? "1" : "0");
  } catch {
    // 忽略存储失败。
  }
}

interface FocusSnapshot {
  key: string;
  value: string;
  start: number | null;
  end: number | null;
}

function focusKey(el: HTMLElement): string {
  const field = el as HTMLInputElement;
  return [
    el.tagName, el.id, field.form?.dataset.form || "", field.form?.dataset.id || "", field.name || "",
    el.dataset.field || "", el.dataset.action || "", el.dataset.id || "", el.dataset.path || ""
  ].join("|");
}

function captureFocus(): FocusSnapshot | null {
  const el = document.activeElement as HTMLElement | null;
  if (!el || el === document.body || !appEl.contains(el)) return null;
  if (!["INPUT", "SELECT", "TEXTAREA", "BUTTON"].includes(el.tagName)) return null;
  const field = el as HTMLInputElement;
  return {
    key: focusKey(el),
    value: field.value ?? "",
    start: field.selectionStart ?? null,
    end: field.selectionEnd ?? null
  };
}

function restoreFocus(snapshot: FocusSnapshot): void {
  const candidates = appEl.querySelectorAll<HTMLElement>("input,select,textarea,button");
  for (const el of candidates) {
    if (focusKey(el) !== snapshot.key) continue;
    const field = el as HTMLInputElement;
    const stateDriven = STATE_DRIVEN_FIELDS.has(el.dataset.field || "");
    if (!stateDriven && (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) &&
      field.type !== "checkbox" && field.type !== "radio" && field.value !== snapshot.value) {
      field.value = snapshot.value;
    }
    el.focus({ preventScroll: true });
    if ((el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) && snapshot.start !== null) {
      try {
        el.setSelectionRange(snapshot.start, snapshot.end ?? snapshot.start);
      } catch {
        // 某些输入类型不支持选区，忽略。
      }
    }
    return;
  }
}

interface FormFieldSnapshot {
  key: string;
  value: string;
  checked: boolean;
}

function formFieldKey(el: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement): string {
  const form = el.form;
  return [form?.dataset.form || "", form?.dataset.id || "", el.name || "", el.id || ""].join("|");
}

// 由 state 驱动的表单字段（输入即写回 state 再整页渲染），不能再用旧快照覆盖。
const STATE_DRIVEN_FIELDS = new Set(["vault-category-prompt"]);

// 轮询会整页重建 DOM。没有被 state 接管的小表单（密码库新增、密码弹层等）
// 必须在重建前后搬运输入值，否则用户输到一半的内容会丢。
function captureFormFields(): FormFieldSnapshot[] {
  const out: FormFieldSnapshot[] = [];
  appEl.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>(
    "form[data-form] input, form[data-form] textarea, form[data-form] select"
  ).forEach((el) => {
    if (el instanceof HTMLInputElement && el.type === "file") return;
    if (STATE_DRIVEN_FIELDS.has(el.dataset.field || "")) return;
    out.push({
      key: formFieldKey(el),
      value: el instanceof HTMLInputElement && (el.type === "checkbox" || el.type === "radio") ? "" : el.value,
      checked: el instanceof HTMLInputElement ? el.checked : false
    });
  });
  return out;
}

function restoreFormFields(snapshots: FormFieldSnapshot[]): void {
  const byKey = new Map(snapshots.map((snapshot) => [snapshot.key, snapshot]));
  appEl.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>(
    "form[data-form] input, form[data-form] textarea, form[data-form] select"
  ).forEach((el) => {
    if (STATE_DRIVEN_FIELDS.has(el.dataset.field || "")) return;
    const snapshot = byKey.get(formFieldKey(el));
    if (!snapshot) return;
    if (el instanceof HTMLInputElement && (el.type === "checkbox" || el.type === "radio")) {
      el.checked = snapshot.checked;
      return;
    }
    if (el.value !== snapshot.value) el.value = snapshot.value;
  });
}

let composing = false;
let renderDeferred = false;

function render(): void {
  if (composing) {
    renderDeferred = true;
    return;
  }
  const state = store.get();
  const focus = captureFocus();
  const formFields = captureFormFields();
  const pickerList = appEl.querySelector<HTMLElement>(".picker-list");
  const pickerScroll = pickerList?.scrollTop ?? 0;
  const advancedOpen = Array.from(appEl.querySelectorAll<HTMLDetailsElement>("details.advanced"),
    (details) => details.open);
  document.documentElement.dataset.theme = state.prefs.theme;
  const main = appEl.querySelector<HTMLElement>(".main");
  const scrollTop = main?.scrollTop ?? 0;
  const vaultWrap = appEl.querySelector<HTMLElement>("[data-vault-table]");
  if (vaultWrap) setVaultScrollViewport(vaultWrap.scrollTop, vaultWrap.clientHeight);
  appEl.innerHTML = renderApp(state);
  const nextMain = appEl.querySelector<HTMLElement>(".main");
  if (nextMain) nextMain.scrollTop = scrollTop;
  const nextPickerList = appEl.querySelector<HTMLElement>(".picker-list");
  if (nextPickerList) nextPickerList.scrollTop = pickerScroll;
  const nextVaultWrap = appEl.querySelector<HTMLElement>("[data-vault-table]");
  if (nextVaultWrap) {
    const reset = consumeVaultScrollReset();
    if (reset) {
      nextVaultWrap.scrollTop = 0;
      nextVaultWrap.scrollLeft = vaultWrap?.scrollLeft ?? 0;
    } else if (vaultWrap) {
      nextVaultWrap.scrollTop = vaultWrap.scrollTop;
    }
    setVaultScrollViewport(nextVaultWrap.scrollTop, nextVaultWrap.clientHeight);
    syncVaultTable(nextVaultWrap, state);
  }
  appEl.querySelectorAll<HTMLInputElement>('input[data-indeterminate="1"]').forEach((input) => {
    input.indeterminate = true;
  });
  appEl.querySelectorAll<HTMLDetailsElement>("details.advanced").forEach((details, index) => {
    details.open = advancedOpen[index] ?? false;
  });
  restoreFormFields(formFields);
  if (focus) restoreFocus(focus);
}

function syncVaultSelection(): void {
  const s = store.get();
  const selected = new Set(s.vaultSelected);
  const wrap = appEl.querySelector<HTMLElement>("[data-vault-table]");
  if (!wrap) return;
  const head = wrap.querySelector<HTMLInputElement>('[data-action="vault-select-all"]');
  if (head) {
    let visibleSelected = 0;
    const visible = filteredVault(s);
    for (const entry of visible) {
      if (selected.has(entry.id)) visibleSelected += 1;
    }
    head.checked = visible.length > 0 && visibleSelected === visible.length;
    head.indeterminate = visibleSelected > 0 && visibleSelected < visible.length;
  }
  wrap.querySelectorAll<HTMLInputElement>('[data-action="vault-select-row"]').forEach((checkbox) => {
    const checked = selected.has(checkbox.dataset.id || "");
    checkbox.checked = checked;
    checkbox.closest("tr")?.classList.toggle("selected", checked);
  });
  const bar = appEl.querySelector(".vault-bulkbar");
  if (bar) bar.outerHTML = renderVaultBulkBar(s);
}

function showToast(message: string): void {
  if (toastTimer) window.clearTimeout(toastTimer);
  store.set({ toast: message });
  toastTimer = window.setTimeout(() => store.set({ toast: null }), 2800);
}

function navigate(route: Route): void {
  const state = store.get();
  if (state.route !== route) {
    if (route === "vault") resetVaultScroll();
    store.set({ route });
  }
  if (window.location.hash !== "#/" + route) window.location.hash = "#/" + route;
  const main = appEl.querySelector<HTMLElement>(".main");
  if (main) main.scrollTop = 0;
  if (route === "vault") void refreshVault();
}

function scopeBatch(s: AppState): ArchiveItem[] {
  if (s.scope === "current") {
    const current = currentArchive(s);
    return current ? [current] : [];
  }
  return s.inbox.filter((archive) => s.selectedIds.includes(archive.id));
}

function patchSelectedOptions(mutator: (archive: ArchiveItem) => ArchiveItem): void {
  const s = store.get();
  const batch = scopeBatch(s);
  if (!batch.length) return;
  const ids = new Set(batch.map((archive) => archive.id));
  store.set({
    inbox: s.inbox.map((archive) => ids.has(archive.id) ? mutator(archive) : archive)
  });
}

function insertArchives(archives: ArchiveItem[]): number {
  if (!archives.length) return 0;
  const s = store.get();
  const existing = new Set(s.inbox.map((archive) => archive.path));
  const fresh = archives.filter((archive) => !existing.has(archive.path));
  if (!fresh.length) {
    showToast("选中的包已在入箱中");
    return 0;
  }
  const first = fresh[0];
  store.set({
    inbox: [...fresh, ...s.inbox],
    selectedIds: [...new Set([...fresh.map((archive) => archive.id), ...s.selectedIds])],
    currentId: first.id,
    previewOpen: false,
    previewEntryId: null,
    previewLoading: false
  });
  return fresh.length;
}

function guessFormat(name: string): string {
  const lower = name.toLowerCase();
  if (lower.endsWith(".tar.zst")) return "tar.zst";
  if (lower.endsWith(".tar.lz4")) return "tar.lz4";
  if (lower.endsWith(".tar.br")) return "tar.br";
  if (lower.endsWith(".tar.gz") || lower.endsWith(".tgz")) return "tar.gz";
  if (lower.endsWith(".tar.bz2")) return "tar.bz2";
  if (lower.endsWith(".tar.xz")) return "tar.xz";
  if (/\.(7z|zip|rar|tar|gz|bz2|xz|zst|lz4|br)$/.test(lower)) {
    return (lower.split(".").pop() || "zip");
  }
  if (/\.(001|z01|r00|part1)$/.test(lower)) return "7z";
  return "zip";
}

function fileBase(path: string): string {
  const parts = path.split(/[\\/]/).filter(Boolean);
  return parts.pop() || path;
}

function newArchive(path: string, size: number, volumes?: { first: number; total: number }, name?: string): ArchiveItem {
  const s = store.get();
  return {
    id: "arc-" + path,
    name: name || fileBase(path),
    path,
    format: guessFormat(path),
    sizeBytes: size,
    itemCount: 0,
    volumes,
    options: {
      smartExtract: s.prefs.smartExtract,
      deleteSource: s.prefs.deleteAfter,
      encoding: s.prefs.encoding
    },
    files: [],
    loading: false
  };
}

function archiveFromScan(pkg: ScanPackage): ArchiveItem {
  return newArchive(pkg.path, pkg.size, pkg.isVolume ? { first: 1, total: pkg.total } : undefined, pkg.name);
}

function packageStem(path: string): string {
  let base = fileBase(path);
  for (let i = 0; i < 3; i++) {
    const next = base
      .replace(/\.(part\d+\.rar|[rz]\d{2}|\d{3})$/i, "")
      .replace(/\.(7z|zip|rar|tar|gz|tgz|bz2|tbz2?|xz|txz|zst|tzst|lz4|tlz4|br|tbr)$/i, "");
    if (next === base) break;
    base = next;
  }
  return base;
}

// 文件管理器“用智能解压打开”会带 ?path=；扫所在目录后按包名主干归组入箱。
async function openRequestedFile(): Promise<void> {
  const requested = new URLSearchParams(window.location.search).get("path");
  if (!requested) return;
  window.history.replaceState(null, "", window.location.pathname + window.location.hash);
  const path = requested.replace(/\/+$/, "");
  const slash = path.lastIndexOf("/");
  if (slash <= 0) return;
  const dir = path.slice(0, slash) || "/";
  try {
    const result = await scanFolder(dir);
    const stem = packageStem(path);
    const pkg = result.packages.find((item) => item.path === path)
      ?? result.packages.find((item) => packageStem(item.path) === stem);
    if (!pkg) {
      showToast("没有找到可处理的压缩包：" + fileBase(path));
      return;
    }
    if (pkg.missingFirst || (pkg.missing && pkg.missing.length)) {
      showToast("缺少分卷，无法加入：" + pkg.name);
      return;
    }
    if (insertArchives([archiveFromScan(pkg)])) showToast("已加入入箱：" + pkg.name);
  } catch (error) {
    showToast("打开文件失败：" + errorText(error));
  }
}

interface TreeDraft {
  dirs: Map<string, FileNode>;
  roots: FileNode[];
}

function buildTree(entries: ArchiveEntry[]): FileNode[] {
  const draft: TreeDraft = { dirs: new Map(), roots: [] };
  const ensureDir = (parts: string[]): FileNode[] => {
    let list = draft.roots;
    let path = "";
    for (const part of parts) {
      path = path ? path + "/" + part : part;
      let node = draft.dirs.get(path);
      if (!node) {
        node = { id: "d-" + path, name: part, kind: "dir", children: [] };
        draft.dirs.set(path, node);
        list.push(node);
      }
      list = node.children!;
    }
    return list;
  };
  for (const entry of entries) {
    const parts = entry.nameDisplay.split(/[\\/]/).filter(Boolean);
    if (!parts.length) continue;
    if (entry.isDir) {
      ensureDir(parts);
      continue;
    }
    const name = parts.pop()!;
    const list = ensureDir(parts);
    list.push({
      id: "e-" + entry.index,
      entryId: entry.index,
      name,
      kind: "file",
      size: entry.size
    });
  }
  return draft.roots;
}

function patchArchive(id: string, patch: Partial<ArchiveItem>): void {
  const s = store.get();
  store.set({ inbox: s.inbox.map((archive) => archive.id === id ? { ...archive, ...patch } : archive) });
}

function patchNode(nodes: FileNode[], id: string, patch: Partial<FileNode>): FileNode[] {
  return nodes.map((node) => {
    if (node.id === id) return { ...node, ...patch };
    if (node.children) return { ...node, children: patchNode(node.children, id, patch) };
    return node;
  });
}

function openPasswordPrompt(archiveId: string, message: string): void {
  store.set({
    passwordPrompt: { open: true, archiveId, message, password: "", save: false }
  });
}

async function refreshArchive(id: string, keepPreview = false): Promise<void> {
  const s = store.get();
  const archive = s.inbox.find((item) => item.id === id);
  if (!archive) return;
  const keepPreviewId = keepPreview ? s.previewEntryId : null;
  patchArchive(id, { loading: true, error: undefined });
  try {
    const page = await loadEntries(archive.path, {
      password: archive.password,
      encoding: archive.options.encoding
    });
    const current = store.get().inbox.find((item) => item.id === id);
    if (!current) return;
    const selected = currentArchive(store.get());
    patchArchive(id, {
      files: buildTree(page.entries),
      itemCount: page.total,
      fingerprint: page.fingerprint,
      encodingMeta: {
        detected: page.encodingDetected,
        confidence: page.confidence,
        needsFix: page.needsFix,
        manual: page.encodingManual
      },
      loaded: true,
      loading: false,
      error: undefined
    });
    // 带密码读取成功会在服务端记一次使用，同步刷新密码库的使用记录。
    if (archive.password) void refreshVault();
    if (selected?.id === id) {
      if (keepPreviewId) {
        store.set({ previewEntryId: keepPreviewId, previewOpen: true, previewLoading: true });
        void openPreview(keepPreviewId);
      } else {
        store.set({ previewEntryId: null, previewLoading: false });
      }
    }
  } catch (error) {
    if (error instanceof ApiError && (error.code === "PASSWORD_REQUIRED" || error.code === "PASSWORD_WRONG")) {
      patchArchive(id, { loading: false, error: "需要密码" });
      const state = store.get();
      const batch = state.scope === "current" ? 1 : state.selectedIds.length;
      const message = batch > 1
        ? error.message + "；本批其余 " + (batch - 1) + " 个包会复用该密码"
        : error.message;
      openPasswordPrompt(id, message);
      return;
    }
    patchArchive(id, { loading: false, error: errorText(error) });
  }
}

async function openPreview(nodeId: string): Promise<void> {
  const s = store.get();
  const current = currentArchive(s);
  if (!current) return;
  const node = findNode(current.files, nodeId);
  if (!node || node.kind !== "file" || node.entryId == null) return;
  const seq = ++previewSeq;
  store.set({ previewEntryId: nodeId, previewOpen: true, previewLoading: true });
  try {
    const data = await loadPreview({
      path: current.path,
      entryId: node.entryId,
      password: current.password,
      encoding: current.options.encoding
    });
    if (seq !== previewSeq) return;
    const latest = store.get().inbox.find((archive) => archive.id === current.id);
    if (!latest) return;
    patchArchive(current.id, {
      files: patchNode(latest.files, nodeId, { preview: data, previewError: undefined })
    });
    store.set({ previewLoading: false });
  } catch (error) {
    if (seq !== previewSeq) return;
    const latest = store.get().inbox.find((archive) => archive.id === current.id);
    if (!latest) return;
    patchArchive(current.id, {
      files: patchNode(latest.files, nodeId, { previewError: errorText(error) })
    });
    store.set({ previewLoading: false });
  }
}

async function navigatePicker(path: string): Promise<void> {
  const s = store.get();
  const seq = ++pickerSeq;
  store.set({ picker: { ...s.picker, path, loading: true, error: null, entries: [] } });
  try {
    const result = await listDir(path);
    if (seq !== pickerSeq) return;
    const current = store.get().picker;
    if (!current.open) return;
    store.set({
      picker: { ...current, path: result.path, entries: result.entries, loading: false, error: null }
    });
  } catch (error) {
    if (seq !== pickerSeq) return;
    const current = store.get().picker;
    store.set({ picker: { ...current, loading: false, error: errorText(error) } });
  }
}

function openPicker(mode: "file" | "folder", purpose: PickerPurpose): void {
  const s = store.get();
  const start = purpose === "dest-extract" && s.extract.dest
    ? s.extract.dest
    : purpose === "dest-compress" && s.compress.dest
      ? s.compress.dest
      : (s.context.accessibleFolders[0] || s.prefs.defaultDir || "/");
  store.set({
    picker: { open: true, mode, purpose, path: start, entries: [], loading: true, error: null, selected: [] }
  });
  void navigatePicker(start);
}

function closePicker(): void {
  const s = store.get();
  store.set({ picker: { ...s.picker, open: false, loading: false, error: null, selected: [] } });
}

async function registerPickedPaths(paths: string[]): Promise<void> {
  try {
    await authorizePaths(paths);
  } catch (error) {
    showToast("登记文件授权失败：" + errorText(error));
  }
}

async function scanFolderIntoInbox(path: string): Promise<number | null> {
  try {
    const result = await scanFolder(path);
    const usable = result.packages.filter((pkg) => !pkg.missingFirst && !(pkg.missing && pkg.missing.length));
    const skipped = result.packages.length - usable.length;
    const archives = usable.map(archiveFromScan);
    if (!archives.length) {
      showToast(skipped ? "这个目录的压缩包都缺卷，未加入" : "这个目录第一层没有压缩包");
      return 0;
    }
    const added = insertArchives(archives);
    if (added) showToast("已扫描到 " + added + " 个包" + (skipped ? "，跳过 " + skipped + " 个缺卷包" : ""));
    return added;
  } catch (error) {
    showToast("扫描失败：" + errorText(error));
    return null;
  }
}

async function pickAndAddArchives(): Promise<void> {
  const paths = await pickArchiveFiles();
  if (paths === null) {
    openPicker("file", "archive");
    return;
  }
  if (!paths.length) return;
  await registerPickedPaths(paths);
  const added = insertArchives(paths.map((path) => newArchive(path, 0)));
  if (added) showToast("已加入入箱：" + added + " 个包");
}

async function pickAndScanFolder(): Promise<void> {
  const paths = await pickFolder("选择要扫描的文件夹");
  if (paths === null) {
    openPicker("folder", "scan");
    return;
  }
  if (!paths.length) return;
  await registerPickedPaths(paths);
  await scanFolderIntoInbox(paths[0]);
}

async function pickAndSetDest(target: "extract" | "compress"): Promise<void> {
  const paths = await pickFolder(target === "compress" ? "选择压缩输出目录" : "选择解压目录");
  if (paths === null) {
    openPicker("folder", target === "compress" ? "dest-compress" : "dest-extract");
    return;
  }
  if (!paths.length) return;
  await registerPickedPaths(paths);
  const dest = paths[0];
  const s = store.get();
  if (target === "extract") {
    store.set({ extract: { ...s.extract, destMode: "custom", dest } });
  } else {
    store.set({ compress: { ...s.compress, dest } });
  }
  showToast((target === "extract" ? "解压到 " : "保存到 ") + dest);
}

async function pickAndAddCompressSources(kind: "files" | "folder"): Promise<void> {
  const paths = kind === "files" ? await pickSourceFiles() : await pickFolder("选择要压缩的文件夹");
  if (paths === null) {
    openPicker(kind === "files" ? "file" : "folder", kind === "files" ? "compress-files" : "compress-folder");
    return;
  }
  if (!paths.length) return;
  await registerPickedPaths(paths);
  const s = store.get();
  const sources = [...new Set([...s.compress.sources, ...paths])];
  store.set({ compress: { ...s.compress, sources } });
  showToast("已添加 " + paths.length + " 项到来源");
}

function withPickerGuard(fn: () => Promise<void>): void {
  if (picking) {
    showToast("选择器正在打开，请稍候");
    return;
  }
  picking = true;
  void fn().finally(() => { picking = false; });
}

async function confirmPicker(): Promise<void> {
  const s = store.get();
  const picker = s.picker;
  if (picker.purpose === "dest-extract") {
    store.set({ extract: { ...s.extract, destMode: "custom", dest: picker.path } });
    closePicker();
    showToast("解压到 " + picker.path);
    return;
  }
  if (picker.purpose === "dest-compress") {
    store.set({ compress: { ...s.compress, dest: picker.path } });
    closePicker();
    showToast("保存到 " + picker.path);
    return;
  }
  if (picker.purpose === "compress-folder") {
    const sources = s.compress.sources.includes(picker.path)
      ? s.compress.sources
      : [...s.compress.sources, picker.path];
    store.set({ compress: { ...s.compress, sources } });
    closePicker();
    showToast("已添加文件夹：" + picker.path);
    return;
  }
  if (picker.purpose === "compress-files") {
    if (!picker.selected.length) {
      showToast("先勾选文件");
      return;
    }
    const sources = [...new Set([...s.compress.sources, ...picker.selected])];
    store.set({ compress: { ...s.compress, sources } });
    closePicker();
    showToast("已添加 " + picker.selected.length + " 个文件");
    return;
  }
  if (picker.mode === "file") {
    if (!picker.selected.length) {
      showToast("先勾选压缩包");
      return;
    }
    const archives = picker.selected.map((path) => {
      const entry = picker.entries.find((item) => item.path === path);
      return newArchive(path, entry?.size || 0);
    });
    const added = insertArchives(archives);
    closePicker();
    if (added) showToast("已加入入箱：" + added + " 个包");
    return;
  }
  const added = await scanFolderIntoInbox(picker.path);
  if (added !== null) closePicker();
}

// 用户输入过的密码默认记住：默认分类里已有同一密码时不重复新增。
async function rememberPassword(_name: string, password: string, silent = false): Promise<boolean> {
  if (!password) return false;
  const current = store.get();
  if (current.vault.some((entry) => entry.password === password && (entry.tags[0] || "default") === "default")) return false;
  try {
    const entry = await addVaultEntry(password);
    store.set({ vault: [...store.get().vault, entry] });
    if (!silent) showToast("密码已存入密码库");
    return true;
  } catch (error) {
    showToast("保存密码失败：" + errorText(error));
    return false;
  }
}

async function startExtract(): Promise<void> {
  const s = store.get();
  if (s.submittingExtract) return;
  const batch = scopeBatch(s);
  if (!batch.length) {
    showToast("先勾选要解压的包");
    return;
  }
  const notReady = batch.find((archive) => archive.loading && !archive.loaded);
  if (notReady) {
    showToast("还在读取 " + notReady.name + "，稍后再试");
    return;
  }
  store.set({ submittingExtract: true });
  let result;
  try {
    result = await createExtractJobs(batch, s.extract);
  } catch (error) {
    store.set({ submittingExtract: false });
    showToast("提交失败：" + errorText(error));
    return;
  }
  store.set({ submittingExtract: false });
  const { jobs, rejected } = result;
  if (s.extract.password && s.extract.savePassword) {
    const title = batch.length === 1 ? batch[0].name : batch[0].name + " 等 " + batch.length + " 个";
    void rememberPassword(title, s.extract.password, true);
  }
  if (rejected.length) {
    const reasons = rejected.slice(0, 3).map((item) => item.message || item.path || item.code || "未知原因");
    const more = rejected.length > reasons.length ? " 等" : "";
    showToast("已加入 " + jobs.length + " 个；拒绝 " + rejected.length + " 个：" + reasons.join("；") + more);
  } else {
    showToast("已加入队列：" + jobs.length + " 个解压任务");
  }
  if (!jobs.length) return;
  // 已受理的包从入箱移除；被拒绝的仍留在界面，方便改正后重试。
  const rejectedPaths = new Set(rejected.map((item) => item.path).filter((path): path is string => Boolean(path)));
  const doneIds = new Set(batch.filter((archive) => !rejectedPaths.has(archive.path)).map((archive) => archive.id));
  const inbox = store.get().inbox.filter((archive) => !doneIds.has(archive.id));
  const selectedIds = store.get().selectedIds.filter((id) => !doneIds.has(id));
  store.set({
    jobs: [...jobs, ...store.get().jobs],
    inbox,
    selectedIds,
    currentId: inbox.find((archive) => selectedIds.includes(archive.id))?.id || inbox[0]?.id || "",
    extract: { ...store.get().extract, password: "" },
    queueFilter: "all",
    previewOpen: false,
    previewEntryId: null,
    previewLoading: false,
    filesOpen: false
  });
  navigate("queue");
}

function sourceBaseName(path: string): string {
  const base = fileBase(path);
  const match = /^(.*)\.(7z|zip|rar|tar|gz|tgz|bz2|tbz2?|xz|txz|zst|tzst|lz4|tlz4|br|tbr)$/i.exec(base);
  return match && match[1] ? match[1] : base;
}

async function startCompress(): Promise<void> {
  const s = store.get();
  if (s.submittingCompress) return;
  const c = s.compress;
  if (!c.sources.length) {
    showToast("先添加来源");
    return;
  }
  if (!c.separate && !c.name.trim()) {
    showToast("给压缩包起个名字");
    return;
  }
  if (c.password && c.password !== c.password2) {
    showToast("两次密码不一致");
    return;
  }
  if (c.password && c.format !== "7z" && c.format !== "zip") {
    showToast("只有 7z 与 zip 支持加密");
    return;
  }
  if (!c.dest.trim()) {
    showToast("选择保存目录");
    return;
  }
  const usedNames = new Map<string, number>();
  const tasks = c.separate
    ? c.sources.map((source) => {
      const base = sourceBaseName(source);
      const count = (usedNames.get(base) || 0) + 1;
      usedNames.set(base, count);
      const name = count === 1 ? base : base + " (" + count + ")";
      return { ...c, name, password: "", password2: "", sources: [source] };
    })
    : [c];
  const created: Job[] = [];
  store.set({ submittingCompress: true });
  let failure = "";
  try {
    for (const task of tasks) {
      created.push(await createCompressJob({ ...task, password: c.password }));
    }
  } catch (error) {
    failure = errorText(error);
  }
  store.set({ submittingCompress: false });
  if (created.length) {
    const current = store.get().compress;
    // 全部受理后清空本次压缩表单；部分失败时保留来源与参数，方便重试。
    const cleared = created.length === tasks.length
      ? { ...current, sources: [], name: "", password: "", password2: "", split: "0", testAfter: false, separate: false, savePassword: true }
      : current;
    store.set({ jobs: [...created, ...store.get().jobs], queueFilter: "all", compress: cleared });
    navigate("queue");
    if (c.password && c.savePassword) {
      const title = c.name.trim() || sourceBaseName(c.sources[0]);
      void rememberPassword(title, c.password, true);
    }
  }
  if (failure) {
    showToast(created.length
      ? "部分任务已加入（" + created.length + " 个），其余提交失败：" + failure
      : "提交失败：" + failure);
    return;
  }
  showToast("已加入压缩队列：" + created.length + " 个任务");
}

async function toggleMock(): Promise<void> {
  const s = store.get();
  const next = !s.mock;
  const route = s.route;
  setMockMode(next);
  try {
    const data = await bootstrapApi();
    const nextState = makeInitialState(data, next);
    store.set({ ...nextState, route, toast: null });
    persistMockPreference(next);
    showToast(next ? "已切换到 Mock 演示数据" : "已连接真实 API");
  } catch (error) {
    setMockMode(!next);
    showToast("真实 API 不可用：" + errorText(error));
  }
}

function setTheme(theme: Theme): void {
  const s = store.get();
  store.set({ prefs: { ...s.prefs, theme } });
  document.documentElement.dataset.theme = theme;
  try {
    window.localStorage.setItem("easyzip.theme", theme);
  } catch {
    // 忽略存储失败。
  }
  void savePrefs({ theme }).catch((error) => showToast("保存主题失败：" + errorText(error)));
}

function persistPrefs(patch: Partial<Prefs>): void {
  const s = store.get();
  store.set({ prefs: { ...s.prefs, ...patch } });
  void savePrefs(patch).catch((error) => showToast("保存设置失败：" + errorText(error)));
}

function setConcurrency(value: number): void {
  if (!store.get().context.isAdmin) return;
  const next = Math.max(1, Math.min(4, value));
  store.set({ concurrency: next });
  void saveConcurrency(next).catch((error) => showToast("保存并发失败：" + errorText(error)));
}

function updateJob(updated: Job | null): void {
  if (!updated) return;
  const s = store.get();
  store.set({ jobs: s.jobs.map((job) => job.id === updated.id ? updated : job) });
}

let jobsSeq = 0;
let jobsFailures = 0;
let vaultRefreshing = false;

// 密码库的使用记录（lastUsedAt / useCount）会由解压、试库、预览在服务端更新；
// 进入密码库或停留在密码库页时重新拉取，避免界面一直显示旧的“尚未使用”。
async function refreshVault(): Promise<void> {
  if (vaultRefreshing) return;
  vaultRefreshing = true;
  try {
    const vault = await loadVault();
    const current = store.get();
    if (JSON.stringify(vault) !== JSON.stringify(current.vault)) {
      const ids = new Set(vault.map((entry) => entry.id));
      store.set({
        vault,
        vaultSelected: current.vaultSelected.filter((id) => ids.has(id))
      });
    }
  } catch {
    // 密码库刷新失败保持现有数据，下次轮询或进入页面时再试。
  } finally {
    vaultRefreshing = false;
  }
}

async function refreshJobs(): Promise<void> {
  if (document.hidden) return;
  const seq = ++jobsSeq;
  try {
    const page = await listJobs();
    if (seq !== jobsSeq) return;
    jobsFailures = 0;
    const s = store.get();
    const pageIds = new Set(page.jobs.map((job) => job.id));
    const tail = s.jobs.filter((job) => !pageIds.has(job.id));
    const jobs = [...page.jobs, ...tail];
    const patch: Partial<AppState> = {};
    if (JSON.stringify(jobs) !== JSON.stringify(s.jobs)) patch.jobs = jobs;
    if (!tail.length && s.jobsCursor !== page.nextCursor) {
      patch.jobsCursor = page.nextCursor;
    }
    if (s.apiOffline) patch.apiOffline = false;
    if (Object.keys(patch).length) store.set(patch);
    if (store.get().route === "vault") void refreshVault();
  } catch {
    // 轮询失败保持现有列表；连续三次失败才提示连接中断，避免闪断刷屏。
    jobsFailures += 1;
    if (jobsFailures >= 3 && !store.get().apiOffline) store.set({ apiOffline: true });
  }
}

async function loadEncodingPlan(jobId: string, encoding: string): Promise<void> {
  const prompt = store.get().encodingPrompt;
  if (!prompt.open || prompt.jobId !== jobId) return;
  store.set({ encodingPrompt: { ...prompt, encoding, loading: true, error: "", plan: null } });
  try {
    const plan = await fetchEncodingPlan(jobId, encoding);
    const cur = store.get().encodingPrompt;
    if (cur.jobId !== jobId) return;
    store.set({ encodingPrompt: { ...cur, loading: false, plan } });
  } catch (error) {
    const cur = store.get().encodingPrompt;
    store.set({ encodingPrompt: { ...cur, loading: false, error: errorText(error), plan: null } });
  }
}

async function submitEncodingRemedy(): Promise<void> {
  const prompt = store.get().encodingPrompt;
  if (!prompt.open || !prompt.plan?.allowed || prompt.applying) return;
  store.set({ encodingPrompt: { ...prompt, applying: true, error: "" } });
  try {
    const result = await applyEncodingFix(prompt.jobId, prompt.encoding);
    const cur = store.get().encodingPrompt;
    store.set({ encodingPrompt: { ...cur, open: false, applying: false, plan: null } });
    showToast("已重命名 " + (result.applied ?? 0) + " 个条目" +
      (result.failed ? "，" + result.failed + " 个失败" : ""));
    void refreshJobs();
  } catch (error) {
    const cur = store.get().encodingPrompt;
    store.set({ encodingPrompt: { ...cur, applying: false, error: errorText(error) } });
  }
}

async function loadMoreJobs(): Promise<void> {
  const cursor = store.get().jobsCursor;
  if (!cursor) return;
  try {
    const page = await listJobs(cursor);
    const s = store.get();
    const seen = new Set(s.jobs.map((job) => job.id));
    store.set({
      jobs: [...s.jobs, ...page.jobs.filter((job) => !seen.has(job.id))],
      jobsCursor: page.nextCursor
    });
  } catch (error) {
    showToast("加载更多失败：" + errorText(error));
  }
}

function handleDragStart(event: DragEvent): void {
  const jobRow = (event.target as HTMLElement).closest<HTMLElement>(".job-card[data-reorder='1']");
  if (jobRow) {
    dragJobId = jobRow.dataset.jobId || "";
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = "move";
      event.dataTransfer.setData("text/plain", dragJobId);
    }
    return;
  }
  const row = (event.target as HTMLElement).closest<HTMLElement>(".pkg");
  dragArchiveId = row?.dataset.id || "";
  if (row && event.dataTransfer) event.dataTransfer.effectAllowed = "move";
}

function handleDragOver(event: DragEvent): void {
  if (dragJobId) {
    const jobRow = (event.target as HTMLElement).closest<HTMLElement>(".job-card[data-reorder='1']");
    if (!jobRow || jobRow.dataset.jobId === dragJobId) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
    return;
  }
  const row = (event.target as HTMLElement).closest<HTMLElement>(".pkg");
  if (!row || !dragArchiveId || row.dataset.id === dragArchiveId) return;
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
}

function handleDrop(event: DragEvent): void {
  event.preventDefault();
  if (dragJobId) {
    const row = (event.target as HTMLElement).closest<HTMLElement>(".job-card[data-reorder='1']");
    const targetJobId = row?.dataset.jobId || "";
    const sourceJobId = dragJobId;
    dragJobId = "";
    if (!targetJobId || targetJobId === sourceJobId) return;
    const s = store.get();
    const reorderable = s.jobs.filter((job) => job.state === "queued" || job.state === "waiting_password");
    const from = reorderable.findIndex((job) => job.id === sourceJobId);
    const to = reorderable.findIndex((job) => job.id === targetJobId);
    if (from < 0 || to < 0) return;
    const [moved] = reorderable.splice(from, 1);
    reorderable.splice(to, 0, moved);
    const order = reorderable.map((job) => job.id);
    const byId = new Map(s.jobs.map((job) => [job.id, job]));
    const next = [...s.jobs];
    const current = next.findIndex((job) => job.id === sourceJobId);
    const target = next.findIndex((job) => job.id === targetJobId);
    if (current >= 0 && target >= 0) {
      next.splice(current, 1);
      next.splice(target, 0, byId.get(sourceJobId)!);
      store.set({ jobs: next });
    }
    void reorderJobs(order)
      .then((jobs) => {
        if (!jobs.length) return;
        const updated = new Map(jobs.map((job) => [job.id, job]));
        const latest = store.get().jobs.map((job) => updated.get(job.id) || job);
        store.set({ jobs: latest });
      })
      .catch((error) => {
        showToast("调整顺序失败：" + errorText(error));
        void refreshJobs();
      });
    return;
  }
  const row = (event.target as HTMLElement).closest<HTMLElement>(".pkg");
  const targetId = row?.dataset.id || "";
  const sourceId = dragArchiveId;
  dragArchiveId = "";
  if (!sourceId || !targetId || sourceId === targetId) return;
  const inbox = [...store.get().inbox];
  const from = inbox.findIndex((archive) => archive.id === sourceId);
  const to = inbox.findIndex((archive) => archive.id === targetId);
  if (from < 0 || to < 0) return;
  const [moved] = inbox.splice(from, 1);
  inbox.splice(to, 0, moved);
  store.set({ inbox });
}

function downloadText(name: string, text: string, type = "application/json"): void {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 0);
}

async function reloadVault(): Promise<void> {
  const vault = await loadVault();
  const current = store.get();
  const ids = new Set(vault.map((entry) => entry.id));
  store.set({ vault, vaultSelected: current.vaultSelected.filter((id) => ids.has(id)) });
}

function closeCategoryPrompt(): void {
  store.set({
    vaultCategoryPrompt: { open: false, ids: [], imported: 0, fileName: "", category: "" }
  });
}

async function applyImportedCategory(raw: string): Promise<void> {
  const prompt = store.get().vaultCategoryPrompt;
  if (!prompt.open || !prompt.ids.length) {
    closeCategoryPrompt();
    return;
  }
  const category = raw.trim() || "default";
  try {
    const updated = await setVaultCategory(prompt.ids, category);
    closeCategoryPrompt();
    await reloadVault();
    showToast("已将 " + updated + " 条密码归入分类：" + category);
  } catch (error) {
    showToast("设置分类失败：" + errorText(error));
  }
}

async function handleVaultImport(file: File): Promise<void> {
  try {
    const result = await importVault(file);
    const vault = await loadVault();
    store.set({ vault, vaultTemplatesOpen: false });
    showToast("导入完成：新增 " + result.imported +
      "，跳过 " + result.skipped + (result.invalid?.length ? "，无效 " + result.invalid.length : ""));
    const ids = result.importedIds || [];
    if (result.needsCategory && ids.length) {
      store.set({
        vaultCategoryPrompt: { open: true, ids, imported: ids.length, fileName: file.name, category: "" }
      });
    }
  } catch (error) {
    showToast("导入失败：" + errorText(error));
  }
}

function handleClick(event: Event): void {
  const target = (event.target as HTMLElement).closest<HTMLElement>("[data-action]");
  if (!target) return;
  const action = target.dataset.action || "";
  const id = target.dataset.id || "";
  switch (action) {
    case "nav":
      navigate((target.dataset.route || "extract") as Route);
      break;
    case "select-package": {
      const s = store.get();
      const archive = s.inbox.find((item) => item.id === id);
      if (!archive) break;
      previewSeq += 1;
      store.set({ currentId: archive.id, previewEntryId: null, previewOpen: false, previewLoading: false });
      break;
    }
    case "toggle-select":
    case "select-all":
      break;
    case "add-files":
      withPickerGuard(pickAndAddArchives);
      break;
    case "add-folder":
      withPickerGuard(pickAndScanFolder);
      break;
    case "pick-dest":
      withPickerGuard(() => pickAndSetDest(target.dataset.target === "compress" ? "compress" : "extract"));
      break;
    case "picker-close":
      closePicker();
      break;
    case "picker-up": {
      const picker = store.get().picker;
      const parts = picker.path.replace(/\/+$/, "").split("/");
      parts.pop();
      const parent = parts.join("/") || "/";
      void navigatePicker(parent);
      break;
    }
    case "picker-dir": {
      const path = target.dataset.path || "";
      if (path) void navigatePicker(path);
      break;
    }
    case "picker-go": {
      const input = appEl.querySelector<HTMLInputElement>("#picker-path");
      if (input) void navigatePicker(input.value.trim() || "/");
      break;
    }
    case "picker-confirm":
      void confirmPicker();
      break;
    case "password-cancel":
      store.set({
        passwordPrompt: { open: false, archiveId: "", message: "", password: "", save: false }
      });
      break;
    case "clear-inbox":
      if (window.confirm("清空入箱？不会删除磁盘文件。")) {
        store.set({ inbox: [], selectedIds: [], currentId: "", previewEntryId: null });
      }
      break;
    case "remove-current": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      const inbox = s.inbox.filter((archive) => archive.id !== current.id);
      const selectedIds = s.selectedIds.filter((selected) => selected !== current.id);
      const next = inbox.find((archive) => selectedIds.includes(archive.id)) ?? inbox[0];
      store.set({
        inbox,
        selectedIds,
        currentId: next?.id || "",
        previewEntryId: null
      });
      break;
    }
    case "reread": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      store.set({ filesOpen: true });
      void refreshArchive(current.id);
      showToast("正在重新读取 " + current.name);
      break;
    }
    case "preview-toggle":
      store.set({ previewOpen: !store.get().previewOpen });
      break;
    case "toggle-files": {
      const s = store.get();
      const current = currentArchive(s);
      const open = !s.filesOpen;
      store.set({ filesOpen: open, previewOpen: open ? s.previewOpen : false });
      if (open && current && !current.loaded && !current.loading) void refreshArchive(current.id);
      break;
    }
    case "use-password": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      if (!s.extract.password) {
        showToast("先在「统一密码」里输入密码");
        break;
      }
      patchArchive(current.id, { password: s.extract.password, error: undefined });
      store.set({ filesOpen: true });
      if (s.extract.savePassword) void rememberPassword(current.name, s.extract.password, true);
      void refreshArchive(current.id);
      break;
    }
    case "open-vault": {
      navigate("vault");
      break;
    }
    case "vault-filter": {
      const value = target.dataset.category || "";
      const s = store.get();
      let next: string[];
      if (!value) {
        next = [];
      } else if (s.vaultCategories.includes(value)) {
        next = s.vaultCategories.filter((tag) => tag !== value);
      } else {
        next = [...s.vaultCategories, value];
      }
      resetVaultScroll();
      store.set({ vaultCategories: next });
      break;
    }
    case "vault-clear-filter":
      resetVaultScroll();
      store.set({ vaultQuery: "", vaultCategories: [], vaultSource: "" });
      break;
    case "vault-sort": {
      const key = (target.dataset.key || "createdAt") as VaultSortKey;
      const s = store.get();
      resetVaultScroll();
      if (s.vaultSortKey === key) {
        store.set({ vaultSortDir: s.vaultSortDir === "asc" ? "desc" : "asc" });
      } else {
        const descFirst = key === "useCount" || key === "lastUsedAt" || key === "createdAt" || key === "updatedAt";
        store.set({ vaultSortKey: key, vaultSortDir: descFirst ? "desc" : "asc" });
      }
      break;
    }
    case "vault-select-visible": {
      const s = store.get();
      const ids = filteredVault(s).map((entry) => entry.id);
      store.setSilent({ vaultSelected: [...new Set([...s.vaultSelected, ...ids])] });
      syncVaultSelection();
      break;
    }
    case "vault-clear-selection":
      store.setSilent({ vaultSelected: [] });
      syncVaultSelection();
      break;
    case "vault-batch-delete": {
      const s = store.get();
      const ids = [...new Set(s.vaultSelected)];
      if (!ids.length) break;
      if (!window.confirm("从密码库删除选中的 " + ids.length + " 条密码？此操作不可恢复。")) break;
      void deleteVaultEntries(ids).then(async (deleted) => {
        const gone = new Set(ids);
        const current = store.get();
        store.set({
          vault: current.vault.filter((entry) => !gone.has(entry.id)),
          vaultSelected: current.vaultSelected.filter((id) => !gone.has(id))
        });
        showToast("已删除 " + deleted + " 条密码");
        await refreshVault();
      }).catch((error) => showToast("批量删除失败：" + errorText(error)));
      break;
    }
    case "vault-templates-open":
      store.set({ vaultTemplatesOpen: true });
      break;
    case "vault-templates-close":
      store.set({ vaultTemplatesOpen: false });
      break;
    case "vault-template-download": {
      const key = (target.dataset.tpl || "json") as VaultTemplateFormat;
      const tpl = vaultTemplates[key];
      if (!tpl) break;
      downloadText(tpl.fileName, tpl.content, tpl.mime + ";charset=utf-8");
      showToast("已下载 " + tpl.label + " 模板");
      break;
    }
    case "vault-category-pick": {
      const prompt = store.get().vaultCategoryPrompt;
      if (!prompt.open) break;
      store.set({ vaultCategoryPrompt: { ...prompt, category: target.dataset.category || "" } });
      break;
    }
    case "vault-category-skip":
      closeCategoryPrompt();
      showToast("已保留默认分类 default");
      break;
    case "try-vault-cat": {
      const category = target.dataset.category || "";
      const current = store.get();
      const selected = category
        ? (current.extract.tryVaultCategories.includes(category)
          ? current.extract.tryVaultCategories.filter((tag) => tag !== category)
          : [...current.extract.tryVaultCategories, category])
        : [];
      store.set({ extract: { ...current.extract, tryVaultCategories: selected } });
      persistPrefs({ tryVaultCategories: selected });
      break;
    }
    case "vault-copy": {
      const entry = store.get().vault.find((item) => item.id === id);
      if (!entry) break;
      if (!navigator.clipboard) {
        showToast("当前环境不支持复制，请显示密码后手动复制");
        break;
      }
      void navigator.clipboard.writeText(entry.password).then(
        () => showToast("密码已复制"),
        () => showToast("复制失败，请显示密码后手动复制")
      );
      break;
    }
    case "preview-entry": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      const node = findNode(current.files, id);
      if (!node || node.kind !== "file" || node.entryId == null) break;
      void openPreview(id);
      break;
    }
    case "preview-retry": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      if (s.previewEntryId) void openPreview(s.previewEntryId);
      break;
    }
    case "archive-retry": {
      const s = store.get();
      const archive = s.inbox.find((item) => item.id === id);
      if (archive) {
        store.set({ filesOpen: true });
        void refreshArchive(archive.id);
      }
      break;
    }
    case "scope": {
      const scope = target.dataset.scope === "current" ? "current" : "all";
      store.set({ scope });
      break;
    }
    case "dest-mode": {
      const mode = target.dataset.mode === "custom" ? "custom" : "here";
      const s = store.get();
      store.set({ extract: { ...s.extract, destMode: mode } });
      break;
    }
    case "start-extract":
      void startExtract();
      break;
    case "remove-source": {
      const s = store.get();
      const index = Number(id);
      store.set({ compress: { ...s.compress, sources: s.compress.sources.filter((_, i) => i !== index) } });
      break;
    }
    case "clear-sources": {
      const s = store.get();
      store.set({ compress: { ...s.compress, sources: [] } });
      break;
    }
    case "compress-add-files":
      withPickerGuard(() => pickAndAddCompressSources("files"));
      break;
    case "compress-add-folder":
      withPickerGuard(() => pickAndAddCompressSources("folder"));
      break;
    case "level": {
      const s = store.get();
      const level = Number(target.dataset.level || "5");
      store.set({ compress: { ...s.compress, level } });
      break;
    }
    case "start-compress":
      void startCompress();
      break;
    case "queue-filter": {
      const filter = (target.dataset.filter || "all") as JobFilter;
      store.set({ queueFilter: filter });
      break;
    }
    case "cancel-job": {
      const job = store.get().jobs.find((item) => item.id === id);
      if (!job) break;
      if (job.state === "running" && !window.confirm("取消正在进行的任务？已写入的文件会保留。")) break;
      void cancelJob(id).then(updateJob).catch((error) => showToast("取消失败：" + errorText(error)));
      break;
    }
    case "retry-job":
      void retryJob(id).then(updateJob).catch((error) => showToast("重试失败：" + errorText(error)));
      break;
    case "retry-delete":
      void retryDeleteSource(id).then((job) => {
        updateJob(job);
        if (job?.deleted?.length) showToast("已重试删除源文件");
      }).catch((error) => showToast("重试删除失败：" + errorText(error)));
      break;
    case "encoding-remedy": {
      const job = store.get().jobs.find((item) => item.id === id);
      if (!job) break;
      store.set({
        encodingPrompt: {
          open: true, jobId: job.id, jobName: job.name, encoding: "",
          loading: true, applying: false, error: "", plan: null
        }
      });
      void loadEncodingPlan(job.id, "");
      break;
    }
    case "encoding-remedy-close":
      store.set({
        encodingPrompt: { ...store.get().encodingPrompt, open: false, plan: null, error: "" }
      });
      break;
    case "toggle-details": {
      const s = store.get();
      store.set({ detailJobId: s.detailJobId === id ? null : id });
      break;
    }
    case "set-theme": {
      const theme: Theme = target.dataset.theme === "dark" ? "dark" : "light";
      setTheme(theme);
      break;
    }
    case "vault-delete": {
      if (!window.confirm("从密码库删除这个条目？")) break;
      void deleteVaultEntry(id).then((ok) => {
        if (!ok) return;
        const s = store.get();
        store.set({
          vault: s.vault.filter((entry) => entry.id !== id),
          vaultSelected: s.vaultSelected.filter((selected) => selected !== id)
        });
        showToast("已删除密码条目");
      }).catch((error) => showToast("删除失败：" + errorText(error)));
      break;
    }
    case "vault-import-open":
      vaultImportInput.click();
      break;
    case "vault-export":
      if (!window.confirm("导出的 JSON 文件包含明文密码，可能被他人读取。继续导出？")) break;
      void exportVault().then((data) => {
        downloadText("easyzip-vault.json", JSON.stringify(data, null, 2));
        showToast("已导出 " + data.entries.length + " 条（含明文密码）");
      }).catch((error) => showToast("导出失败：" + errorText(error)));
      break;
    case "download-diagnostics":
      void fetchDiagnostics().then((text) => {
        downloadText("easyzip-diagnostics.json", text);
        showToast("诊断信息已下载");
      }).catch((error) => showToast("诊断失败：" + errorText(error)));
      break;
    case "clear-finished": {
      if (!window.confirm("清空已完成、失败与已取消的任务记录？不会删除磁盘文件。")) break;
      void clearFinished().then((removed) => {
        const s = store.get();
        store.set({
          jobs: s.jobs.filter((job) => !["done", "failed", "cancelled"].includes(job.state)),
          jobsCursor: null
        });
        showToast("已清理 " + removed + " 个已结束任务");
      }).catch((error) => showToast("清理失败：" + errorText(error)));
      break;
    }
    case "clear-finished-all": {
      if (!window.confirm("清空所有用户的已完成、失败与已取消任务记录？")) break;
      void clearFinished("all").then((removed) => {
        const s = store.get();
        store.set({
          jobs: s.jobs.filter((job) => !["done", "failed", "cancelled"].includes(job.state)),
          jobsCursor: null
        });
        showToast("已清理 " + removed + " 个已结束任务");
      }).catch((error) => showToast("清理失败：" + errorText(error)));
      break;
    }
    case "load-more-jobs":
      void loadMoreJobs();
      break;
    case "toggle-mock":
      void toggleMock();
      break;
    case "reload-app": {
      const url = new URL(window.location.href);
      url.searchParams.set("v", store.get().context.version.app);
      window.location.replace(url.toString());
      break;
    }
    default:
      break;
  }
}

function handleChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const action = input.dataset.action || "";
  if (action === "toggle-select") {
    const s = store.get();
    const archiveId = input.dataset.id || "";
    const selected = input.checked
      ? [...new Set([...s.selectedIds, archiveId])]
      : s.selectedIds.filter((id) => id !== archiveId);
    store.set({ selectedIds: selected });
    return;
  }
  if (action === "select-all") {
    const s = store.get();
    store.set({ selectedIds: input.checked ? s.inbox.map((archive) => archive.id) : [] });
    return;
  }
  if (action === "picker-toggle-file") {
    const s = store.get();
    const path = input.dataset.path || "";
    const selected = input.checked
      ? [...new Set([...s.picker.selected, path])]
      : s.picker.selected.filter((item) => item !== path);
    store.set({ picker: { ...s.picker, selected } });
    return;
  }
  if (action === "vault-select-row") {
    const s = store.get();
    const entryId = input.dataset.id || "";
    if (!entryId) return;
    const selected = input.checked
      ? [...new Set([...s.vaultSelected, entryId])]
      : s.vaultSelected.filter((id) => id !== entryId);
    store.setSilent({ vaultSelected: selected });
    syncVaultSelection();
    return;
  }
  if (action === "vault-select-all") {
    const s = store.get();
    const visibleIds = filteredVault(s).map((entry) => entry.id);
    const selected = new Set(s.vaultSelected);
    if (input.checked) visibleIds.forEach((id) => selected.add(id));
    else visibleIds.forEach((id) => selected.delete(id));
    store.setSilent({ vaultSelected: [...selected] });
    syncVaultSelection();
    return;
  }
  if (action === "vault-batch-category") {
    const category = input.value;
    if (!category) return;
    const s = store.get();
    const ids = [...new Set(s.vaultSelected)];
    if (!ids.length) return;
    void setVaultCategory(ids, category).then(async (updated) => {
      const current = store.get();
      store.set({
        vault: current.vault.map((entry) => ids.includes(entry.id)
          ? { ...entry, tags: [category], updatedAt: new Date().toISOString() }
          : entry),
        vaultSelected: []
      });
      showToast("已将 " + updated + " 条移到分类：" + category);
      await refreshVault();
    }).catch(async (error) => {
      showToast("修改分类失败：" + errorText(error));
      await refreshVault();
      store.set({});
    });
    return;
  }
  if (action === "vault-category") {
    const s = store.get();
    const entry = s.vault.find((item) => item.id === (input.dataset.id || ""));
    if (!entry) return;
    const category = input.value.trim();
    void setVaultCategory([entry.id], category || "default").then(async () => {
      const current = store.get();
      store.set({
        vault: current.vault.map((item) => item.id === entry.id
          ? { ...item, tags: [category || "default"], updatedAt: new Date().toISOString() }
          : item)
      });
      showToast(category ? "已移到分类：" + category : "已移到分类：default");
      await refreshVault();
    }).catch(async (error) => {
      showToast("修改分类失败：" + errorText(error));
      await refreshVault();
      store.set({});
    });
    return;
  }
  const field = input.dataset.field || "";
  if (field === "remedy-encoding") {
    const prompt = store.get().encodingPrompt;
    if (!prompt.open) return;
    store.set({ encodingPrompt: { ...prompt, encoding: input.value } });
    void loadEncodingPlan(prompt.jobId, input.value);
    return;
  }
  if (!field) return;
  const s = store.get();
  switch (field) {
    case "smart":
      patchSelectedOptions((archive) => ({
        ...archive,
        options: { ...archive.options, smartExtract: input.checked }
      }));
      persistPrefs({ smartExtract: input.checked });
      break;
    case "delete": {
      if (input.checked) {
        const batch = scopeBatch(s);
        const total = batch.reduce((sum, archive) => sum + archive.sizeBytes, 0);
        if (!window.confirm("成功后删除整组源包（" + batch.length + " 个，约 " + fmtBytes(total) + "），无法恢复。继续？")) {
          render();
          return;
        }
      }
      patchSelectedOptions((archive) => ({
        ...archive,
        options: { ...archive.options, deleteSource: input.checked }
      }));
      persistPrefs({ deleteAfter: input.checked });
      break;
    }
    case "encoding": {
      if (!input.value) return;
      const encoding = input.value as ArchiveItem["options"]["encoding"];
      const batch = scopeBatch(s);
      patchSelectedOptions((archive) => ({
        ...archive,
        options: { ...archive.options, encoding }
      }));
      for (const archive of batch) {
        const reload = () => refreshArchive(archive.id, true);
        const done = !s.mock && archive.fingerprint
          ? rememberEncoding(archive.fingerprint, encoding).then(reload)
          : reload();
        void Promise.resolve(done).catch((error) => showToast("保存编码失败：" + errorText(error)));
      }
      break;
    }
    case "password":
      store.set({ extract: { ...s.extract, password: input.value } });
      break;
    case "save-password":
      store.set({ extract: { ...s.extract, savePassword: input.checked } });
      break;
    case "vault-password": {
      const entry = s.vault.find((item) => item.id === input.value);
      if (!entry) return;
      store.set({ extract: { ...s.extract, password: entry.password } });
      const category = entry.tags[0];
      showToast("已填入密码" + (category ? "（" + category + "）" : ""));
      break;
    }
    case "vault-source":
      resetVaultScroll();
      store.set({ vaultSource: input.value });
      break;
    case "dest":
      store.set({ extract: { ...s.extract, dest: input.value } });
      break;
    case "try-vault":
      store.set({ extract: { ...s.extract, tryVault: input.checked } });
      persistPrefs({ tryVault: input.checked });
      break;
    case "concurrency":
      setConcurrency(Number(input.value));
      break;
    case "default-dir":
      persistPrefs({ defaultDir: input.value });
      break;
    case "pref-smart":
      persistPrefs({ smartExtract: input.checked });
      break;
    case "pref-encoding": {
      const encoding = input.value as Prefs["encoding"];
      persistPrefs({ encoding });
      break;
    }
    case "pref-delete":
      persistPrefs({ deleteAfter: input.checked });
      break;
    case "compress-name":
      store.set({ compress: { ...s.compress, name: input.value } });
      break;
    case "compress-format": {
      const format = input.value;
      const compress = { ...s.compress, format };
      if (format !== "7z" && format !== "zip") {
        compress.split = "0";
        compress.password = "";
        compress.password2 = "";
      }
      if (format !== "7z") {
        compress.solid = false;
        compress.dictionary = "";
      }
      store.set({ compress });
      break;
    }
    case "compress-password":
      store.set({ compress: { ...s.compress, password: input.value } });
      break;
    case "compress-password2":
      store.set({ compress: { ...s.compress, password2: input.value } });
      break;
    case "compress-save-password":
      store.set({ compress: { ...s.compress, savePassword: input.checked } });
      break;
    case "compress-split":
      store.set({ compress: { ...s.compress, split: input.value } });
      break;
    case "compress-dest":
      store.set({ compress: { ...s.compress, dest: input.value } });
      break;
    case "compress-dict":
      store.set({ compress: { ...s.compress, dictionary: input.value } });
      break;
    case "compress-separate":
      store.set({ compress: { ...s.compress, separate: input.checked } });
      break;
    case "compress-solid":
      store.set({ compress: { ...s.compress, solid: input.checked } });
      break;
    case "compress-test":
      store.set({ compress: { ...s.compress, testAfter: input.checked } });
      break;
    default:
      break;
  }
}

function handleSubmit(event: Event): void {
  const form = event.target as HTMLFormElement;
  const formKind = form.dataset.form;
  if (!formKind) return;
  event.preventDefault();
  if (formKind === "archive-password") {
    const archiveId = form.dataset.id || "";
    const field = form.elements.namedItem("password");
    const password = field instanceof HTMLInputElement ? field.value : "";
    const saveField = form.elements.namedItem("save");
    const save = saveField instanceof HTMLInputElement ? saveField.checked : false;
    if (!archiveId || !password) {
      showToast("请输入密码");
      return;
    }
    const archive = store.get().inbox.find((item) => item.id === archiveId);
    if (!archive) return;
    patchArchive(archiveId, { password });
    store.set({
      extract: { ...store.get().extract, password },
      passwordPrompt: { open: false, archiveId: "", message: "", password: "", save: false }
    });
    if (save) {
      void rememberPassword(archive.name, password);
    }
    void refreshArchive(archiveId);
    return;
  }
  if (formKind === "encoding-remedy") {
    void submitEncodingRemedy();
    return;
  }
  if (formKind === "job-password") {
    const id = form.dataset.id || "";
    const field = form.elements.namedItem("password");
    const password = field instanceof HTMLInputElement ? field.value : "";
    const saveField = form.elements.namedItem("save");
    const save = saveField instanceof HTMLInputElement ? saveField.checked : false;
    if (!id || !password) {
      showToast("请输入密码");
      return;
    }
    void submitJobPassword(id, password, { save }).then((result) => {
      if (!result.job) {
        showToast("任务正在试库或状态已变化，密码暂未生效，请稍后重试");
        return;
      }
      updateJob(result.job);
      const saved = result.saved;
      if (saved) {
        const s = store.get();
        if (!s.vault.some((entry) => entry.id === saved.id)) {
          store.set({ vault: [...s.vault, saved] });
        }
      }
      if (result.saveError) {
        showToast("密码已提交，但存入密码库失败：" + result.saveError);
      } else {
        showToast(saved ? "密码已提交并存入密码库" : "密码已提交，任务重新排队");
      }
      void refreshVault();
    }).catch((error) => showToast("提交密码失败：" + errorText(error)));
    return;
  }
  if (formKind === "vault-import-category") {
    const field = form.elements.namedItem("category");
    const value = field instanceof HTMLInputElement ? field.value : store.get().vaultCategoryPrompt.category;
    void applyImportedCategory(value);
    return;
  }
  if (formKind === "vault-add") {
    const passwordField = form.elements.namedItem("password");
    const categoryField = form.elements.namedItem("category");
    const noteField = form.elements.namedItem("note");
    const password = passwordField instanceof HTMLInputElement ? passwordField.value : "";
    const category = categoryField instanceof HTMLInputElement ? categoryField.value.trim() : "";
    const note = noteField instanceof HTMLInputElement ? noteField.value.trim() : "";
    if (!password) {
      showToast("请输入密码");
      return;
    }
    const tags = [category || "default"];
    const s = store.get();
    const existing = s.vault.find((entry) =>
      entry.password === password && (entry.tags[0] || "default") === tags[0]);
    if (existing) {
      showToast("这个密码已在分类「" + tags[0] + "」中，无需重复添加");
      return;
    }
    void addVaultEntry(password, tags, note).then((entry) => {
      form.reset();
      const current = store.get();
      store.set({ vault: [...current.vault, entry] });
      showToast("已加入密码库：" + tags[0]);
    }).catch((error) => showToast("新增密码失败：" + errorText(error)));
  }
}

async function boot(): Promise<void> {
  let mock = readMockPreference();
  let data;
  let warning = "";
  setMockMode(mock);
  try {
    data = await bootstrapApi();
  } catch (error) {
    // 生产环境不静默回退 Mock：否则用户会把演示任务当成真实数据。
    if (!mock && import.meta.env.DEV) {
      setMockMode(true);
      mock = true;
      data = await bootstrapApi();
      warning = "真实 API 不可用，已回退到 Mock：" + errorText(error);
    } else {
      throw error;
    }
  }
  store = createStore(makeInitialState(data, mock));
  const initial = store.get();
  // 后端比前端新时，带版本参数重载一次，绕开可能缓存的旧 index.html。
  // 已带 v 参数仍不一致则不再重载，避免循环。
  if (initial.versionMismatch && import.meta.env.PROD) {
    const url = new URL(window.location.href);
    if (!url.searchParams.has("v")) {
      url.searchParams.set("v", initial.context.version.app);
      window.location.replace(url.toString());
      return;
    }
  }
  store.subscribe(render);
  appEl.addEventListener("click", handleClick);
  appEl.addEventListener("change", handleChange);
  appEl.addEventListener("input", (event) => {
    const input = event.target;
    if (!(input instanceof HTMLInputElement)) return;
    if (input.dataset.field === "vault-query") {
      const s = store.get();
      if (s.vaultQuery !== input.value) {
        resetVaultScroll();
        store.set({ vaultQuery: input.value });
      }
      return;
    }
    if (input.dataset.field === "vault-category-prompt") {
      const s = store.get();
      if (s.vaultCategoryPrompt.open && s.vaultCategoryPrompt.category !== input.value) {
        store.set({ vaultCategoryPrompt: { ...s.vaultCategoryPrompt, category: input.value } });
      }
    }
  });
  appEl.addEventListener("submit", handleSubmit);
  appEl.addEventListener("scroll", (event) => {
    const wrap = event.target;
    if (!(wrap instanceof HTMLElement) || !wrap.matches("[data-vault-table]")) return;
    setVaultScrollViewport(wrap.scrollTop, wrap.clientHeight);
    syncVaultTable(wrap, store.get());
  }, true);
  window.addEventListener("resize", () => {
    const wrap = appEl.querySelector<HTMLElement>("[data-vault-table]");
    if (!wrap) return;
    setVaultScrollViewport(wrap.scrollTop, wrap.clientHeight);
    syncVaultTable(wrap, store.get());
  });
  appEl.addEventListener("dragstart", handleDragStart);
  appEl.addEventListener("dragover", handleDragOver);
  appEl.addEventListener("drop", handleDrop);
  appEl.addEventListener("dragend", () => { dragArchiveId = ""; dragJobId = ""; });
  // 中文/日文输入法组合期间不要重建 DOM，否则候选词会被打断。
  appEl.addEventListener("compositionstart", () => { composing = true; });
  appEl.addEventListener("compositionend", (event) => {
    composing = false;
    const target = event.target;
    if (target instanceof HTMLInputElement && target.dataset.field === "vault-query") {
      store.set({ vaultQuery: target.value });
    }
    if (target instanceof HTMLInputElement && target.dataset.field === "vault-category-prompt") {
      const s = store.get();
      if (s.vaultCategoryPrompt.open) {
        store.set({ vaultCategoryPrompt: { ...s.vaultCategoryPrompt, category: target.value } });
      }
    }
    if (renderDeferred) {
      renderDeferred = false;
      render();
    }
  });
  window.setInterval(() => { void refreshJobs(); }, 1500);
  void refreshJobs();
  window.addEventListener("hashchange", () => {
    const route = routeFromHash();
    if (route !== store.get().route) {
      if (route === "vault") resetVaultScroll();
      store.set({ route });
      if (route === "vault") void refreshVault();
    }
  });
  window.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      const s = store.get();
      if (s.passwordPrompt.open) {
        store.set({ passwordPrompt: { open: false, archiveId: "", message: "", password: "", save: false } });
      } else if (s.encodingPrompt.open) {
        store.set({ encodingPrompt: { ...s.encodingPrompt, open: false, plan: null, error: "" } });
      } else if (s.vaultCategoryPrompt.open) {
        closeCategoryPrompt();
      } else if (s.vaultTemplatesOpen) {
        store.set({ vaultTemplatesOpen: false });
      } else if (s.picker.open) {
        closePicker();
      } else if (s.previewOpen) {
        previewSeq += 1;
        store.set({ previewOpen: false, previewEntryId: null, previewLoading: false });
      }
      return;
    }
    if (event.key === "Enter" && (event.target as HTMLElement)?.id === "picker-path") {
      event.preventDefault();
      const input = appEl.querySelector<HTMLInputElement>("#picker-path");
      if (input) void navigatePicker(input.value.trim() || "/");
    }
  });
  if (!window.location.hash) {
    window.history.replaceState(null, "", "#/" + store.get().route);
  }
  render();
  void openRequestedFile();
  if (warning) showToast(warning);
}

void boot().catch((error) => {
  appEl.innerHTML = '<div class="fatal"><h1>启动失败</h1><pre>' + esc(errorText(error)) + "</pre></div>";
  console.error(error);
});
