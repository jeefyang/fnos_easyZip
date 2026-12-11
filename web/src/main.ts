import "./style.css";
import type {
  AppState, ArchiveEntry, ArchiveItem, FileNode, Job, JobFilter, PickerPurpose, Prefs, Route,
  ScanPackage, Theme, VaultEntry
} from "./types";
import {
  addVaultEntry, ApiError, applyEncodingFix, authorizePaths, bootstrap as bootstrapApi, cancelJob, clearFinished,
  createCompressJob, createExtractJobs, deleteVaultEntry, exportVault, fetchDiagnostics,
  fetchEncodingPlan, fetchUpdateStatus, importVault, listDir, listJobs, loadEntries, loadPreview,
  loadVault, rememberEncoding, reorderJobs, retryDeleteSource, retryJob, rollbackUpdate, saveConcurrency, savePrefs,
  scanFolder, setMockMode, submitJobPassword, uploadUpdate
} from "./api";
import { pickArchiveFiles, pickFolder, pickSourceFiles } from "./fnos";
import { findNode } from "./archive";
import {
  createStore, currentArchive, makeInitialState, routeFromHash, type Store
} from "./store";
import { esc, fmtBytes } from "./ui";
import { renderApp } from "./views";

const appEl = document.querySelector<HTMLElement>("#app")!;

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
    if ((el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) &&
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

// 轮询会整页重建 DOM。没有被 state 接管的小表单（密码库新增、密码弹层等）
// 必须在重建前后搬运输入值，否则用户输到一半的内容会丢。
function captureFormFields(): FormFieldSnapshot[] {
  const out: FormFieldSnapshot[] = [];
  appEl.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>(
    "form[data-form] input, form[data-form] textarea, form[data-form] select"
  ).forEach((el) => {
    if (el instanceof HTMLInputElement && el.type === "file") return;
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
  appEl.innerHTML = renderApp(state);
  const nextMain = appEl.querySelector<HTMLElement>(".main");
  if (nextMain) nextMain.scrollTop = scrollTop;
  const nextPickerList = appEl.querySelector<HTMLElement>(".picker-list");
  if (nextPickerList) nextPickerList.scrollTop = pickerScroll;
  appEl.querySelectorAll<HTMLInputElement>('input[data-indeterminate="1"]').forEach((input) => {
    input.indeterminate = true;
  });
  appEl.querySelectorAll<HTMLDetailsElement>("details.advanced").forEach((details, index) => {
    details.open = advancedOpen[index] ?? false;
  });
  restoreFormFields(formFields);
  if (focus) restoreFocus(focus);
}

function showToast(message: string): void {
  if (toastTimer) window.clearTimeout(toastTimer);
  store.set({ toast: message });
  toastTimer = window.setTimeout(() => store.set({ toast: null }), 2800);
}

function navigate(route: Route): void {
  const state = store.get();
  if (state.route !== route) store.set({ route });
  if (window.location.hash !== "#/" + route) window.location.hash = "#/" + route;
  const main = appEl.querySelector<HTMLElement>(".main");
  if (main) main.scrollTop = 0;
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

function uniqueVaultName(name: string, vault: VaultEntry[]): string {
  const base = name.trim() || "已保存密码";
  const used = new Set(vault.map((entry) => entry.name));
  if (!used.has(base)) return base;
  for (let i = 2; i < 1000; i++) {
    const candidate = base + " (" + i + ")";
    if (!used.has(candidate)) return candidate;
  }
  return base + " " + Date.now();
}

// 用户输入过的密码默认记住：库里已有同一密码时不重复新增。
async function rememberPassword(name: string, password: string, silent = false): Promise<boolean> {
  if (!password) return false;
  const current = store.get();
  if (current.vault.some((entry) => entry.password === password)) return false;
  try {
    const entry = await addVaultEntry(uniqueVaultName(name, current.vault), password);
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
  } catch {
    // 轮询失败保持现有列表；连续三次失败才提示连接中断，避免闪断刷屏。
    jobsFailures += 1;
    if (jobsFailures >= 3 && !store.get().apiOffline) store.set({ apiOffline: true });
  }
}

async function refreshUpdateStatus(): Promise<void> {
  const s = store.get();
  if (!s || s.mock || !s.context.isAdmin) return;
  try {
    store.set({ updateStatus: await fetchUpdateStatus() });
  } catch {
    // 非管理员或服务端未启用热更新时静默忽略。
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

async function handleVaultImport(file: File): Promise<void> {
  try {
    const first = await importVault(file, false);
    let result = first;
    if (first.conflicts && first.conflicts.length) {
      if (!window.confirm("有 " + first.conflicts.length + " 个同名条目密码不同，覆盖？")) {
        const vault = await loadVault();
        store.set({ vault });
        showToast("导入完成：新增 " + first.imported + "，跳过 " + first.skipped);
        return;
      }
      const retried = await importVault(file, true);
      result = {
        ...retried,
        imported: first.imported + retried.imported,
        skipped: Math.max(0, retried.skipped - first.imported)
      };
    }
    const vault = await loadVault();
    store.set({ vault });
    showToast("导入完成：新增 " + result.imported + "，覆盖 " + result.overwritten +
      "，跳过 " + result.skipped);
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
      navigate("settings");
      window.setTimeout(() => {
        document.getElementById("vault-card")?.scrollIntoView({ behavior: "smooth", block: "start" });
      }, 0);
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
    case "vault-reveal": {
      const s = store.get();
      const revealed = s.revealedVaultIds.includes(id);
      store.set({
        revealedVaultIds: revealed
          ? s.revealedVaultIds.filter((value) => value !== id)
          : [...s.revealedVaultIds, id]
      });
      break;
    }
    case "vault-delete": {
      if (!window.confirm("从密码库删除这个条目？")) break;
      void deleteVaultEntry(id).then((ok) => {
        if (!ok) return;
        const s = store.get();
        store.set({ vault: s.vault.filter((entry) => entry.id !== id) });
        showToast("已删除密码条目");
      }).catch((error) => showToast("删除失败：" + errorText(error)));
      break;
    }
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
    case "check-update":
      void refreshUpdateStatus().then(() => {
        const st = store.get().updateStatus;
        showToast(st ? "当前版本 v" + st.current : "版本状态已刷新");
      });
      break;
    case "rollback-update": {
      const s = store.get();
      if (s.mock) {
        showToast("Mock 模式下不执行回滚");
        break;
      }
      if (!window.confirm("回滚到上一版？服务会短暂断开，随后自动刷新页面。")) break;
      void rollbackUpdate().then((result) => {
        showToast(result.message || "回滚已提交，服务正在重启");
        window.setTimeout(() => window.location.reload(), 4000);
      }).catch((error) => showToast("回滚失败：" + errorText(error)));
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
  if (action === "vault-category") {
    const s = store.get();
    const entry = s.vault.find((item) => item.id === (input.dataset.id || ""));
    if (!entry) return;
    const category = input.value.trim();
    void addVaultEntry(entry.name, entry.password, category ? [category] : [], true).then((updated) => {
      const current = store.get();
      store.set({ vault: current.vault.map((item) => item.id === updated.id ? updated : item) });
      showToast(category ? "已移到分类：" + category : "已设为未分类");
    }).catch((error) => showToast("修改分类失败：" + errorText(error)));
    return;
  }
  if (input.id === "vault-import") {
    const file = input.files?.[0];
    input.value = "";
    if (file) void handleVaultImport(file);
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
      showToast("已填入密码库条目：" + entry.name + (category ? "（" + category + "）" : ""));
      break;
    }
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
  if (formKind === "admin-update") {
    const fileField = form.elements.namedItem("file");
    const shaField = form.elements.namedItem("sha256");
    const file = fileField instanceof HTMLInputElement ? fileField.files?.[0] : null;
    const sha256 = shaField instanceof HTMLInputElement ? shaField.value.trim() : "";
    if (!file) {
      showToast("选择更新包");
      return;
    }
    if (store.get().mock) {
      showToast("Mock 模式下不执行热更新");
      return;
    }
    if (!window.confirm("上传并立即切换到新版本？服务会短暂断开，随后自动刷新页面。")) return;
    void uploadUpdate(file, sha256).then((result) => {
      showToast(result.message || "更新已提交，服务正在重启");
      window.setTimeout(() => window.location.reload(), 4000);
    }).catch((error) => {
      if (error instanceof ApiError) {
        showToast("更新失败：" + error.message);
        return;
      }
      showToast("服务正在重启，页面将自动刷新");
      window.setTimeout(() => window.location.reload(), 6000);
    });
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
    const job = store.get().jobs.find((item) => item.id === id);
    void submitJobPassword(id, password, { save, name: job?.name || "" }).then((result) => {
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
    }).catch((error) => showToast("提交密码失败：" + errorText(error)));
    return;
  }
  if (formKind === "vault-add") {
    const nameField = form.elements.namedItem("name");
    const passwordField = form.elements.namedItem("password");
    const categoryField = form.elements.namedItem("category");
    const name = nameField instanceof HTMLInputElement ? nameField.value.trim() : "";
    const password = passwordField instanceof HTMLInputElement ? passwordField.value : "";
    const category = categoryField instanceof HTMLInputElement ? categoryField.value.trim() : "";
    if (!name || !password) {
      showToast("名称和密码都不能为空");
      return;
    }
    void addVaultEntry(name, password, category ? [category] : []).then((entry) => {
      const s = store.get();
      store.set({ vault: [...s.vault, entry] });
      form.reset();
      showToast(category ? "已加入密码库：" + category : "已加入密码库");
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
  store.subscribe(render);
  appEl.addEventListener("click", handleClick);
  appEl.addEventListener("change", handleChange);
  appEl.addEventListener("submit", handleSubmit);
  appEl.addEventListener("dragstart", handleDragStart);
  appEl.addEventListener("dragover", handleDragOver);
  appEl.addEventListener("drop", handleDrop);
  appEl.addEventListener("dragend", () => { dragArchiveId = ""; dragJobId = ""; });
  // 中文/日文输入法组合期间不要重建 DOM，否则候选词会被打断。
  appEl.addEventListener("compositionstart", () => { composing = true; });
  appEl.addEventListener("compositionend", () => {
    composing = false;
    if (renderDeferred) {
      renderDeferred = false;
      render();
    }
  });
  window.setInterval(() => { void refreshJobs(); }, 1500);
  void refreshJobs();
  void refreshUpdateStatus();
  window.addEventListener("hashchange", () => {
    const route = routeFromHash();
    if (route !== store.get().route) store.set({ route });
    if (route === "settings") void refreshUpdateStatus();
  });
  window.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      const s = store.get();
      if (s.passwordPrompt.open) {
        store.set({ passwordPrompt: { open: false, archiveId: "", message: "", password: "", save: false } });
      } else if (s.encodingPrompt.open) {
        store.set({ encodingPrompt: { ...s.encodingPrompt, open: false, plan: null, error: "" } });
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
