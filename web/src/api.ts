import type {
  ArchiveItem, Bootstrap, CompressState, EncodingPlan, EntriesPage, ExtractDefaults, FsEntry, Job,
  Prefs, PreviewData, ScanPackage, UpdateStatus, VaultEntry, VaultExport, VaultImportResult
} from "./types";
import { PREVIEW_MAX_BYTES } from "./types";
import {
  mockAddVault, mockApplyEncoding, mockBootstrap, mockCancelJob, mockClearFinished,
  mockCreateCompressJob, mockCreateExtractJobs, mockDeleteVault, mockEncodingPlan, mockEntries,
  mockExportVault, mockImportVault, mockJobPassword, mockListJobs, mockListDir, mockListVault,
  mockPreview, mockReorderJobs, mockRetryDeleteSource, mockRetryJob, mockScanFolder, mockUpdatePrefs
} from "./mock";

let mockMode = true;

export function setMockMode(value: boolean): void {
  mockMode = value;
}

export function isMockMode(): boolean {
  return mockMode;
}

export class ApiError extends Error {
  code: string;
  hint?: string;

  constructor(code: string, message: string, hint?: string) {
    super(message);
    this.name = "ApiError";
    this.code = code;
    this.hint = hint;
  }
}

interface Envelope<T> {
  ok?: boolean;
  data?: T;
  error?: { code?: string; message?: string; hint?: string };
}

async function request<T>(path: string, init?: RequestInit, timeoutMs = 20000): Promise<T> {
  const isForm = typeof FormData !== "undefined" && init?.body instanceof FormData;
  // 相对路径：生产挂在 /app/easyzip/ 网关前缀下，绝对 /api 会绕过前缀。
  const url = path.replace(/^\/+/, "");
  const controller = new AbortController();
  const timer = window.setTimeout(() => controller.abort(), timeoutMs);
  let response: Response;
  try {
    response = await fetch(url, {
      ...init,
      signal: init?.signal ?? controller.signal,
      headers: {
        ...(isForm ? {} : { "Content-Type": "application/json" }),
        ...(init?.headers || {})
      }
    });
  } catch (error) {
    if (controller.signal.aborted) throw new ApiError("TIMEOUT", "请求超时，服务没有响应", "稍后重试，或检查服务状态");
    throw error;
  } finally {
    window.clearTimeout(timer);
  }
  let payload: Envelope<T> | null = null;
  try {
    payload = (await response.json()) as Envelope<T>;
  } catch {
    payload = null;
  }
  if (!response.ok || payload?.ok === false) {
    const error = payload?.error;
    throw new ApiError(
      error?.code || "HTTP_" + response.status,
      error?.message || "请求失败（HTTP " + response.status + "）",
      error?.hint
    );
  }
  return (payload?.data ?? payload) as T;
}

function arrayOf<T>(value: unknown, key: string): T[] {
  if (Array.isArray(value)) return value as T[];
  if (value && typeof value === "object" && Array.isArray((value as Record<string, unknown>)[key])) {
    return (value as Record<string, T[]>)[key];
  }
  return [];
}

// 后端空切片在部分路径上会序列化成 null（SPEC 要求它们是数组）。
// 在 API 边界统一补齐，避免队列/设置页读 .length 时崩溃。
function normalizeJob(job: Job): Job {
  return {
    ...job,
    source: Array.isArray(job.source) ? job.source : [],
    warnings: Array.isArray(job.warnings) ? job.warnings : [],
    log: Array.isArray(job.log) ? job.log : undefined,
    deleted: Array.isArray(job.deleted) ? job.deleted : undefined,
    volumes: job.volumes
      ? { ...job.volumes, missing: Array.isArray(job.volumes.missing) ? job.volumes.missing : [] }
      : job.volumes
  };
}

function jobsOf(value: unknown, key = "jobs"): Job[] {
  return arrayOf<Job>(value, key).map(normalizeJob);
}

function normalizeVaultEntry(entry: VaultEntry): VaultEntry {
  return { ...entry, tags: Array.isArray(entry.tags) ? entry.tags : [], note: entry.note ?? "" };
}

