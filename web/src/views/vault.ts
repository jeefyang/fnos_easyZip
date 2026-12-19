import type { AppState, VaultEntry, VaultSortKey } from "../types";
import { esc, fmtDateTime, icon } from "../ui";

export function categoryOf(entry: VaultEntry): string {
  return entry.tags[0] || "default";
}

export function sourceLabel(source: string): string {
  return source === "import" ? "导入" : "手动";
}

function matchesQuery(entry: VaultEntry, query: string): boolean {
  if (!query) return true;
  const haystack = [
    entry.name,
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

function matchesCategory(entry: VaultEntry, category: string): boolean {
  if (!category) return true;
  return entry.tags.includes(category) || (entry.tags.length === 0 && category === "default");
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
    case "name":
      return entry.name || "";
    case "password":
      return entry.password || "";
    case "note":
      return entry.note || "";
  }
}

export function entriesOfCategory(s: AppState, category: string): VaultEntry[] {
  const query = s.vaultQuery.trim().toLowerCase();
  return s.vault.filter((entry) =>
    matchesCategory(entry, category) && matchesSource(entry, s.vaultSource) && matchesQuery(entry, query));
}

export function filteredVault(s: AppState): VaultEntry[] {
  const query = s.vaultQuery.trim().toLowerCase();
  const visible = s.vault.filter((entry) =>
    matchesCategory(entry, s.vaultCategory) &&
    matchesSource(entry, s.vaultSource) &&
    matchesQuery(entry, query));
  const dir = s.vaultSortDir === "asc" ? 1 : -1;
  return [...visible].sort((a, b) => {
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
}

export function categoriesOf(s: AppState): string[] {
  return [...new Set(s.vault.flatMap((entry) => entry.tags.length ? entry.tags : ["default"]))]
    .sort((a, b) => a.localeCompare(b, "zh-CN"));
}

function categoryOptions(s: AppState, selected: string): string {
  const tags = categoriesOf(s);
  if (selected && !tags.includes(selected)) tags.push(selected);
  return tags.map((tag) =>
    '<option value="' + esc(tag) + '"' + (selected === tag ? " selected" : "") + ">" + esc(tag) + "</option>").join("");
}

function toolbar(s: AppState): string {
  return '<section class="card vault-toolbar">' +
    '<label class="vault-search">' + icon("search") +
    '<input type="search" data-field="vault-query" aria-label="搜索密码库" value="' + esc(s.vaultQuery) + '" placeholder="搜索密码、分类、备注、时间或来源" autocomplete="off">' +
    "</label>" +
    '<div class="vault-tools">' +
    '<button class="btn small ghost" data-action="vault-templates-open">' + icon("fileText") + "导入模板</button>" +
    '<label class="btn small ghost" for="vault-import">' + icon("upload") + "导入</label>" +
    '<input id="vault-import" type="file" accept=".json,.csv,.txt" hidden>' +
    '<button class="btn small ghost" data-action="vault-export">' + icon("download") + "导出</button>" +
    "</div></section>";
}

function chips(s: AppState): string {
  const counts = new Map<string, number>();
  for (const entry of s.vault) {
    for (const tag of new Set(entry.tags.length ? entry.tags : ["default"])) {
      counts.set(tag, (counts.get(tag) || 0) + 1);
    }
  }
  const tags = [...counts.entries()].sort(([a], [b]) => a.localeCompare(b, "zh-CN"));
  const chip = (value: string, label: string, count: number) =>
    '<button class="vault-chip' + (s.vaultCategory === value ? " on" : "") + '" data-action="vault-filter" data-category="' +
    esc(value) + '" aria-pressed="' + (s.vaultCategory === value ? "true" : "false") + '">' + esc(label) +
    '<span>' + count + "</span></button>";
  return '<div class="vault-chips">' +
    chip("", "全部", s.vault.length) +
    tags.map(([tag, count]) => chip(tag, tag, count)).join("") +
    "</div>";
}

function editor(s: AppState): string {
  const categories = categoriesOf(s);
  const categoryList = '<datalist id="vault-categories">' + categories.map((tag) => '<option value="' + esc(tag) + '">').join("") + "</datalist>";
  return '<section class="card vault-editor">' +
    '<div class="card-h"><div><b>新增密码</b> <span class="muted">同一个密码只保存一次</span></div></div>' +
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
  const active = s.vaultSortKey === key;
  const dir = s.vaultSortDir === "asc" ? "ascending" : "descending";
  const mark = active ? (s.vaultSortDir === "asc" ? "▲" : "▼") : "↕";
  return '<th scope="col" aria-sort="' + (active ? dir : "none") + '"' + (cls ? ' class="' + cls + '"' : "") + ">" +
    '<button type="button" class="vault-sort' + (active ? " on" : "") + '" data-action="vault-sort" data-key="' + key + '" data-id="' + key + '" title="按' + esc(label) + '排序">' +
    esc(label) + '<span class="sort-mark" aria-hidden="true">' + mark + "</span></button></th>";
}

function rowHtml(s: AppState, entry: VaultEntry, checked: boolean): string {
  const category = categoryOf(entry);
  const extraTags = entry.tags.length > 1
    ? '<div class="vault-tags-extra">' + entry.tags.slice(1).map((tag) => '<span class="badge soft">' + esc(tag) + "</span>").join("") + "</div>"
    : "";
  const useCount = entry.useCount || 0;
  const usedCell = entry.lastUsedAt
    ? '<time datetime="' + esc(entry.lastUsedAt) + '" title="' + esc(entry.lastUsedAt) + '">' + fmtDateTime(entry.lastUsedAt) + "</time>"
    : '<span class="vault-unused">尚未使用</span>';
  return '<tr' + (checked ? ' class="selected"' : "") + ">" +
    '<td class="vault-col-check"><input type="checkbox" data-action="vault-select-row" data-id="' + esc(entry.id) + '"' +
    (checked ? " checked" : "") + ' aria-label="选择密码 ' + esc(entry.name || entry.password) + '"></td>' +
    '<td class="vault-col-name" data-label="名称">' + esc(entry.name || "—") + "</td>" +
    '<td class="vault-col-password" data-label="密码"><code class="vault-secret plain" title="' + esc(entry.password) + '">' +
    esc(entry.password || "（空密码）") + "</code></td>" +
    '<td class="vault-col-category" data-label="分类">' +
    '<select class="select vault-cat-select" data-action="vault-category" data-id="' + esc(entry.id) + '" aria-label="修改分类" title="修改分类">' +
    categoryOptions(s, category) + "</select>" + extraTags + "</td>" +
    '<td class="vault-col-note" data-label="备注">' + (entry.note ? esc(entry.note) : '<span class="vault-blank">—</span>') + "</td>" +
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

function bulkBar(s: AppState, visible: VaultEntry[], selectedCount: number, allSelected: boolean): string {
  const count = visible.length;
  const label = s.vaultCategory ? "全选「" + s.vaultCategory + "」" : "全选当前筛选";
  const selectAll = count > 0 && !allSelected
    ? '<button class="btn small ghost" data-action="vault-select-visible">' +
      icon("check") + esc(label) + "（" + count + "）</button>"
    : "";
  const counts = new Map<string, number>();
  for (const entry of s.vault) {
    for (const tag of new Set(entry.tags.length ? entry.tags : ["default"])) {
      counts.set(tag, (counts.get(tag) || 0) + 1);
    }
  }
  const tags = [...counts.entries()].sort(([a], [b]) => a.localeCompare(b, "zh-CN"));
  const categorySelect = '<select class="select vault-batch-select" data-action="vault-select-category" aria-label="按分类全选">' +
    '<option value="">按分类全选…</option>' +
    tags.map(([tag, total]) => '<option value="' + esc(tag) + '">' + esc(tag) + "（" + total + "）</option>").join("") +
    "</select>";
  const categoryMove = selectedCount > 0
    ? '<select class="select vault-batch-select" data-action="vault-batch-category" aria-label="批量修改分类">' +
      '<option value="">移到分类…</option>' +
      tags.map(([tag]) => '<option value="' + esc(tag) + '">' + esc(tag) + "</option>").join("") +
      "</select>"
    : "";
  const actions = selectedCount > 0
    ? '<button class="link-btn" data-action="vault-clear-selection">取消选择</button>' +
      '<button class="btn small danger-ghost" data-action="vault-batch-delete">' + icon("trash") + "批量删除（" + selectedCount + "）</button>"
    : "";
  return '<div class="vault-bulkbar">' +
    '<span class="vault-sel-count">' + (selectedCount > 0
      ? "已选 <b>" + selectedCount + "</b> 条"
      : "共 <b>" + visible.length + "</b> 条") + "</span>" +
    categorySelect + categoryMove +
    '<span class="grow"></span>' + selectAll + actions + "</div>";
}

function table(s: AppState, visible: VaultEntry[], selected: Set<string>): string {
  const visibleSelected = visible.filter((entry) => selected.has(entry.id)).length;
  const allVisibleSelected = visible.length > 0 && visibleSelected === visible.length;
  const headCheck = '<input type="checkbox" data-action="vault-select-all" aria-label="全选当前列表"' +
    (allVisibleSelected ? " checked" : "") +
    (visibleSelected > 0 && !allVisibleSelected ? ' data-indeterminate="1"' : "") + ">";
  const rows = visible.map((entry) => rowHtml(s, entry, selected.has(entry.id))).join("");
  return '<div class="vault-table-wrap">' +
    '<table class="vault-table" aria-label="密码库条目">' +
    "<thead><tr>" +
    '<th scope="col" class="vault-col-check">' + headCheck + "</th>" +
    sortHeader(s, "name", "名称", "vault-col-name") +
    sortHeader(s, "password", "密码", "vault-col-password") +
    sortHeader(s, "category", "分类", "vault-col-category") +
    sortHeader(s, "note", "备注", "vault-col-note") +
    sortHeader(s, "source", "来源", "vault-col-source") +
    sortHeader(s, "useCount", "使用次数", "vault-col-num") +
    sortHeader(s, "lastUsedAt", "上次使用", "vault-col-time") +
    sortHeader(s, "createdAt", "创建时间", "vault-col-time") +
    sortHeader(s, "updatedAt", "更新时间", "vault-col-time") +
    '<th scope="col" class="vault-col-actions">操作</th>' +
    "</tr></thead><tbody>" + rows + "</tbody></table></div>" +
    '<div class="vault-scroll-hint muted tiny">左右滑动查看全部列</div>';
}

export function renderVault(s: AppState): string {
  const visible = filteredVault(s);
  const selected = new Set(s.vaultSelected.filter((id) => s.vault.some((entry) => entry.id === id)));
  const filtered = Boolean(s.vaultQuery.trim()) || Boolean(s.vaultCategory) || Boolean(s.vaultSource);
  let body: string;
  if (!s.vault.length) {
    body = '<div class="vault-empty">' + icon("lock") +
      "<b>密码库还是空的</b><span>解压时需要密码的包，输入一次就会记在这里。</span></div>";
  } else if (!visible.length) {
    body = '<div class="vault-empty">' + icon("search") +
      "<b>没有匹配的密码</b><span>换个关键词，或清除分类与来源筛选。</span>" +
      '<button class="btn small ghost" data-action="vault-clear-filter">清除筛选</button></div>';
  } else {
    body = bulkBar(s, visible, selected.size, visible.every((entry) => selected.has(entry.id))) +
      table(s, visible, selected);
  }
  const sourceOptions = [
    ["", "全部来源"],
    ["manual", "手动添加"],
    ["import", "导入"]
  ].map(([value, label]) =>
    '<option value="' + value + '"' + (s.vaultSource === value ? " selected" : "") + ">" + label + "</option>").join("");
  return '<div class="page">' +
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
