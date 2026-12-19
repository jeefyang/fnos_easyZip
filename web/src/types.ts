export type Route = "extract" | "compress" | "queue" | "vault" | "settings";
export type Theme = "light" | "dark";
export type Encoding = "auto" | "gb18030" | "big5" | "cp932" | "cp949" | "cp1252" | "cp437";

export const ENCODINGS: Encoding[] = ["auto", "gb18030", "big5", "cp932", "cp949", "cp1252", "cp437"];

// 与后端 httpapi.defaultPreviewBytes 保持一致，界面文案与请求共用。
export const PREVIEW_MAX_BYTES = 256 * 1024;
export type JobKind = "extract" | "compress";
export type JobState =
  | "queued"
  | "running"
  | "waiting_password"
  | "cancelling"
  | "done"
  | "failed"
  | "cancelled";
export type JobFilter = "all" | "running" | "done" | "failed";
export type DestMode = "here" | "custom";

export interface PreviewData {
  entryId?: number;
  name?: string;
  nameRaw?: string;
  nameDisplay?: string;
  encodingDetected?: string;
  confidence?: number;
  needsFix?: boolean;
  encodingManual?: boolean;
  kind: "text" | "image" | "binary";
  mime?: string;
  content?: string;
  base64?: boolean;
  encoding?: string;
  size?: number;
  truncated?: boolean;
}

export interface FileNode {
  id: string;
  entryId?: number;
  name: string;
  kind: "dir" | "file";
  size?: number;
  children?: FileNode[];
  preview?: PreviewData;
  previewError?: string;
}

export interface ArchiveOptions {
  smartExtract: boolean;
  deleteSource: boolean;
  encoding: Encoding;
}

export interface ArchiveEncodingMeta {
  detected: string;
  confidence: number;
  needsFix: boolean;
  manual: boolean;
}

export interface ArchiveItem {
  id: string;
  name: string;
  path: string;
  format: string;
  sizeBytes: number;
  itemCount: number;
  volumes?: { first: number; total: number };
  options: ArchiveOptions;
  files: FileNode[];
  fingerprint?: string;
  password?: string;
  encodingMeta?: ArchiveEncodingMeta;
  loaded?: boolean;
  loading?: boolean;
  error?: string;
}

export interface ExtractDefaults {
  destMode: DestMode;
  dest: string;
  password: string;
  tryVault: boolean;
  tryVaultCategories: string[];
  savePassword: boolean;
}

export interface Progress {
  percent: number;
  bytesDone: number;
  bytesTotal: number;
  speedBps: number;
  etaSec: number;
}

export interface JobError {
  code: string;
  message: string;
  hint?: string;
}

export interface JobVolumeState {
  isVolume: boolean;
  first: number;
  total: number;
  missing: number[];
}

export interface Job {
  id: string;
  kind: JobKind;
  state: JobState;
  phase?: string | null;
  name: string;
  source: string[];
  dest?: string | null;
  order: number;
  progress?: Progress | null;
  currentFile?: string | null;
  attempts: number;
  error?: JobError | null;
  warnings: { code: string; message: string }[];
  volumes?: JobVolumeState | null;
  passwordTried: number;
  passwordConflict?: boolean;
  deleted?: string[];
  createdAt: string;
  startedAt?: string | null;
  endedAt?: string | null;
  log?: string[];
}

export interface VaultEntry {
  id: string;
  name: string;
  password: string;
  tags: string[];
  note: string;
  createdAt: string;
  updatedAt?: string | null;
  lastUsedAt?: string | null;
  useCount?: number;
  source: string;
}

export interface VaultImportConflict {
  name: string;
  index: number;
}

export interface VaultImportInvalid {
  index: number;
  reason: string;
}

export interface VaultImportResult {
  total: number;
  imported: number;
  overwritten: number;
  skipped: number;
  importedIds?: string[];
  needsCategory?: boolean;
  conflicts?: VaultImportConflict[];
  invalid?: VaultImportInvalid[];
}

export type VaultSortKey =
  | "name"
  | "password"
  | "category"
  | "note"
  | "source"
  | "useCount"
  | "lastUsedAt"
  | "createdAt"
  | "updatedAt";

