import type {
  ArchiveEntry, ArchiveItem, Bootstrap, CompressState, EncodingPlan, EntriesPage, FileNode, FsEntry,
  Job, Prefs, PreviewData, ScanPackage, VaultEntry, VaultExport, VaultImportResult
} from "./types";

const MB = 1024 * 1024;
const GB = 1024 * MB;

function ago(minutes: number): string {
  return new Date(Date.now() - minutes * 60_000).toISOString();
}

const inbox: ArchiveItem[] = [
  {
    id: "arc-trip",
    name: "旅行照片.7z.001",
    path: "/vol1/照片/旅行照片.7z.001",
    format: "7z",
    sizeBytes: 2.14 * GB,
    itemCount: 1280,
    volumes: { first: 1, total: 4 },
    options: { smartExtract: true, deleteSource: false, encoding: "auto" },
    files: [
      {
        id: "trip-photos", name: "照片", kind: "dir", children: [
          { id: "trip-img1", name: "IMG_0001.jpg", kind: "file", size: 4.2 * MB, preview: { kind: "image" } },
          { id: "trip-img2", name: "IMG_0002.jpg", kind: "file", size: 3.8 * MB, preview: { kind: "image" } },
          { id: "trip-img3", name: "IMG_0003.jpg", kind: "file", size: 5.1 * MB, preview: { kind: "image" } },
          { id: "trip-img4", name: "IMG_0004.jpg", kind: "file", size: 4.6 * MB, preview: { kind: "image" } },
          { id: "trip-img5", name: "IMG_0005.jpg", kind: "file", size: 3.3 * MB, preview: { kind: "image" } },
          { id: "trip-img6", name: "IMG_0006.jpg", kind: "file", size: 4.9 * MB, preview: { kind: "image" } }
        ]
      },
      {
        id: "trip-videos", name: "视频", kind: "dir", children: [
          { id: "trip-vid1", name: "海边日落.mp4", kind: "file", size: 42 * MB, preview: { kind: "binary" } },
          { id: "trip-vid2", name: "延时摄影.mp4", kind: "file", size: 86 * MB, preview: { kind: "binary" } }
        ]
      },
      {
        id: "trip-readme", name: "行程说明.txt", kind: "file", size: 3.1 * 1024,
        preview: { kind: "text", content: "2026 海岛旅行\n\n第一天：抵达、入住\n第二天：环岛与日落\n第三天：返程\n\n原图保存在 照片/ 目录，视频已压缩。" }
      }
    ]
  },
  {
    id: "arc-project",
    name: "项目备份.zip",
    path: "/vol1/下载/项目备份.zip",
    format: "zip",
    sizeBytes: 1.28 * GB,
    itemCount: 342,
    options: { smartExtract: true, deleteSource: false, encoding: "auto" },
    files: [
      {
        id: "proj-src", name: "src", kind: "dir", children: [
          { id: "proj-main", name: "main.ts", kind: "file", size: 12.4 * 1024, preview: { kind: "text", content: "export function boot() {\n  console.log(\"easyzip\");\n}\n" } },
          { id: "proj-api", name: "api.ts", kind: "file", size: 8.7 * 1024, preview: { kind: "text", content: "export async function listJobs() {\n  // ...\n}\n" } }
        ]
      },
      {
        id: "proj-docs", name: "docs", kind: "dir", children: [
          { id: "proj-spec", name: "SPEC.md", kind: "file", size: 46 * 1024, preview: { kind: "text", content: "# easyzip 规格\n\n四屏、七状态、三引擎。" } }
        ]
      },
      { id: "proj-readme", name: "README.md", kind: "file", size: 2.2 * 1024, preview: { kind: "text", content: "# 项目备份\n\n内部资料，请勿外传。" } }
    ]
  },
  {
    id: "arc-design",
    name: "设计素材.tar.gz",
    path: "/vol2/备份/设计素材.tar.gz",
    format: "tar.gz",
    sizeBytes: 1.16 * GB,
    itemCount: 88,
    options: { smartExtract: false, deleteSource: false, encoding: "gb18030" },
    files: [
      {
        id: "design-icons", name: "图标", kind: "dir", children: [
          { id: "design-icon1", name: "archive.svg", kind: "file", size: 6.1 * 1024, preview: { kind: "text", content: "<svg viewBox=\"0 0 24 24\"></svg>" } },
          { id: "design-icon2", name: "queue.svg", kind: "file", size: 4.8 * 1024, preview: { kind: "text", content: "<svg viewBox=\"0 0 24 24\"></svg>" } }
        ]
      },
      {
        id: "design-fonts", name: "字体", kind: "dir", children: [
          { id: "design-font1", name: "SourceHanSans.otf", kind: "file", size: 18 * MB, preview: { kind: "binary" } }
        ]
      },
      { id: "design-license", name: "LICENSE.txt", kind: "file", size: 1.1 * 1024, preview: { kind: "text", content: "素材仅用于内部演示。" } }
    ]
  },
  {
    id: "arc-secret",
    name: "加密备份.7z.001",
    path: "/vol2/备份/加密备份.7z.001",
    format: "7z",
    sizeBytes: 860 * MB,
    itemCount: 24,
    volumes: { first: 1, total: 3 },
    options: { smartExtract: true, deleteSource: false, encoding: "auto" },
    files: [
      { id: "secret-contract", name: "合同.pdf", kind: "file", size: 3.4 * MB, preview: { kind: "binary" } },
      { id: "secret-list", name: "清单.txt", kind: "file", size: 1.8 * 1024, preview: { kind: "text", content: "加密备份内容清单\n\n1. 合同.pdf\n2. 清单.txt" } }
    ]
  }
];

