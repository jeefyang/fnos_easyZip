export type Route = "extract" | "compress" | "queue" | "settings";
export type Theme = "light" | "dark";
export type Encoding = "auto" | "gb18030" | "big5" | "cp932" | "cp949" | "cp1252" | "cp437";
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

export interface FileNode {
  id: string;
  name: string;
  kind: "dir" | "file";
  size?: number;
  children?: FileNode[];
  preview?: {
    kind: "text" | "image" | "binary";
    text?: string;
  };
}

export interface ArchiveOptions {
  smartExtract: boolean;
  deleteSource: boolean;
  encoding: Encoding;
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
}

export interface ExtractDefaults {
  destMode: DestMode;
  dest: string;
  password: string;
  tryVault: boolean;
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
  deleted: string[];
  createdAt: string;
  startedAt?: string | null;
  endedAt?: string | null;
  log: string[];
}

export interface VaultEntry {
  id: string;
  name: string;
  password: string;
  tags: string[];
  note: string;
  createdAt: string;
  lastUsedAt?: string | null;
  source: string;
}

export interface Prefs {
  theme: Theme;
  maxConcurrent: number;
  defaultDest: string;
  smartExtract: boolean;
  fixEncoding: boolean;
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
}

export interface CompressState {
  sources: string[];
  name: string;
  format: string;
  level: number;
  password: string;
  password2: string;
  split: string;
  testAfter: boolean;
  dest: string;
  separate: boolean;
  solid: boolean;
  dictionary: string;
}

export interface AppState extends Bootstrap {
  route: Route;
  mock: boolean;
  selectedIds: string[];
  currentId: string;
  scope: "current" | "all";
  previewOpen: boolean;
  previewEntryId: string | null;
  fileSelection: string[];
  queueFilter: JobFilter;
  detailJobId: string | null;
  revealedVaultIds: string[];
  toast: string | null;
  extract: ExtractDefaults;
  compress: CompressState;
}
