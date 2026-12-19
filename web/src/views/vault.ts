import type { AppState, VaultEntry, VaultSortKey } from "../types";
import { esc, fmtDateTime, icon } from "../ui";

export const VAULT_ROW_HEIGHT = 56;
const VAULT_DEFAULT_VIEWPORT = 600;
const VAULT_OVERSCAN = 5;

let vaultScrollTop = 0;
let vaultViewportHeight = VAULT_DEFAULT_VIEWPORT;
let vaultResetPending = false;

export function setVaultScrollViewport(top: number, height: number): void {
  vaultScrollTop = Math.max(0, top);
  if (height > 0) vaultViewportHeight = height;
}

export function resetVaultScroll(): void {
  vaultScrollTop = 0;
  vaultResetPending = true;
}

export function consumeVaultScrollReset(): boolean {
  const pending = vaultResetPending;
  vaultResetPending = false;
  return pending;
}

export function categoryOf(entry: VaultEntry): string {
  return entry.tags[0] || "default";
}

function entryCategories(entry: VaultEntry): string[] {
  return entry.tags.length ? entry.tags : ["default"];
}

export function sourceLabel(source: string): string {
  return source === "import" ? "导入" : "手动";
}

function matchesQuery(entry: VaultEntry, query: string): boolean {
  if (!query) return true;
  const haystack = [
    entry.password,
    ...entry.tags,
    entry.note,
    sourceLabel(entry.source),
    String(entry.useCount || 0),
    entry.lastUsedAt || "",
    entry.createdAt,
    entry.updatedAt || ""
  ].join("\n").toLowerCase();
  return haystack.includes(query);
}

function matchesCategories(entry: VaultEntry, categories: string[]): boolean {
  if (!categories.length) return true;
  const own = entryCategories(entry);
  return own.some((tag) => categories.includes(tag));
}

function matchesSource(entry: VaultEntry, source: string): boolean {
  if (!source) return true;
  return entry.source === source;
}

function sortValue(entry: VaultEntry, key: VaultSortKey): string | number {
  switch (key) {
    case "useCount":
      return entry.useCount || 0;
    case "lastUsedAt":
      return entry.lastUsedAt ? Date.parse(entry.lastUsedAt) || 0 : 0;
    case "createdAt":
      return Date.parse(entry.createdAt) || 0;
    case "updatedAt":
      return Date.parse(entry.updatedAt || entry.createdAt) || 0;
    case "category":
      return categoryOf(entry);
    case "source":
      return sourceLabel(entry.source);
    case "password":
      return entry.password || "";
    case "note":
      return entry.note || "";
  }
}

let filteredCache: {
  vault: VaultEntry[];
  query: string;
  categories: string[];
  source: string;
  sortKey: VaultSortKey;
  sortDir: "asc" | "desc";
  result: VaultEntry[];
} | null = null;

export function filteredVault(s: AppState): VaultEntry[] {
  const query = s.vaultQuery.trim().toLowerCase();
  const cache = filteredCache;
  if (cache && cache.vault === s.vault && cache.query === query && cache.source === s.vaultSource &&
    cache.sortKey === s.vaultSortKey && cache.sortDir === s.vaultSortDir &&
    cache.categories.length === s.vaultCategories.length &&
    cache.categories.every((tag, index) => tag === s.vaultCategories[index])) {
    return cache.result;
  }
  const visible = s.vault.filter((entry) =>
    matchesCategories(entry, s.vaultCategories) &&
    matchesSource(entry, s.vaultSource) &&
    matchesQuery(entry, query));
  const dir = s.vaultSortDir === "asc" ? 1 : -1;
  visible.sort((a, b) => {
    const av = sortValue(a, s.vaultSortKey);
    const bv = sortValue(b, s.vaultSortKey);
    let diff = 0;
    if (typeof av === "number" && typeof bv === "number") {
      diff = av - bv;
    } else {
      diff = String(av).localeCompare(String(bv), "zh-CN", { numeric: true });
    }
    if (diff === 0) diff = (Date.parse(a.createdAt) || 0) - (Date.parse(b.createdAt) || 0);
    if (diff === 0) diff = a.id.localeCompare(b.id);
    return diff * dir;
  });
  filteredCache = {
    vault: s.vault,
    query,
    categories: [...s.vaultCategories],
    source: s.vaultSource,
    sortKey: s.vaultSortKey,
    sortDir: s.vaultSortDir,
    result: visible
  };
  return visible;
}