const jobs: Job[] = [
  {
    id: "job-201", kind: "extract", state: "running", phase: "extracting",
    name: "旅行照片.7z.001", source: ["/vol1/照片/旅行照片.7z.001"], dest: null, order: 1,
    progress: { percent: 42, bytesDone: 0.9 * GB, bytesTotal: 2.14 * GB, speedBps: 86 * MB, etaSec: 24 },
    currentFile: "照片/IMG_0042.jpg", attempts: 1, error: null, warnings: [],
    volumes: { isVolume: true, first: 1, total: 4, missing: [] },
    passwordTried: 0, deleted: [], createdAt: ago(4), startedAt: ago(3), endedAt: null,
    log: ["已归组分卷 1–4", "开始解压", "当前：照片/IMG_0042.jpg"]
  },
  {
    id: "job-202", kind: "extract", state: "waiting_password", phase: "waiting_password",
    name: "加密备份.7z", source: ["/vol2/备份/加密备份.7z.001"], dest: null, order: 2,
    progress: null, currentFile: null, attempts: 1, error: null, warnings: [],
    volumes: { isVolume: true, first: 1, total: 3, missing: [] },
    passwordTried: 12, passwordConflict: true, deleted: [], createdAt: ago(6), startedAt: ago(5), endedAt: null,
    log: ["密码库尝试 12 条", "等待手动输入"]
  },
  {
    id: "job-203", kind: "compress", state: "done", phase: null,
    name: "设计稿.zip", source: ["/vol1/设计/首页.psd", "/vol1/设计/图标.svg"], dest: "/vol1/下载/设计稿.zip", order: 3,
    progress: { percent: 100, bytesDone: 640 * MB, bytesTotal: 640 * MB, speedBps: 0, etaSec: 0 },
    currentFile: null, attempts: 1, error: null, warnings: [],
    volumes: null, passwordTried: 0, deleted: [], createdAt: ago(15), startedAt: ago(14), endedAt: ago(8),
    log: ["压缩完成", "CRC 校验通过"]
  },
  {
    id: "job-204", kind: "extract", state: "failed", phase: "failed",
    name: "坏包.zip", source: ["/vol1/下载/坏包.zip"], dest: null, order: 4,
    progress: { percent: 67, bytesDone: 180 * MB, bytesTotal: 268 * MB, speedBps: 0, etaSec: 0 },
    currentFile: "data/report.csv", attempts: 1,
    error: { code: "ARCHIVE_CORRUPT", message: "压缩包数据损坏，无法继续", hint: "尝试重新下载或联系来源" },
    warnings: [], volumes: null, passwordTried: 0, deleted: [], createdAt: ago(25), startedAt: ago(24), endedAt: ago(20),
    log: ["解压到 67% 时 zlib 校验失败", "已删除临时目录"]
  },
  {
    id: "job-205", kind: "compress", state: "queued", phase: null,
    name: "项目文档.tar.zst", source: ["/vol1/项目/docs"], dest: "/vol1/下载/项目文档.tar.zst", order: 5,
    progress: null, currentFile: null, attempts: 0, error: null, warnings: [],
    volumes: null, passwordTried: 0, deleted: [], createdAt: ago(2), startedAt: null, endedAt: null,
    log: ["已入队，等待空闲槽位"]
  },
  {
    id: "job-206", kind: "extract", state: "done", phase: "landed",
    name: "旧文档.zip", source: ["/vol1/下载/旧文档.zip"], dest: "/vol1/下载/旧文档", order: 6,
    progress: { percent: 100, bytesDone: 320 * MB, bytesTotal: 320 * MB, speedBps: 0, etaSec: 0 },
    currentFile: null, attempts: 1, error: null,
    warnings: [{ code: "ENCODING_FIX_FAILED", message: "部分文件名编码修复失败，已保留原始字节" }],
    volumes: null, passwordTried: 0, deleted: [], createdAt: ago(95), startedAt: ago(94), endedAt: ago(90),
    log: ["解压完成", "部分文件名疑似乱码，可在详情中重新识别"]
  }
];

