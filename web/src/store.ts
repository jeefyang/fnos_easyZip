import type { AppState, ArchiveItem, Bootstrap, Route, Theme } from "./types";

export interface Store {
  get(): AppState;
  set(patch: Partial<AppState>): void;
  subscribe(listener: () => void): () => void;
}

const routes: Route[] = ["extract", "compress", "queue", "settings"];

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
    // 单传二进制热更后，前端仍是旧版本：提示但不阻止运行（ADR-0005 / SPEC §15 C12）。
    versionMismatch: !mock && import.meta.env.PROD && Boolean(__EZ_WEB_VERSION__) &&
      boot.context.version.app !== __EZ_WEB_VERSION__,
    updateStatus: null,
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
    revealedVaultIds: [],
    toast: null,
    apiOffline: false,
    submittingExtract: false,
    submittingCompress: false,
    extract: {
      destMode: "here",
      dest: boot.prefs.defaultDir,
      password: "",
      tryVault: boot.prefs.tryVault ?? true,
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
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    }
  };
}