export function categoriesOf(s: AppState): string[] {
  return [...new Set(s.vault.flatMap((entry) => entryCategories(entry)))]
    .sort((a, b) => a.localeCompare(b, "zh-CN"));
}

function toolbar(s: AppState): string {
  return '<section class="card vault-toolbar">' +
    '<label class="vault-search">' + icon("search") +
    '<input type="search" data-field="vault-query" aria-label="搜索密码库" value="' + esc(s.vaultQuery) + '" placeholder="搜索密码、分类、备注、时间或来源" autocomplete="off">' +
    "</label>" +
    '<div class="vault-tools">' +
    '<button class="btn small ghost" data-action="vault-templates-open">' + icon("fileText") + "导入模板</button>" +
    '<button class="btn small ghost" data-action="vault-import-open">' + icon("upload") + "导入</button>" +
    '<button class="btn small ghost" data-action="vault-export">' + icon("download") + "导出</button>" +
    "</div></section>";
}

function chips(s: AppState): string {
  const counts = new Map<string, number>();
  for (const entry of s.vault) {
    for (const tag of new Set(entryCategories(entry))) {
      counts.set(tag, (counts.get(tag) || 0) + 1);
    }
  }
  const tags = [...counts.entries()].sort(([a], [b]) => a.localeCompare(b, "zh-CN"));
  const active = (value: string) => value ? s.vaultCategories.includes(value) : s.vaultCategories.length === 0;
  const chip = (value: string, label: string, count: number) => {
    const on = active(value);
    return '<button class="vault-chip' + (on ? " on" : "") + '" data-action="vault-filter" data-category="' +
      esc(value) + '" aria-pressed="' + (on ? "true" : "false") + '">' + esc(label) +
      '<span>' + count + "</span></button>";
  };
  const hint = s.vaultCategories.length > 1
    ? '<span class="vault-chip-hint muted tiny">已选 ' + s.vaultCategories.length + " 个分类</span>"
    : "";
  return '<div class="vault-chips">' +
    chip("", "全部", s.vault.length) +
    tags.map(([tag, count]) => chip(tag, tag, count)).join("") +
    hint + "</div>";
}

function editor(s: AppState): string {
  const categories = categoriesOf(s);
  const categoryList = '<datalist id="vault-categories">' + categories.map((tag) => '<option value="' + esc(tag) + '">').join("") + "</datalist>";
  return '<section class="card vault-editor">' +
    '<div class="card-h"><div><b>新增密码</b> <span class="muted">同一分类里同一个密码只保存一次</span></div></div>' +
    '<form class="vault-form" data-form="vault-add">' +
    '<label class="vault-field wide"><span>密码</span>' +
    '<input type="text" name="password" placeholder="直接输入或粘贴解压密码" autocomplete="off" spellcheck="false"></label>' +
    '<label class="vault-field"><span>分类（可选，默认 default）</span>' +
    '<input type="text" name="category" list="vault-categories" placeholder="如 常用、工作" autocomplete="off"></label>' +
    '<label class="vault-field"><span>备注（可选）</span>' +
    '<input type="text" name="note" placeholder="用在哪、给谁的" autocomplete="off"></label>' +
    categoryList +
    '<button class="btn" type="submit">' + icon("plus") + "加入密码库</button>" +
    "</form></section>";
}

function sortHeader(s: AppState, key: VaultSortKey, label: string, cls = ""): string {
  const activeKey = s.vaultSortKey === key;
  const dir = s.vaultSortDir === "asc" ? "ascending" : "descending";
  const mark = activeKey ? (s.vaultSortDir === "asc" ? "▲" : "▼") : "↕";
  return '<th scope="col" aria-sort="' + (activeKey ? dir : "none") + '"' + (cls ? ' class="' + cls + '"' : "") + ">" +
    '<button type="button" class="vault-sort' + (activeKey ? " on" : "") + '" data-action="vault-sort" data-key="' + key + '" data-id="' + key + '" title="按' + esc(label) + '排序">' +
    esc(label) + '<span class="sort-mark" aria-hidden="true">' + mark + "</span></button></th>";
}