const vault: VaultEntry[] = [
  { id: "vault-1", name: "家里 NAS", password: "easyzip-demo", tags: ["常用"], note: "家庭备份", createdAt: ago(60 * 24 * 9), updatedAt: ago(60 * 24 * 9), lastUsedAt: ago(10), useCount: 3, source: "manual" },
  { id: "vault-2", name: "公司备份", password: "backup-2026", tags: ["工作"], note: "", createdAt: ago(60 * 24 * 3), updatedAt: ago(60 * 24 * 3), lastUsedAt: null, useCount: 0, source: "manual" }
];

const prefs: Prefs = {
  smartExtract: true,
  deleteAfter: false,
  tryVault: true,
  tryVaultCategories: [],
  theme: "light",
  defaultDir: "/vol1/下载",
  encoding: "auto"
};

const concurrency = 2;

const context = {
  uid: 1000,
  username: "jeefyang",
  isAdmin: true,
  accessibleFolders: ["/vol1/照片", "/vol1/下载", "/vol2/备份"],
  version: { app: "0.1.0-dev", os: "linux x86_64" },
  warning: "演示数据：当前为 Mock 模式，未连接真实引擎"
};

const db = { inbox, jobs, vault, prefs, context };

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function withEntryIds(archive: ArchiveItem): ArchiveItem {
  let next = 0;
  const files = clone(archive.files);
  const walk = (nodes: FileNode[]): void => {
    for (const node of nodes) {
      if (node.kind === "dir") walk(node.children || []);
      else {
        node.entryId = next;
        // 与 buildTree 的条目 id 对齐，刷新后仍能定位同一个条目。
        node.id = "e-" + next;
        next++;
      }
    }
  };
  walk(files);
  return { ...archive, files, loaded: archive.id !== "arc-secret" };
}

export function mockBootstrap(): Bootstrap {
  return clone({
    inbox: db.inbox.map(withEntryIds), jobs: mockListJobs(), vault: db.vault, prefs: db.prefs,
    context: db.context, concurrency
  });
}

function nextOrder(): number {
  return db.jobs.reduce((max, job) => Math.max(max, job.order), 0) + 1;
}

