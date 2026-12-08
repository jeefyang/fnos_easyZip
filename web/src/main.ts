import "./style.css";
import type { AppState, ArchiveItem, Job, JobFilter, Prefs, Route, Theme } from "./types";
import {
  addVaultEntry, ApiError, bootstrap as bootstrapApi, cancelJob, clearFinished,
  createCompressJob, createExtractJobs, deleteVaultEntry, retryJob, saveConcurrency,
  savePrefs, setMockMode, submitJobPassword
} from "./api";
import { allFileIds } from "./archive";
import { mockFolderScan } from "./mock";
import {
  createStore, currentArchive, makeInitialState, routeFromHash, type Store
} from "./store";
import { esc } from "./ui";
import { renderApp } from "./views";

const appEl = document.querySelector<HTMLElement>("#app")!;

let store: Store;
let toastTimer: number | undefined;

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

function insertArchives(archives: ArchiveItem[]): void {
  if (!archives.length) return;
  const s = store.get();
  const first = archives[0];
  store.set({
    inbox: [...archives, ...s.inbox],
    selectedIds: [...new Set([...archives.map((archive) => archive.id), ...s.selectedIds])],
    currentId: first.id,
    previewOpen: false,
    previewEntryId: null,
    fileSelection: allFileIds(first)
  });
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

function localArchive(file: File, index: number): ArchiveItem {
  const id = "arc-local-" + Date.now() + "-" + index;
  return {
    id,
    name: file.name,
    path: file.name,
    format: guessFormat(file.name),
    sizeBytes: file.size,
    itemCount: 1,
    options: { smartExtract: true, deleteSource: false, encoding: "auto" },
    files: [{
      id: id + "-file",
      name: file.name,
      kind: "file",
      size: file.size,
      preview: { kind: "text", text: "本地文件已加入入箱。真实上传在后续票接入。" }
    }]
  };
}

async function startExtract(): Promise<void> {
  const s = store.get();
  const batch = scopeBatch(s);
  if (!batch.length) {
    showToast("先勾选要解压的包");
    return;
  }
  try {
    const jobs = await createExtractJobs(batch, s.extract);
    if (!jobs.length) {
      showToast("服务端没有接受任何解压任务");
      return;
    }
    store.set({ jobs: [...jobs, ...s.jobs], queueFilter: "running" });
    navigate("queue");
    showToast("已加入队列：" + jobs.length + " 个解压任务");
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
  const s = store.get();
  const next = Math.max(1, Math.min(4, value));
  store.set({ prefs: { ...s.prefs, maxConcurrent: next } });
  void saveConcurrency(next).catch((error) => showToast("保存并发失败：" + errorText(error)));
}

function updateJob(updated: Job | null): void {
  if (!updated) return;
  const s = store.get();
  store.set({ jobs: s.jobs.map((job) => job.id === updated.id ? updated : job) });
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
      store.set({ currentId: archive.id, previewEntryId: null, fileSelection: allFileIds(archive) });
      break;
    }
    case "toggle-select":
    case "select-all":
      break;
    case "add-files":
      appEl.querySelector<HTMLInputElement>("#archive-picker")?.click();
      break;
    case "add-folder":
      insertArchives([mockFolderScan()]);
      showToast("已扫描文件夹第一层，加入 1 个包");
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
    case "reread":
      showToast("已重新读取包信息（骨架演示）");
      break;
    case "preview-toggle":
      store.set({ previewOpen: !store.get().previewOpen });
      break;
    case "preview-entry": {
      const s = store.get();
      const current = currentArchive(s);
      if (!current) break;
      const exists = current.files.some((node) => node.id === id) ||
        current.files.some((node) => JSON.stringify(node).includes('"' + id + '"'));
      if (exists) store.set({ previewEntryId: id });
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
  if (input.id === "archive-picker") {
    const files = Array.from(input.files || []);
    input.value = "";
    if (!files.length) return;
    const archives = files.map((file, index) => localArchive(file, index));
    insertArchives(archives);
    showToast("已加入入箱：" + archives.length + " 个包（骨架不停留上传）");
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
      break;
    case "delete":
      if (input.checked && !window.confirm("成功后删除整组源包，无法恢复。继续？")) {
        render();
        return;
      }
      patchSelectedOptions((archive) => ({
        ...archive,
        options: { ...archive.options, deleteSource: input.checked }
      }));
      break;
    case "encoding":
      if (!input.value) return;
      patchSelectedOptions((archive) => ({
        ...archive,
        options: { ...archive.options, encoding: input.value as ArchiveItem["options"]["encoding"] }
      }));
      break;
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
    case "default-dest":
      persistPrefs({ defaultDest: input.value });
      break;
    case "pref-smart":
      persistPrefs({ smartExtract: input.checked });
      break;
    case "pref-fix":
      persistPrefs({ fixEncoding: input.checked });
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
  window.addEventListener("hashchange", () => {
    const route = routeFromHash();
    if (route !== store.get().route) store.set({ route });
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
