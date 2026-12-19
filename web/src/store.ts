import type { AppState, ArchiveItem, Bootstrap, Route, Theme } from "./types";

export interface Store {
  get(): AppState;
  set(patch: Partial<AppState>): void;
  // 只更新状态不触发整页重绘，供局部 DOM 同步（如密码库勾选）使用。
  setSilent(patch: Partial<AppState>): void;
  subscribe(listener: () => void): () => void;
}

const routes: Route[] = ["extract", "compress", "queue", "vault", "settings"];

export function routeFromHash(): Route {
  const raw = window.location.hash.replace(/^#\/?/, "").split("?")[0] || "extract";
  return routes.includes(raw as Route) ? (raw as Route) : "extract";
}

export function currentArchive(state: AppState): ArchiveItem | undefined {
  return state.inbox.find((archive) => archive.id === state.currentId)
    ?? state.inbox.find((archive) => state.selectedIds.includes(archive.id))
    ?? state.inbox[0];
}

function storedTheme(fallback: Theme): Theme {
  try {
    const value = window.localStorage.getItem("easyzip.theme");
    return value === "dark" || value === "light" ? value : fallback;
  } catch {
    return fallback;
  }
}

export function makeInitialState(boot: Bootstrap, mock: boolean): AppState {
  const selectedIds = boot.inbox.map((archive) => archive.id);
  const current = boot.inbox[0];
  const theme = storedTheme(boot.prefs.theme);
  return {
    ...boot,
    prefs: { ...boot.prefs, theme },
    route: routeFromHash(),
    mock,
    // 安装包前后端版本不一致时提示，并允许点击重新加载前端。
    versionMismatch: !mock && import.meta.env.PROD && Boolean(__EZ_WEB_VERSION__) &&
      boot.context.version.app !== __EZ_WEB_VERSION__,
    selectedIds,
    currentId: current?.id ?? "",
    scope: "all",
    previewOpen: false,
    previewEntryId: null,
    previewLoading: false,
    filesOpen: false,
    queueFilter: "all",
    jobsCursor: null,
    detailJobId: null,
    vaultQuery: "",
    vaultCategories: [],
    vaultSource: "",
    vaultSortKey: "createdAt",
    vaultSortDir: "desc",
    vaultSelected: [],
    vaultTemplatesOpen: false,
    vaultCategoryPrompt: { open: false, ids: [], imported: 0, fileName: "", category: "" },
    toast: null,
    apiOffline: false,
    submittingExtract: false,
    submittingCompress: false,
    extract: {
      destMode: "here",
      dest: boot.prefs.defaultDir,
      password: "",
      tryVault: boot.prefs.tryVault ?? true,
      tryVaultCategories: boot.prefs.tryVaultCategories || [],
      savePassword: true
    },
    compress: {
      sources: mock ? ["/vol1/照片/2026 旅行", "/vol1/文档/行程.txt"] : [],
      name: mock ? "旅行照片" : "",
      format: "7z",
      level: 5,
      password: "",
      password2: "",
      savePassword: true,
      split: "0",
      testAfter: false,
      dest: boot.prefs.defaultDir,
      separate: false,
      solid: true,
      dictionary: ""
    },
    picker: {
      open: false,
      mode: "file",
      purpose: "archive",
      path: "",
      entries: [],
      loading: false,
      error: null,
      selected: []
    },
    passwordPrompt: {
      open: false,
      archiveId: "",
      message: "",
      password: "",
      save: false
    },
    encodingPrompt: {
      open: false,
      jobId: "",
      jobName: "",
      encoding: "",
      loading: false,
      applying: false,
      error: "",
      plan: null
    }
  };
}

export function createStore(initial: AppState): Store {
  let state = initial;
  const listeners = new Set<() => void>();
  return {
    get() {
      return state;
    },
    set(patch: Partial<AppState>) {
      state = { ...state, ...patch };
      listeners.forEach((listener) => listener());
    },
    setSilent(patch: Partial<AppState>) {
      state = { ...state, ...patch };
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    }
  };
}