export async function bootstrap(): Promise<Bootstrap> {
  if (mockMode) return mockBootstrap();
  // 身份与偏好是启动必需；密码库、任务与并发数失败时降级为空数据，
  // 不让单个接口拖垮整个界面。
  const [context, prefs] = await Promise.all([
    request<Bootstrap["context"]>("/api/context"),
    request<Prefs>("/api/prefs")
  ]);
  const [vaultRaw, jobsRaw, concurrencyRaw] = await Promise.allSettled([
    request<unknown>("/api/vault"),
    request<unknown>("/api/jobs"),
    request<{ n?: number }>("/api/admin/concurrency")
  ]);
  return {
    context,
    prefs,
    vault: vaultRaw.status === "fulfilled"
      ? arrayOf<VaultEntry>(vaultRaw.value, "entries").map(normalizeVaultEntry)
      : [],
    jobs: jobsRaw.status === "fulfilled" ? jobsOf(jobsRaw.value) : [],
    inbox: [],
    concurrency: concurrencyRaw.status === "fulfilled" ? concurrencyRaw.value.n ?? 2 : 2
  };
}

export interface RejectedItem {
  path?: string;
  code?: string;
  message?: string;
}

export interface ExtractSubmitResult {
  jobs: Job[];
  rejected: RejectedItem[];
}

export async function createExtractJobs(archives: ArchiveItem[], extract: ExtractDefaults): Promise<ExtractSubmitResult> {
  if (mockMode) {
    return { jobs: mockCreateExtractJobs(archives, extract.destMode, extract.dest), rejected: [] };
  }
  const data = await request<{ jobs?: Job[]; rejected?: RejectedItem[] }>("/api/jobs", {
    method: "POST",
    body: JSON.stringify({
      kind: "extract",
      items: archives.map((archive) => ({
        path: archive.path,
        options: {
          smartExtract: archive.options.smartExtract,
          deleteSource: archive.options.deleteSource,
          encoding: archive.options.encoding,
          password: archive.password || undefined
        }
      })),
      defaults: {
        destMode: extract.destMode,
        dest: extract.destMode === "custom" ? extract.dest : "",
        overwrite: "rename",
        password: extract.password || null,
        tryVault: extract.tryVault
      }
    })
  });
  return {
    jobs: jobsOf(data),
    rejected: arrayOf<RejectedItem>(data, "rejected")
  };
}

function splitBytes(value: string): number {
  const match = /^(\d+)\s*(MB|GB)$/i.exec(value.trim());
  if (!match) return 0;
  const size = Number(match[1]);
  return size * (match[2].toUpperCase() === "GB" ? 1024 * 1024 * 1024 : 1024 * 1024);
}

function joinPath(dir: string, name: string): string {
  return dir.replace(/[\\/]+$/, "") + "/" + name;
}

export async function createCompressJob(input: CompressState): Promise<Job> {
  if (mockMode) return mockCreateCompressJob(input);
  const name = input.name.trim();
  const dest = joinPath(input.dest, name + "." + input.format);
  const data = await request<{ job?: Job; jobs?: Job[] }>("/api/jobs", {
    method: "POST",
    body: JSON.stringify({
      kind: "compress",
      sources: input.sources,
      dest,
      format: input.format,
      level: input.level,
      password: input.password,
      splitSize: splitBytes(input.split),
      method: "",
      solid: input.solid,
      dictionary: input.dictionary,
      testAfter: input.testAfter,
      deleteSource: false
    })
  });
  const job = data.job ?? data.jobs?.[0];
  if (!job) throw new ApiError("EMPTY_RESPONSE", "服务端没有返回任务");
  return normalizeJob(job);
}

export interface JobPage {
  jobs: Job[];
  nextCursor: string | null;
}

export async function listJobs(cursor = ""): Promise<JobPage> {
  if (mockMode) return { jobs: mockListJobs(), nextCursor: null };
  const query = "/api/jobs?limit=50" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : "");
  const data = await request<{ jobs?: Job[]; nextCursor?: string | null }>(query);
  return { jobs: jobsOf(data), nextCursor: data?.nextCursor || null };
}

export async function reorderJobs(order: string[]): Promise<Job[]> {
  if (mockMode) return mockReorderJobs(order);
  const data = await request<{ jobs?: Job[] }>("/api/jobs/reorder", {
    method: "POST",
    body: JSON.stringify({ order })
  });
  return jobsOf(data);
}

export async function cancelJob(id: string): Promise<Job | null> {
  if (mockMode) return mockCancelJob(id);
  const job = await request<Job | null>("/api/jobs/" + encodeURIComponent(id) + "/cancel", { method: "POST", body: "{}" });
  return job ? normalizeJob(job) : null;
}