function parentPath(path: string): string {
  const parts = path.split("/");
  parts.pop();
  return parts.join("/") || "/";
}

export function mockCreateExtractJobs(archives: ArchiveItem[], destMode: "here" | "custom", dest: string, password = ""): Job[] {
  const touched = new Set<string>();
  const created = archives.map((archive) => {
    const order = nextOrder();
    const jobPassword = archive.password || password;
    if (jobPassword && !touched.has(jobPassword)) {
      touched.add(jobPassword);
      touchVaultByPassword(jobPassword);
    }
    const job: Job = {
      id: "job-" + (Date.now() + order),
      kind: "extract",
      state: "queued",
      phase: "queued",
      name: archive.name,
      source: [archive.path],
      dest: destMode === "custom" ? dest : parentPath(archive.path) + "/" + archive.name.replace(/\.(7z|zip|rar|tar|gz|bz2|xz|zst|lz4|br)(\.\d{3})?$/i, ""),
      order,
      progress: null,
      currentFile: null,
      attempts: 0,
      error: null,
      warnings: [],
      volumes: archive.volumes ? { isVolume: true, first: archive.volumes.first, total: archive.volumes.total, missing: [] } : null,
      passwordTried: 0,
      deleted: [],
      createdAt: new Date().toISOString(),
      startedAt: null,
      endedAt: null,
      log: ["已入队"]
    };
    db.jobs.push(job);
    return job;
  });
  return clone(created);
}

export function mockCreateCompressJob(input: CompressState): Job {
  const order = nextOrder();
  const name = input.name.trim() || "未命名";
  const job: Job = {
    id: "job-" + (Date.now() + order),
    kind: "compress",
    state: "queued",
    phase: null,
    name: name + "." + input.format,
    source: [...input.sources],
    dest: input.dest + "/" + name + "." + input.format,
    order,
    progress: null,
    currentFile: null,
    attempts: 0,
    error: null,
    warnings: [],
    volumes: null,
    passwordTried: 0,
    deleted: [],
    createdAt: new Date().toISOString(),
    startedAt: null,
    endedAt: null,
    log: ["已入队", "格式：" + input.format, "来源 " + input.sources.length + " 个"]
  };
  db.jobs.push(job);
  return clone(job);
}

export function mockCancelJob(id: string): Job | null {
  const job = db.jobs.find((item) => item.id === id);
  if (!job) return null;
  job.state = "cancelled";
  job.phase = "cancelled";
  job.endedAt = new Date().toISOString();
  job.log?.push("用户取消");
  return clone(job);
}

export function mockRetryJob(id: string): Job | null {
  const job = db.jobs.find((item) => item.id === id);
  if (!job) return null;
  job.state = "queued";
  job.phase = "queued";
  job.attempts += 1;
  job.error = null;
  job.progress = null;
  job.endedAt = null;
  job.log?.push("重新排队");
  return clone(job);
}

export function mockRetryDeleteSource(id: string): Job | null {
  const job = db.jobs.find((item) => item.id === id);
  if (!job) return null;
  job.warnings = job.warnings.filter((warning) => !warning.code.startsWith("SOURCE_DELETE_"));
  job.deleted = [...job.source];
  job.log?.push("已重试删除源文件");
  return clone(job);
}

export function mockClearFinished(): number {
  const before = db.jobs.length;
  db.jobs = db.jobs.filter((job) => !["done", "failed", "cancelled"].includes(job.state));
  return before - db.jobs.length;
}

function touchVaultByPassword(password: string): void {
  const entry = db.vault.find((item) => item.password === password);
  if (!entry) return;
  entry.lastUsedAt = new Date().toISOString();
  entry.useCount = (entry.useCount || 0) + 1;
}