function rowHtml(entry: VaultEntry, checked: boolean, categoryOptions: string): string {
  const extraTags = entry.tags.length > 1
    ? '<span class="vault-tags-extra" title="' + esc(entry.tags.slice(1).join("、")) + '">+' + (entry.tags.length - 1) + "</span>"
    : "";
  const useCount = entry.useCount || 0;
  const usedCell = entry.lastUsedAt
    ? '<time datetime="' + esc(entry.lastUsedAt) + '" title="' + esc(entry.lastUsedAt) + '">' + fmtDateTime(entry.lastUsedAt) + "</time>"
    : '<span class="vault-unused">尚未使用</span>';
  return '<tr class="vault-row' + (checked ? " selected" : "") + '" data-row-id="' + esc(entry.id) + '">' +
    '<td class="vault-col-check"><input type="checkbox" data-action="vault-select-row" data-id="' + esc(entry.id) + '"' +
    (checked ? " checked" : "") + ' aria-label="选择密码 ' + esc(entry.password) + '"></td>' +
    '<td class="vault-col-password" data-label="密码"><code class="vault-secret plain" title="' + esc(entry.password) + '">' +
    esc(entry.password || "（空密码）") + "</code></td>" +
    '<td class="vault-col-category" data-label="分类">' +
    '<select class="select vault-cat-select" data-action="vault-category" data-id="' + esc(entry.id) + '" aria-label="修改分类" title="修改分类">' +
    categoryOptions + "</select>" + extraTags + "</td>" +
    '<td class="vault-col-note" data-label="备注">' + (entry.note
      ? '<span class="vault-note" title="' + esc(entry.note) + '">' + esc(entry.note) + "</span>"
      : '<span class="vault-blank">—</span>') + "</td>" +
    '<td class="vault-col-source" data-label="来源"><span class="badge soft vault-source ' + esc(entry.source === "import" ? "import" : "manual") + '">' +
    esc(sourceLabel(entry.source)) + "</span></td>" +
    '<td class="vault-col-num" data-label="使用次数">' + (useCount > 0
      ? '<b class="vault-count">' + useCount + "</b>"
      : '<span class="vault-blank">0</span>') + "</td>" +
    '<td class="vault-col-time" data-label="上次使用">' + usedCell + "</td>" +
    '<td class="vault-col-time" data-label="创建时间"><time datetime="' + esc(entry.createdAt) + '" title="' + esc(entry.createdAt) + '">' +
    fmtDateTime(entry.createdAt) + "</time></td>" +
    '<td class="vault-col-time" data-label="更新时间"><time datetime="' + esc(entry.updatedAt || entry.createdAt) + '" title="' +
    esc(entry.updatedAt || entry.createdAt) + '">' + fmtDateTime(entry.updatedAt || entry.createdAt) + "</time></td>" +
    '<td class="vault-col-actions"><div class="vault-row-actions">' +
    '<button class="icon-btn" data-action="vault-copy" data-id="' + esc(entry.id) + '" title="复制密码" aria-label="复制密码">' + icon("copy") + "</button>" +
    '<button class="icon-btn danger" data-action="vault-delete" data-id="' + esc(entry.id) + '" title="删除" aria-label="删除">' + icon("trash") + "</button>" +
    "</div></td></tr>";
}

function windowRange(total: number, scrollTop: number, viewportHeight: number): { start: number; end: number } {
  if (total <= 0) return { start: 0, end: 0 };
  const contentHeight = total * VAULT_ROW_HEIGHT;
  const maxScroll = Math.max(0, contentHeight - viewportHeight);
  const clamped = Math.min(Math.max(0, scrollTop), maxScroll);
  const first = Math.floor(clamped / VAULT_ROW_HEIGHT);
  const count = Math.ceil(viewportHeight / VAULT_ROW_HEIGHT);
  const start = Math.max(0, first - VAULT_OVERSCAN);
  const end = Math.min(total, first + count + VAULT_OVERSCAN + 1);
  return { start, end };
}