export async function retryJob(id: string): Promise<Job | null> {
  if (mockMode) return mockRetryJob(id);
  const job = await request<Job | null>("/api/jobs/" + encodeURIComponent(id) + "/retry", { method: "POST", body: "{}" });
  return job ? normalizeJob(job) : null;
}

export async function retryDeleteSource(id: string): Promise<Job | null> {
  if (mockMode) return mockRetryDeleteSource(id);
  const job = await request<Job | null>("/api/jobs/" + encodeURIComponent(id) + "/delete-source", { method: "POST", body: "{}" });
  return job ? normalizeJob(job) : null;
}

export interface JobPasswordResult {
  job: Job | null;
  saved: VaultEntry | null;
  saveError: string | null;
}

export async function submitJobPassword(
  id: string,
  password: string,
  opts: { save?: boolean; name?: string } = {}
): Promise<JobPasswordResult> {
  if (mockMode) return { job: mockJobPassword(id), saved: null, saveError: null };
  const data = await request<{ jobs?: Job[]; saved?: VaultEntry; saveError?: { message?: string } }>("/api/jobs/password", {
    method: "POST",
    body: JSON.stringify({ jobIds: [id], password, save: opts.save ?? false, name: opts.name || "" })
  });
  return {
    job: jobsOf(data)[0] ?? null,
    saved: data?.saved ? normalizeVaultEntry(data.saved) : null,
    saveError: data?.saveError?.message || null
  };
}

export async function clearFinished(scope: "mine" | "all" = "mine"): Promise<number> {
  if (mockMode) return mockClearFinished();
  const data = await request<{ removed?: number }>("/api/jobs/clear-finished", {
    method: "POST",
    body: JSON.stringify({ scope })
  });
  return data.removed ?? 0;
}

export async function authorizePaths(paths: string[]): Promise<string[]> {
  if (!paths.length || mockMode) return paths;
  const data = await request<{ registered?: string[] }>("/api/fs/authorize", {
    method: "POST",
    body: JSON.stringify({ paths })
  });
  return data.registered ?? [];
}

export async function savePrefs(patch: Partial<Prefs>): Promise<Prefs | null> {
  if (mockMode) return mockUpdatePrefs(patch);
  return request<Prefs>("/api/prefs", { method: "PUT", body: JSON.stringify(patch) });
}

export async function saveConcurrency(maxConcurrent: number): Promise<void> {
  if (mockMode) return;
  await request<unknown>("/api/admin/concurrency", {
    method: "PUT",
    body: JSON.stringify({ n: maxConcurrent })
  });
}

export async function listDir(path: string): Promise<{ path: string; entries: FsEntry[] }> {
  if (mockMode) return mockListDir(path);
  return request<{ path: string; entries: FsEntry[] }>("/api/fs/list?path=" + encodeURIComponent(path));
}

export async function scanFolder(path: string): Promise<{ path: string; packages: ScanPackage[] }> {
  if (mockMode) return mockScanFolder(path);
  return request<{ path: string; packages: ScanPackage[] }>("/api/fs/scan?path=" + encodeURIComponent(path));
}

export async function loadEntries(
  path: string,
  opts: { password?: string; encoding?: string } = {}
): Promise<EntriesPage> {
  if (mockMode) {
    try {
      return mockEntries(path, opts.password);
    } catch (error) {
      const candidate = error as { code?: string; message?: string };
      if (candidate?.code) throw new ApiError(candidate.code, candidate.message || "读取失败");
      throw error;
    }
  }
  const query = new URLSearchParams({ path, offset: "0", limit: "1000" });
  if (opts.password) query.set("password", opts.password);
  if (opts.encoding && opts.encoding !== "auto") query.set("encoding", opts.encoding);
  return request<EntriesPage>("/api/archives/entries?" + query.toString());
}

export async function loadPreview(input: {
  path: string;
  entryId: number;
  password?: string;
  encoding?: string;
  maxBytes?: number;
}): Promise<PreviewData> {
  const maxBytes = input.maxBytes ?? PREVIEW_MAX_BYTES;
  if (mockMode) return mockPreview(input.path, input.entryId);
  const query = new URLSearchParams({
    path: input.path,
    entryId: String(input.entryId),
    maxBytes: String(maxBytes)
  });
  if (input.password) query.set("password", input.password);
  if (input.encoding && input.encoding !== "auto") query.set("encoding", input.encoding);
  return request<PreviewData>("/api/archives/preview?" + query.toString());
}

