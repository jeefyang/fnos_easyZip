import "./style.css";
import type {
  AppState, ArchiveEntry, ArchiveItem, FileNode, Job, JobFilter, Prefs, Route,
  ScanPackage, Theme
} from "./types";
import {
  addVaultEntry, ApiError, bootstrap as bootstrapApi, cancelJob, clearFinished,
  createCompressJob, createExtractJobs, deleteVaultEntry, listDir, loadEntries, loadPreview,
  rememberEncoding, retryJob, saveConcurrency, savePrefs, scanFolder, setMockMode,
  submitJobPassword
} from "./api";
import { allFileIds, findNode } from "./archive";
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
let dragArchiveId = "";

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error) return error.message;
  return String(error);
}

function readMockPreference(): boolean {
  const query = new URLSearchParams(window.location.search).get("mock");
  if (query === "1") return true;
  if (query === "0") return false;
  try {
    const saved = window.localStorage.getItem("easyzip.mock");
    if (saved === "1") return true;
    if (saved === "0") return false;
  } catch {
    // localStorage 在隐私模式下可能不可用，忽略即可。
  }
  return import.meta.env.DEV;
}

function persistMockPreference(value: boolean): void {
  try {
    window.localStorage.setItem("easyzip.mock", value ? "1" : "0");
  } catch {
    // 忽略存储失败。
  }
}

function render(): void {
  const state = store.get();
  document.documentElement.dataset.theme = state.prefs.theme;
  const main = appEl.querySelector<HTMLElement>(".main");
  const scrollTop = main?.scrollTop ?? 0;
  appEl.innerHTML = renderApp(state);
  const nextMain = appEl.querySelector<HTMLElement>(".main");
  if (nextMain) nextMain.scrollTop = scrollTop;
  appEl.querySelectorAll<HTMLInputElement>('input[data-indeterminate="1"]').forEach((input) => {
    input.indeterminate = true;
  });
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
    previewLoading: false,
    fileSelection: []
  });
  fresh.forEach((archive) => void refreshArchive(archive.id));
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
    loading: true
  };
}