export interface VaultCategoryPrompt {
  open: boolean;
  ids: string[];
  imported: number;
  fileName: string;
  category: string;
}

export interface VaultExport {
  version: number;
  exportedAt: string;
  entries: VaultEntry[];
}

export interface Prefs {
  smartExtract: boolean;
  deleteAfter: boolean;
  tryVault: boolean;
  tryVaultCategories: string[];
  theme: Theme;
  defaultDir: string;
  encoding: Encoding;
}

export interface FsEntry {
  name: string;
  path: string;
  isDir: boolean;
  size: number;
  modified: string;
}

export interface ScanPackage {
  name: string;
  path: string;
  size: number;
  isVolume: boolean;
  total: number;
  missing?: string[];
  missingFirst?: boolean;
}

export interface ArchiveEntry {
  index: number;
  nameDisplay: string;
  isDir: boolean;
  size: number;
  encrypted?: boolean;
}

export interface EntriesPage {
  entries: ArchiveEntry[];
  total: number;
  offset: number;
  limit: number;
  encodingDetected: string;
  confidence: number;
  needsFix: boolean;
  encodingManual: boolean;
  fingerprint?: string;
}

export type PickerPurpose =
  | "archive"
  | "scan"
  | "compress-files"
  | "compress-folder"
  | "dest-extract"
  | "dest-compress";

export interface PickerState {
  open: boolean;
  mode: "file" | "folder";
  purpose: PickerPurpose;
  path: string;
  entries: FsEntry[];
  loading: boolean;
  error: string | null;
  selected: string[];
}

export interface PasswordPrompt {
  open: boolean;
  archiveId: string;
  message: string;
  password: string;
  save: boolean;
}

export interface AppContext {
  uid: number;
  username: string;
  isAdmin: boolean;
  accessibleFolders: string[];
  version: { app: string; os: string };
  warning?: string;
}

export interface Bootstrap {
  inbox: ArchiveItem[];
  jobs: Job[];
  vault: VaultEntry[];
  prefs: Prefs;
  context: AppContext;
  concurrency: number;
}

export interface CompressState {
  sources: string[];
  name: string;
  format: string;
  level: number;
  password: string;
  password2: string;
  savePassword: boolean;
  split: string;
  testAfter: boolean;
  dest: string;
  separate: boolean;
  solid: boolean;
  dictionary: string;
}

export interface EncodingPlanItem {
  nameRaw: string;
  to: string;
}

export interface EncodingPlan {
  jobId: string;
  target: string;
  encoding: string;
  confidence: number;
  needsFix: boolean;
  suspected: boolean;
  manual: boolean;
  allowed: boolean;
  total: number;
  skipped: number;
  items: EncodingPlanItem[];
  message?: string;
}

export interface EncodingPrompt {
  open: boolean;
  jobId: string;
  jobName: string;
  encoding: string;
  loading: boolean;
  applying: boolean;
  error: string;
  plan: EncodingPlan | null;
}

export interface AppState extends Bootstrap {
  route: Route;
  mock: boolean;
  versionMismatch: boolean;
  selectedIds: string[];
  currentId: string;
  scope: "current" | "all";
  previewOpen: boolean;
  previewEntryId: string | null;
  previewLoading: boolean;
  filesOpen: boolean;
  queueFilter: JobFilter;
  jobsCursor: string | null;
  detailJobId: string | null;
  vaultQuery: string;
  vaultCategory: string;
  vaultSource: string;
  vaultSortKey: VaultSortKey;
  vaultSortDir: "asc" | "desc";
  vaultSelected: string[];
  vaultTemplatesOpen: boolean;
  vaultCategoryPrompt: VaultCategoryPrompt;
  toast: string | null;
  apiOffline: boolean;
  submittingExtract: boolean;
  submittingCompress: boolean;
  extract: ExtractDefaults;
  compress: CompressState;
  picker: PickerState;
  passwordPrompt: PasswordPrompt;
  encodingPrompt: EncodingPrompt;
}