export function mockAddVault(name: string, password: string, tags: string[] = [], overwrite = false, note = ""): VaultEntry {
  if (!password) throw new Error("密码不能为空");
  const cleanName = name.trim();
  const cleanTags = tags.length ? [...tags] : ["default"];
  const now = new Date().toISOString();
  if (overwrite && cleanName) {
    const existing = db.vault.find((entry) => entry.name === cleanName);
    if (existing) {
      if (db.vault.some((entry) => entry !== existing && entry.password === password)) {
        throw new Error("该密码已在密码库中");
      }
      existing.password = password;
      existing.tags = cleanTags;
      existing.note = note;
      existing.updatedAt = now;
      return clone(existing);
    }
  }
  if (db.vault.some((entry) => entry.password === password)) {
    throw new Error("该密码已在密码库中");
  }
  const entry: VaultEntry = {
    id: "vault-" + Date.now() + "-" + db.vault.length,
    name: cleanName || autoVaultName(),
    password,
    tags: cleanTags,
    note,
    createdAt: now,
    updatedAt: now,
    lastUsedAt: null,
    useCount: 0,
    source: "manual"
  };
  db.vault.push(entry);
  return clone(entry);
}

function autoVaultName(): string {
  const used = new Set(db.vault.map((entry) => entry.name));
  if (!used.has("密码")) return "密码";
  for (let i = 2; ; i++) {
    const name = "密码 (" + i + ")";
    if (!used.has(name)) return name;
  }
}

export function mockDeleteVault(id: string): boolean {
  const before = db.vault.length;
  db.vault = db.vault.filter((entry) => entry.id !== id);
  return db.vault.length !== before;
}

export function mockDeleteVaultMany(ids: string[]): number {
  const set = new Set(ids);
  const before = db.vault.length;
  db.vault = db.vault.filter((entry) => !set.has(entry.id));
  return before - db.vault.length;
}

export function mockSetVaultCategory(ids: string[], category: string): number {
  const set = new Set(ids);
  const tag = category.trim() || "default";
  let updated = 0;
  for (const entry of db.vault) {
    if (!set.has(entry.id)) continue;
    entry.tags = [tag];
    entry.updatedAt = new Date().toISOString();
    updated += 1;
  }
  return updated;
}

export function mockListVault(): VaultEntry[] {
  return clone(db.vault);
}

export function mockExportVault(): VaultExport {
  return clone({
    version: 2,
    exportedAt: new Date().toISOString(),
    entries: db.vault
  });
}

interface ImportRow {
  name: string;
  password: string;
  tags?: string[];
  note?: string;
}

function jsonImportRows(parsed: unknown, inherited: string[] = [], out: ImportRow[] = []): ImportRow[] {
  if (typeof parsed === "string") {
    out.push({ name: "", password: parsed, tags: [...inherited] });
    return out;
  }
  if (Array.isArray(parsed)) {
    for (const item of parsed) jsonImportRows(item, inherited, out);
    return out;
  }
  if (!parsed || typeof parsed !== "object") return out;
  const obj = parsed as Record<string, unknown>;
  if (Object.prototype.hasOwnProperty.call(obj, "entries") && Array.isArray(obj.entries)) {
    return jsonImportRows(obj.entries, inherited, out);
  }
  if (Object.prototype.hasOwnProperty.call(obj, "list") && Array.isArray(obj.list)) {
    const category = String(obj.Category ?? obj.category ?? "").trim();
    const tags = category ? [category] : [...inherited];
    for (const item of obj.list) jsonImportRows(item, tags, out);
    return out;
  }
  const ownTags = Array.isArray(obj.tags) ? obj.tags.map(String) : [];
  const category = String(obj.category ?? "").trim();
  const tags = ownTags.length ? ownTags : category ? [category] : [...inherited];
  out.push({
    name: String(obj.name ?? "").trim(),
    password: String(obj.password ?? ""),
    tags,
    note: String(obj.note ?? "")
  });
  return out;
}