export async function rememberEncoding(fingerprint: string, encoding: string): Promise<void> {
  if (mockMode) return;
  await request<unknown>("/api/archives/encoding", {
    method: "PATCH",
    body: JSON.stringify({ fingerprint, encoding })
  });
}

export async function addVaultEntry(
  name: string,
  password: string,
  tags: string[] = [],
  overwrite = false
): Promise<VaultEntry> {
  if (mockMode) return mockAddVault(name, password, tags, overwrite);
  const data = await request<{ entry?: VaultEntry }>("/api/vault", {
    method: "POST",
    body: JSON.stringify({ name, password, tags, overwrite })
  });
  if (!data.entry) throw new Error("服务端没有返回条目");
  return normalizeVaultEntry(data.entry);
}

export async function deleteVaultEntry(id: string): Promise<boolean> {
  if (mockMode) return mockDeleteVault(id);
  await request<unknown>("/api/vault/" + encodeURIComponent(id), { method: "DELETE" });
  return true;
}

export async function loadVault(): Promise<VaultEntry[]> {
  if (mockMode) return mockListVault();
  const data = await request<unknown>("/api/vault");
  return arrayOf<VaultEntry>(data, "entries").map(normalizeVaultEntry);
}

export async function importVault(file: File, overwrite: boolean): Promise<VaultImportResult> {
  if (mockMode) return mockImportVault(await file.text(), file.name, overwrite);
  const form = new FormData();
  form.append("file", file);
  form.append("overwrite", overwrite ? "1" : "0");
  return request<VaultImportResult>("/api/vault/import", { method: "POST", body: form }, 60000);
}

export async function exportVault(): Promise<VaultExport> {
  if (mockMode) return mockExportVault();
  return request<VaultExport>("/api/vault/export");
}

export interface UpdateResult {
  version?: string;
  previous?: string;
  frontend?: boolean;
  restarting?: boolean;
  rolledBack?: boolean;
  message?: string;
}

export async function uploadUpdate(file: File, sha256: string): Promise<UpdateResult> {
  const form = new FormData();
  form.append("file", file);
  if (sha256.trim()) form.append("sha256", sha256.trim());
  // 更新包最大 200MB，上传时间可能远超普通请求。
  return request<UpdateResult>("/api/admin/update", { method: "POST", body: form }, 10 * 60 * 1000);
}

export async function fetchUpdateStatus(): Promise<UpdateStatus> {
  return request<UpdateStatus>("/api/admin/update");
}

export async function rollbackUpdate(): Promise<UpdateResult> {
  return request<UpdateResult>("/api/admin/rollback", { method: "POST", body: "{}" });
}

export interface EncodingApplyResult {
  jobId?: string;
  encoding?: string;
  planned?: number;
  applied?: number;
  skipped?: number;
  failed?: number;
}

export async function fetchEncodingPlan(jobId: string, encoding = ""): Promise<EncodingPlan> {
  if (mockMode) return mockEncodingPlan(jobId, encoding);
  const query = encoding ? "?encoding=" + encodeURIComponent(encoding) : "";
  return request<EncodingPlan>("/api/jobs/" + encodeURIComponent(jobId) + "/encoding" + query);
}

export async function applyEncodingFix(jobId: string, encoding: string): Promise<EncodingApplyResult> {
  if (mockMode) return mockApplyEncoding(jobId, encoding);
  return request<EncodingApplyResult>("/api/jobs/" + encodeURIComponent(jobId) + "/encoding", {
    method: "POST",
    body: JSON.stringify({ encoding, confirm: true })
  });
}

export async function fetchDiagnostics(): Promise<string> {
  if (mockMode) {
    return JSON.stringify({
      generatedAt: new Date().toISOString(),
      version: "0.1.0-dev",
      mock: true
    }, null, 2);
  }
  const response = await fetch("api/diagnostics");
  const payload = (await response.json().catch(() => null)) as Envelope<unknown> | null;
  if (!response.ok || payload?.ok === false) {
    throw new ApiError(payload?.error?.code || "HTTP_" + response.status, payload?.error?.message || "读取诊断信息失败");
  }
  return JSON.stringify(payload?.data ?? payload, null, 2);
}