function spacerRow(height: number): string {
  return '<tr class="vault-spacer" aria-hidden="true"><td colspan="10" style="height:' + height + 'px"></td></tr>';
}

function bodyHtml(s: AppState, visible: VaultEntry[], selected: Set<string>, start: number, end: number): string {
  const tags = categoriesOf(s);
  const optionCache = new Map<string, string>();
  const optionsFor = (category: string): string => {
    let html = optionCache.get(category);
    if (html === undefined) {
      const list = category && !tags.includes(category) ? [...tags, category] : tags;
      html = list.map((tag) =>
        '<option value="' + esc(tag) + '"' + (tag === category ? " selected" : "") + ">" + esc(tag) + "</option>").join("");
      optionCache.set(category, html);
    }
    return html;
  };
  const topPad = start * VAULT_ROW_HEIGHT;
  const bottomPad = Math.max(0, visible.length - end) * VAULT_ROW_HEIGHT;
  let html = topPad > 0 ? spacerRow(topPad) : "";
  for (let i = start; i < end; i++) {
    const entry = visible[i];
    html += rowHtml(entry, selected.has(entry.id), optionsFor(categoryOf(entry)));
  }
  if (bottomPad > 0) html += spacerRow(bottomPad);
  return html;
}

export function syncVaultTable(wrap: HTMLElement, s: AppState): void {
  if (s.route !== "vault") return;
  const visible = filteredVault(s);
  const selected = new Set(s.vaultSelected);
  const range = windowRange(visible.length, vaultScrollTop, vaultViewportHeight);
  const sameRange = Number(wrap.dataset.start || "-1") === range.start && Number(wrap.dataset.end || "-1") === range.end;
  if (sameRange && !vaultResetPending) {
    return;
  }
  vaultResetPending = false;
  const tbody = wrap.querySelector("tbody");
  if (!tbody) return;
  tbody.innerHTML = bodyHtml(s, visible, selected, range.start, range.end);
  wrap.dataset.start = String(range.start);
  wrap.dataset.end = String(range.end);
}

export function renderVaultBulkBar(s: AppState): string {
  const visible = filteredVault(s);
  const existing = new Set(s.vault.map((entry) => entry.id));
  let selectedCount = 0;
  for (const id of s.vaultSelected) {
    if (existing.has(id)) selectedCount += 1;
  }
  return '<div class="vault-bulkbar">' + bulkBarInner(s, visible, selectedCount) + "</div>";
}

function bulkBar(s: AppState, visible: VaultEntry[], selectedCount: number): string {
  return '<div class="vault-bulkbar">' + bulkBarInner(s, visible, selectedCount) + "</div>";
}

function bulkBarInner(s: AppState, visible: VaultEntry[], selectedCount: number): string {
  const count = visible.length;
  const allSelected = count > 0 && selectedCount === count;
  const selectAll = count > 0 && !allSelected
    ? '<button class="btn small ghost" data-action="vault-select-visible">' +
      icon("check") + "全选当前筛选（" + count + "）</button>"
    : "";
  const tags = categoriesOf(s);
  const categoryMove = selectedCount > 0
    ? '<select class="select vault-batch-select" data-action="vault-batch-category" aria-label="批量修改分类">' +
      '<option value="">移到分类…</option>' +
      tags.map((tag) => '<option value="' + esc(tag) + '">' + esc(tag) + "</option>").join("") +
      "</select>"
    : "";
  const actions = selectedCount > 0
    ? '<button class="link-btn" data-action="vault-clear-selection">取消选择</button>' +
      '<button class="btn small danger-ghost" data-action="vault-batch-delete">' + icon("trash") + "批量删除（" + selectedCount + "）</button>"
    : "";
  return '<span class="vault-sel-count">' + (selectedCount > 0
      ? "已选 <b>" + selectedCount + "</b> 条"
      : "共 <b>" + visible.length + "</b> 条") + "</span>" +
    categoryMove +
    '<span class="grow"></span>' + selectAll + actions;
}