function parseCsvLine(line: string): string[] {
  const cells: string[] = [];
  let cell = "";
  let quoted = false;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (quoted) {
      if (ch === '"') {
        if (line[i + 1] === '"') {
          cell += '"';
          i++;
        } else {
          quoted = false;
        }
      } else {
        cell += ch;
      }
    } else if (ch === '"') {
      quoted = true;
    } else if (ch === ",") {
      cells.push(cell);
      cell = "";
    } else {
      cell += ch;
    }
  }
  cells.push(cell);
  return cells;
}

function splitCategories(value: string): string[] {
  return value.split(/[|;]/).map((part) => part.trim()).filter(Boolean);
}

function importRows(text: string, fileName: string): ImportRow[] {
  const clean = text.replace(/^\uFEFF/, "");
  const lower = fileName.toLowerCase();
  if (lower.endsWith(".json")) {
    return jsonImportRows(JSON.parse(clean));
  }
  const lines = clean.split(/\r?\n/);
  if (lower.endsWith(".csv")) {
    const nonEmpty = lines.filter((line) => line.trim() !== "");
    if (!nonEmpty.length) return [];
    const cols = parseCsvLine(nonEmpty[0]).map((cell) => cell.trim().toLowerCase());
    const passAt = cols.indexOf("password");
    if (passAt < 0) throw new Error("CSV 缺少 password 列");
    const nameAt = cols.indexOf("name");
    const categoryAt = cols.indexOf("category");
    const tagsAt = cols.indexOf("tags");
    const noteAt = cols.indexOf("note");
    return nonEmpty.slice(1).map((line) => {
      const cells = parseCsvLine(line);
      const tags = splitCategories((categoryAt >= 0 ? cells[categoryAt] : "") || "");
      const tagList = tags.length ? tags : splitCategories((tagsAt >= 0 ? cells[tagsAt] : "") || "");
      return {
        name: nameAt >= 0 ? (cells[nameAt] || "").trim() : "",
        password: cells[passAt] || "",
        tags: tagList,
        note: noteAt >= 0 ? (cells[noteAt] || "") : ""
      };
    }).filter((row) => row.password.trim() !== "");
  }
  return lines.map((line) => line.trim()).filter(Boolean).map((password) => ({ name: "", password, tags: [] }));
}

export function mockImportVault(text: string, fileName: string, overwrite: boolean): VaultImportResult {
  const rows = importRows(text, fileName);
  const result: VaultImportResult = { total: rows.length, imported: 0, overwritten: 0, skipped: 0, importedIds: [] };
  const importedByPassword = new Map<string, string>();
  const hadCategory = rows.some((row) => (row.tags || []).length > 0);
  for (const row of rows) {
    const password = row.password;
    if (!password) {
      result.skipped += 1;
      continue;
    }
    const tags = row.tags && row.tags.length ? row.tags : ["default"];
    const name = row.name.trim();
    const byName = name ? db.vault.find((entry) => entry.name === name) : undefined;
    if (byName) {
      if (byName.password === password) {
        result.skipped += 1;
        continue;
      }
      if (importedByPassword.has(password)) {
        result.skipped += 1;
        continue;
      }
      if (!overwrite) {
        result.skipped += 1;
        result.conflicts = [...(result.conflicts || []), { name, index: 0 }];
        continue;
      }
      if (db.vault.some((entry) => entry !== byName && entry.password === password)) {
        result.skipped += 1;
        continue;
      }
      byName.password = password;
      byName.tags = [...tags];
      byName.note = row.note || "";
      byName.updatedAt = new Date().toISOString();
      importedByPassword.set(password, byName.id);
      result.overwritten += 1;
      continue;
    }
    if (db.vault.some((entry) => entry.password === password)) {
      result.skipped += 1;
      continue;
    }
    const now = new Date().toISOString();
    const entry: VaultEntry = {
      id: "vault-" + Date.now() + "-" + db.vault.length,
      name: name || autoVaultName(),
      password,
      tags: [...tags],
      note: row.note || "",
      createdAt: now,
      updatedAt: now,
      lastUsedAt: null,
      useCount: 0,
      source: "import"
    };
    db.vault.push(entry);
    importedByPassword.set(password, entry.id);
    result.importedIds = [...(result.importedIds || []), entry.id];
    result.imported += 1;
  }
  result.needsCategory = !hadCategory && Boolean(result.importedIds?.length);
  return result;
}

