import type {
  ArchiveItem, Bootstrap, CompressState, EntriesPage, ExtractDefaults, FsEntry, Job, Prefs,
  PreviewData, ScanPackage, VaultEntry
} from "./types";
import { PREVIEW_MAX_BYTES } from "./types";
import {
  mockAddVault, mockBootstrap, mockCancelJob, mockClearFinished,
  mockCreateCompressJob, mockCreateExtractJobs, mockDeleteVault, mockEntries, mockJobPassword,
  mockListDir, mockPreview, mockRetryJob, mockScanFolder, mockUpdatePrefs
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

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, {
    ...init,
    headers: {
      "Content-Type": "application/json",
      ...(init?.headers || {})
    }
  });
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

export async function bootstrap(): Promise<Bootstrap> {
  if (mockMode) return mockBootstrap();
  const [context, prefs, vaultRaw, jobsRaw, concurrencyRaw] = await Promise.all([
    request<Bootstrap["context"]>("/api/context"),
    request<Prefs>("/api/prefs"),
    request<unknown>("/api/vault"),
    request<unknown>("/api/jobs"),
    request<{ n?: number }>("/api/admin/concurrency")
  ]);
  return {
    context,
    prefs,
    vault: arrayOf<VaultEntry>(vaultRaw, "entries"),
    jobs: arrayOf<Job>(jobsRaw, "jobs"),
    inbox: [],
    concurrency: concurrencyRaw.n ?? 2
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
    jobs: arrayOf<Job>(data, "jobs"),
    rejected: arrayOf<RejectedItem>(data, "rejected")
  };
}

export async function createCompressJob(input: CompressState): Promise<Job> {
  if (mockMode) return mockCreateCompressJob(input);
  const data = await request<{ job?: Job; jobs?: Job[] }>("/api/jobs", {
    method: "POST",
    body: JSON.stringify({
      kind: "compress",
      sources: input.sources,
      dest: input.dest,
      format: input.format,
      level: input.level,
      password: input.password,
      splitSize: input.split === "0" ? "" : input.split,
      method: input.solid ? "solid" : "normal",
      solid: input.solid,
      dictionary: input.dictionary,
      testAfter: input.testAfter,
      deleteSource: false
    })
  });
  const job = data.job ?? data.jobs?.[0];
  if (!job) throw new ApiError("EMPTY_RESPONSE", "服务端没有返回任务");
  return job;
}

export async function cancelJob(id: string): Promise<Job | null> {
  if (mockMode) return mockCancelJob(id);
  return request<Job>("/api/jobs/" + encodeURIComponent(id) + "/cancel", { method: "POST", body: "{}" });
}

export async function retryJob(id: string): Promise<Job | null> {
  if (mockMode) return mockRetryJob(id);
  return request<Job>("/api/jobs/" + encodeURIComponent(id) + "/retry", { method: "POST", body: "{}" });
}

export async function submitJobPassword(id: string, password: string): Promise<Job | null> {
  if (mockMode) return mockJobPassword(id);
  return request<Job>("/api/jobs/" + encodeURIComponent(id) + "/password", {
    method: "POST",
    body: JSON.stringify({ password })
  });
}

export async function clearFinished(): Promise<number> {
  if (mockMode) return mockClearFinished();
  const data = await request<{ removed?: number }>("/api/jobs/clear-finished", { method: "POST", body: "{}" });
  return data.removed ?? 0;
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

export async function addVaultEntry(name: string, password: string): Promise<VaultEntry> {
  if (mockMode) return mockAddVault(name, password);
  return request<VaultEntry>("/api/vault", { method: "POST", body: JSON.stringify({ name, password }) });
}

export async function deleteVaultEntry(id: string): Promise<boolean> {
  if (mockMode) return mockDeleteVault(id);
  await request<unknown>("/api/vault/" + encodeURIComponent(id), { method: "DELETE" });
  return true;
}