function archiveFromScan(pkg: ScanPackage): ArchiveItem {
  return newArchive(pkg.path, pkg.size, pkg.isVolume ? { first: 1, total: pkg.total } : undefined, pkg.name);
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

function openPicker(mode: "file" | "folder", purpose: "add" | "dest"): void {
  const s = store.get();
  const start = (purpose === "dest" || s.extract.destMode === "custom") && s.extract.dest
    ? s.extract.dest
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

async function confirmPicker(): Promise<void> {
  const s = store.get();
  const picker = s.picker;
  if (picker.purpose === "dest") {
    store.set({ extract: { ...s.extract, destMode: "custom", dest: picker.path } });
    closePicker();
    showToast("解压到 " + picker.path);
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
  try {
    const result = await scanFolder(picker.path);
    const usable = result.packages.filter((pkg) => !pkg.missingFirst && !(pkg.missing && pkg.missing.length));
    const skipped = result.packages.length - usable.length;
    const archives = usable.map(archiveFromScan);
    if (!archives.length) {
      showToast(skipped ? "这个目录的压缩包都缺卷，未加入" : "这个目录第一层没有压缩包");
      return;
    }
    const added = insertArchives(archives);
    closePicker();
    if (added) showToast("已扫描到 " + added + " 个包" + (skipped ? "，跳过 " + skipped + " 个缺卷包" : ""));
  } catch (error) {
    showToast("扫描失败：" + errorText(error));
  }
}

async function startExtract(): Promise<void> {
  const s = store.get();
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
  try {
    const { jobs, rejected } = await createExtractJobs(batch, s.extract);
    if (rejected.length) {
      const reasons = rejected.slice(0, 3).map((item) => item.message || item.path || item.code || "未知原因");
      const more = rejected.length > reasons.length ? " 等" : "";
      showToast("已加入 " + jobs.length + " 个；拒绝 " + rejected.length + " 个：" + reasons.join("；") + more);
    } else {
      showToast("已加入队列：" + jobs.length + " 个解压任务");
    }
    if (!jobs.length) return;
    store.set({
      jobs: [...jobs, ...store.get().jobs],
      queueFilter: "running",
      previewOpen: false,
      previewEntryId: null
    });
    navigate("queue");
  } catch (error) {
    showToast("提交失败：" + errorText(error));
  }
}

async function startCompress(): Promise<void> {
  const s = store.get();
  const c = s.compress;
  if (!c.sources.length) {
    showToast("先添加来源");
    return;
  }
  if (!c.name.trim()) {
    showToast("给压缩包起个名字");
    return;
  }
  if (c.password && c.password !== c.password2) {
    showToast("两次密码不一致");
    return;
  }
  try {
    const job = await createCompressJob(c);
    store.set({ jobs: [job, ...s.jobs], queueFilter: "running" });
    navigate("queue");
    showToast("已加入压缩队列");
  } catch (error) {
    showToast("提交失败：" + errorText(error));
  }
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

function handleDragStart(event: DragEvent): void {
  const row = (event.target as HTMLElement).closest<HTMLElement>(".pkg");
  dragArchiveId = row?.dataset.id || "";
  if (row && event.dataTransfer) event.dataTransfer.effectAllowed = "move";
}

function handleDragOver(event: DragEvent): void {
  const row = (event.target as HTMLElement).closest<HTMLElement>(".pkg");
  if (!row || !dragArchiveId || row.dataset.id === dragArchiveId) return;
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
}

function handleDrop(event: DragEvent): void {
  event.preventDefault();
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
      store.set({ currentId: archive.id, previewEntryId: null, previewOpen: false, previewLoading: false, fileSelection: allFileIds(archive) });
      if (!archive.loaded && !archive.loading) void refreshArchive(archive.id);
      break;
    }
    case "toggle-select":
    case "select-all":
      break;
    case "add-files":
      openPicker("file", "add");
      break;
    case "add-folder":
      openPicker("folder", "add");
      break;
    case "pick-dest":
      openPicker("folder", "dest");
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
        store.set({ inbox: [], selectedIds: [], currentId: "", previewEntryId: null, fileSelection: [] });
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
        previewEntryId: null,
        fileSelection: allFileIds(next)
      });
      break;
    }
    case "reread": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      void refreshArchive(current.id);
      showToast("正在重新读取 " + current.name);
      break;
    }
    case "preview-toggle":
      store.set({ previewOpen: !store.get().previewOpen });
      break;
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
      if (archive) void refreshArchive(archive.id);
      break;
    }
    case "files-all": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      store.set({ fileSelection: allFileIds(current) });
      showToast("已全选包内文件");
      break;
    }
    case "files-invert": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      const all = allFileIds(current);
      const selected = new Set(s.fileSelection);
      store.set({ fileSelection: all.filter((fileId) => !selected.has(fileId)) });
      showToast("已反选包内文件");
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
      appEl.querySelector<HTMLInputElement>("#compress-picker")?.click();
      break;
    case "compress-add-folder": {
      const s = store.get();
      store.set({ compress: { ...s.compress, sources: [...s.compress.sources, "/vol1/照片/新建文件夹"] } });
      showToast("已添加文件夹（骨架演示）");
      break;
    }
    case "level": {
      const s = store.get();
      const level = Number(target.dataset.level || "5");
      store.set({ compress: { ...s.compress, level } });
      break;
    }
    case "pick-dest":
      showToast("目录选择器在后续票接入，可直接输入路径");
      break;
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
    case "clear-finished": {
      void clearFinished().then((removed) => {
        const s = store.get();
        store.set({
          jobs: s.jobs.filter((job) => !["done", "failed", "cancelled"].includes(job.state))
        });
        showToast("已清理 " + removed + " 个已结束任务");
      }).catch((error) => showToast("清理失败：" + errorText(error)));
      break;
    }
    case "toggle-mock":
      void toggleMock();
      break;
    case "check-update":
      showToast("当前已是最新骨架版；更新通道在 T17 接入");
      break;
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
  if (input.id === "compress-picker") {
    const files = Array.from(input.files || []);
    input.value = "";
    if (!files.length) return;
    const s = store.get();
    store.set({
      compress: {
        ...s.compress,
        sources: [...new Set([...s.compress.sources, ...files.map((file) => file.name)])]
      }
    });
    showToast("已添加 " + files.length + " 个文件");
    return;
  }
  const field = input.dataset.field || "";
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
    case "dest":
      store.set({ extract: { ...s.extract, dest: input.value } });
      break;
    case "try-vault":
      store.set({ extract: { ...s.extract, tryVault: input.checked } });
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
      if (format !== "7z" && format !== "zip") compress.split = "0";
      store.set({ compress });
      break;
    }
    case "compress-password":
      store.set({ compress: { ...s.compress, password: input.value } });
      break;
    case "compress-password2":
      store.set({ compress: { ...s.compress, password2: input.value } });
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
      void addVaultEntry(archive.name, password).then((entry) => {
        const s = store.get();
        store.set({ vault: [...s.vault, entry] });
      }).catch((error) => showToast("保存密码失败：" + errorText(error)));
    }
    void refreshArchive(archiveId);
    return;
  }
  if (formKind === "job-password") {
    const id = form.dataset.id || "";
    const field = form.elements.namedItem("password");
    const password = field instanceof HTMLInputElement ? field.value : "";
    if (!id || !password) {
      showToast("请输入密码");
      return;
    }
    void submitJobPassword(id, password).then((job) => {
      updateJob(job);
      showToast("密码已提交，任务重新排队");
    }).catch((error) => showToast("提交密码失败：" + errorText(error)));
    return;
  }
  if (formKind === "vault-add") {
    const nameField = form.elements.namedItem("name");
    const passwordField = form.elements.namedItem("password");
    const name = nameField instanceof HTMLInputElement ? nameField.value.trim() : "";
    const password = passwordField instanceof HTMLInputElement ? passwordField.value : "";
    if (!name || !password) {
      showToast("名称和密码都不能为空");
      return;
    }
    void addVaultEntry(name, password).then((entry) => {
      const s = store.get();
      store.set({ vault: [...s.vault, entry] });
      form.reset();
      showToast("已加入密码库");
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
    if (!mock) {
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
  appEl.addEventListener("dragend", () => { dragArchiveId = ""; });
  window.addEventListener("hashchange", () => {
    const route = routeFromHash();
    if (route !== store.get().route) store.set({ route });
  });
  window.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      const s = store.get();
      if (s.passwordPrompt.open) {
        store.set({ passwordPrompt: { open: false, archiveId: "", message: "", password: "", save: false } });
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
  if (warning) showToast(warning);
}

void boot().catch((error) => {
  appEl.innerHTML = '<div class="fatal"><h1>启动失败</h1><pre>' + esc(errorText(error)) + "</pre></div>";
  console.error(error);
});