export function mockListJobs(): Job[] {
  const active = (job: Job) => ["queued", "running", "waiting_password", "cancelling"].includes(job.state);
  const sorted = [...db.jobs].sort((a, b) => {
    const aActive = active(a);
    if (aActive !== active(b)) return aActive ? -1 : 1;
    if (aActive) return a.order - b.order || (a.id < b.id ? -1 : 1);
    const aEnd = a.endedAt ? Date.parse(a.endedAt) : 0;
    const bEnd = b.endedAt ? Date.parse(b.endedAt) : 0;
    return bEnd - aEnd || (a.id < b.id ? -1 : 1);
  });
  return clone(sorted);
}

export function mockReorderJobs(order: string[]): Job[] {
  order.forEach((id, index) => {
    const job = db.jobs.find((item) => item.id === id);
    if (job) job.order = index + 1;
  });
  return mockListJobs();
}

export function mockUpdatePrefs(patch: Partial<Prefs>): Prefs {
  Object.assign(db.prefs, patch);
  return clone(db.prefs);
}

export function mockJobPassword(id: string, password = ""): Job | null {
  const job = db.jobs.find((item) => item.id === id);
  if (!job) return null;
  job.state = "queued";
  job.phase = "queued";
  job.passwordTried += 1;
  touchVaultByPassword(password);
  job.log?.push("已提交手动密码，重新排队");
  return clone(job);
}

const remedySamples: EncodingPlan["items"] = [
  { nameRaw: "suLK1M7EvP4udHh0", to: "测试文件.txt" },
  { nameRaw: "sai45i5kb2M=", to: "报告.doc" },
  { nameRaw: "tdrI/bj2zsS8/i50eHQ=", to: "第三个文件.txt" }
];

export function mockEncodingPlan(jobId: string, encoding: string): EncodingPlan {
  const job = db.jobs.find((item) => item.id === jobId);
  const manual = encoding !== "" && encoding !== "auto";
  return {
    jobId,
    target: job?.dest || "/vol1/下载/旧文档",
    encoding: manual ? encoding : "gb18030",
    confidence: manual ? 1 : 0.92,
    needsFix: true,
    suspected: false,
    manual,
    allowed: true,
    total: remedySamples.length,
    skipped: 0,
    items: clone(remedySamples)
  };
}

export function mockApplyEncoding(jobId: string, encoding: string): {
  jobId: string; encoding: string; planned: number; applied: number; skipped: number; failed: number;
} {
  const job = db.jobs.find((item) => item.id === jobId);
  job?.log?.push("已按 " + (encoding || "自动检测") + " 重新识别并重命名 3 个条目");
  return {
    jobId,
    encoding: encoding || "gb18030",
    planned: remedySamples.length,
    applied: remedySamples.length,
    skipped: 0,
    failed: 0
  };
}

function mockArchiveFor(path: string): ArchiveItem | undefined {
  return db.inbox.find((archive) => archive.path === path || archive.name === path);
}

interface FlatFile {
  node: FileNode;
  path: string;
}

function flattenFiles(nodes: FileNode[], prefix = "", out: FlatFile[] = []): FlatFile[] {
  for (const node of nodes) {
    const path = prefix ? prefix + "/" + node.name : node.name;
    if (node.kind === "dir") {
      flattenFiles(node.children || [], path, out);
    } else {
      out.push({ node, path });
    }
  }
  return out;
}