function table(s: AppState, visible: VaultEntry[], selected: Set<string>): string {
  let visibleSelected = 0;
  for (const entry of visible) {
    if (selected.has(entry.id)) visibleSelected += 1;
  }
  const allVisibleSelected = visible.length > 0 && visibleSelected === visible.length;
  const headCheck = '<input type="checkbox" data-action="vault-select-all" aria-label="全选当前列表"' +
    (allVisibleSelected ? " checked" : "") +
    (visibleSelected > 0 && !allVisibleSelected ? ' data-indeterminate="1"' : "") + ">";
  const range = windowRange(visible.length, vaultScrollTop, vaultViewportHeight);
  return '<div class="vault-table-wrap" data-vault-table data-start="' + range.start + '" data-end="' + range.end + '">' +
    '<table class="vault-table" aria-label="密码库条目">' +
    "<thead><tr>" +
    '<th scope="col" class="vault-col-check">' + headCheck + "</th>" +
    sortHeader(s, "password", "密码", "vault-col-password") +
    sortHeader(s, "category", "分类", "vault-col-category") +
    sortHeader(s, "note", "备注", "vault-col-note") +
    sortHeader(s, "source", "来源", "vault-col-source") +
    sortHeader(s, "useCount", "使用次数", "vault-col-num") +
    sortHeader(s, "lastUsedAt", "上次使用", "vault-col-time") +
    sortHeader(s, "createdAt", "创建时间", "vault-col-time") +
    sortHeader(s, "updatedAt", "更新时间", "vault-col-time") +
    '<th scope="col" class="vault-col-actions">操作</th>' +
    "</tr></thead><tbody>" + bodyHtml(s, visible, selected, range.start, range.end) + "</tbody></table></div>" +
    '<div class="vault-scroll-hint muted tiny">左右滑动查看全部列</div>';
}

export function renderVault(s: AppState): string {
  const visible = filteredVault(s);
  const existing = new Set(s.vault.map((entry) => entry.id));
  const selected = new Set(s.vaultSelected.filter((id) => existing.has(id)));
  const filtered = Boolean(s.vaultQuery.trim()) || s.vaultCategories.length > 0 || Boolean(s.vaultSource);
  let body: string;
  if (!s.vault.length) {
    body = '<div class="vault-empty">' + icon("lock") +
      "<b>密码库还是空的</b><span>解压时需要密码的包，输入一次就会记在这里。</span></div>";
  } else if (!visible.length) {
    body = '<div class="vault-empty">' + icon("search") +
      "<b>没有匹配的密码</b><span>换个关键词，或清除分类与来源筛选。</span>" +
      '<button class="btn small ghost" data-action="vault-clear-filter">清除筛选</button></div>';
  } else {
    body = bulkBar(s, visible, selected.size) + table(s, visible, selected);
  }
  const sourceOptions = [
    ["", "全部来源"],
    ["manual", "手动添加"],
    ["import", "导入"]
  ].map(([value, label]) =>
    '<option value="' + value + '"' + (s.vaultSource === value ? " selected" : "") + ">" + label + "</option>").join("");
  return '<div class="page vault-page">' +
    '<div class="pagehead"><div><h1>密码库</h1><p>解压与补密码时自动尝试，也可以直接复制</p></div>' +
    '<div class="pagehead-note">' + s.vault.length + " 条 · 本地加密</div></div>" +
    toolbar(s) + chips(s) + editor(s) +
    '<section class="card vault-library">' +
    '<div class="card-h"><div><b>全部密码</b> <span class="muted">' +
    (filtered ? "显示 " + visible.length + " / " + s.vault.length : s.vault.length + " 条") + "</span></div>" +
    '<div class="vault-filters">' +
    '<label class="vault-cat-filter">来源 <select class="select" data-field="vault-source" aria-label="按来源筛选">' + sourceOptions + "</select></label>" +
    (filtered ? '<button class="link-btn" data-action="vault-clear-filter">清除筛选</button>' : "") +
    "</div></div>" + body + "</section></div>";
}