export function mockEntries(path: string, password?: string): EntriesPage {
  const archive = mockArchiveFor(path);
  if (archive?.id === "arc-secret" && password !== "backup-2026") {
    const code = password ? "PASSWORD_WRONG" : "PASSWORD_REQUIRED";
    const message = password ? "密码错误，请重试" : "该压缩包已加密，请输入密码";
    throw Object.assign(new Error(message), { code });
  }
  if (archive?.id === "arc-secret" && password) touchVaultByPassword(password);
  const files = archive ? flattenFiles(archive.files) : [];
  const entries: ArchiveEntry[] = files.map((file, index) => ({
    index,
    nameDisplay: file.path,
    isDir: false,
    size: file.node.size || 0
  }));
  return {
    entries,
    total: entries.length,
    offset: 0,
    limit: entries.length,
    encodingDetected: archive?.options.encoding === "auto" ? "utf-8" : archive?.options.encoding || "utf-8",
    confidence: 1,
    needsFix: false,
    encodingManual: false,
    fingerprint: "mock"
  };
}

const transparentPng = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

export function mockPreview(path: string, entryId: number): PreviewData {
  const archive = mockArchiveFor(path);
  const files = archive ? flattenFiles(archive.files) : [];
  const file = files[entryId];
  if (!file) throw new Error("条目不存在");
  const kind = file.node.preview?.kind || "binary";
  if (kind === "text") {
    return {
      entryId, name: file.path, kind: "text", mime: "text/plain",
      content: file.node.preview?.content || "", base64: false,
      size: file.node.size || 0, truncated: false
    };
  }
  if (kind === "image") {
    return {
      entryId, name: file.path, kind: "image", mime: "image/png",
      content: transparentPng, base64: true, size: file.node.size || 0, truncated: false
    };
  }
  return {
    entryId, name: file.path, kind: "binary", mime: "application/octet-stream",
    content: "", base64: false, size: file.node.size || 0, truncated: false
  };
}

export function mockListDir(path: string): { path: string; entries: FsEntry[] } {
  const root = path.replace(/\/+$/, "") || "/";
  const dirs: FsEntry[] = [];
  const files: FsEntry[] = [];
  if (root === "/") {
    dirs.push(
      { name: "vol1", path: "/vol1", isDir: true, size: 0, modified: "" },
      { name: "vol2", path: "/vol2", isDir: true, size: 0, modified: "" }
    );
  } else if (root === "/vol1") {
    dirs.push(
      { name: "照片", path: "/vol1/照片", isDir: true, size: 0, modified: "" },
      { name: "下载", path: "/vol1/下载", isDir: true, size: 0, modified: "" },
      { name: "文档", path: "/vol1/文档", isDir: true, size: 0, modified: "" }
    );
  } else if (root === "/vol1/照片") {
    dirs.push({ name: "2026 旅行", path: "/vol1/照片/2026 旅行", isDir: true, size: 0, modified: "" });
    files.push(
      { name: "IMG_0001.jpg", path: "/vol1/照片/IMG_0001.jpg", isDir: false, size: 4.2 * MB, modified: "" },
      { name: "IMG_0002.jpg", path: "/vol1/照片/IMG_0002.jpg", isDir: false, size: 3.8 * MB, modified: "" }
    );
  } else if (root === "/vol1/文档") {
    files.push({ name: "行程.txt", path: "/vol1/文档/行程.txt", isDir: false, size: 2.1 * 1024, modified: "" });
  }
  files.push(...db.inbox
    .filter((archive) => archive.path.startsWith(root === "/" ? "/" : root + "/"))
    .filter((archive) => !archive.path.slice(root === "/" ? 1 : root.length + 1).includes("/"))
    .map((archive) => ({
      name: archive.name, path: archive.path, isDir: false,
      size: archive.sizeBytes, modified: new Date().toISOString()
    })));
  return { path: root, entries: [...dirs, ...files] };
}

export function mockScanFolder(path: string): { path: string; packages: ScanPackage[] } {
  return {
    path,
    packages: db.inbox.map((archive) => ({
      name: archive.name,
      path: archive.path,
      size: archive.sizeBytes,
      isVolume: Boolean(archive.volumes),
      total: archive.volumes?.total || 1
    }))
  };
}
