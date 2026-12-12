import type { AppState, VaultEntry } from "../types";
import { esc, fmtWhen, icon } from "../ui";

function categoryOf(entry: VaultEntry): string {
  return entry.tags[0] || "default";
}

function matchesQuery(entry: VaultEntry, query: string): boolean {
  if (!query) return true;
  const haystack = [entry.password, ...entry.tags, entry.note].join("\n").toLowerCase();
  return haystack.includes(query);
}

function matchesCategory(entry: VaultEntry, category: string): boolean {
  if (!category) return true;
  return categoryOf(entry) === category || entry.tags.includes(category);
}

function categoriesOf(s: AppState): string[] {
  return [...new Set(s.vault.flatMap((entry) => entry.tags.length ? entry.tags : ["default"]))]
    .sort((a, b) => a.localeCompare(b, "zh-CN"));
}

function categoryOptions(s: AppState, selected: string): string {
  return categoriesOf(s).map((tag) =>
    '<option value="' + esc(tag) + '"' + (selected === tag ? " selected" : "") + ">" + esc(tag) + "</option>").join("");
}

function toolbar(s: AppState): string {
  return '<section class="card vault-toolbar">' +
    '<label class="vault-search">' + icon("search") +
    '<input type="search" data-field="vault-query" aria-label="搜索密码库" value="' + esc(s.vaultQuery) + '" placeholder="搜索密码、分类或备注" autocomplete="off">' +
    "</label>" +
    '<div class="vault-tools">' +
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
    esc(value) + '">' + esc(label) + '<span>' + count + "</span></button>";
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

function entryRow(s: AppState, entry: VaultEntry): string {
  const tags = entry.tags.length
    ? entry.tags.map((tag) => '<span class="badge soft">' + esc(tag) + "</span>").join("")
    : '<span class="badge soft">default</span>';
  const meta = [entry.note, entry.lastUsedAt ? "上次使用 " + fmtWhen(entry.lastUsedAt) : "尚未使用"]
    .filter(Boolean).join(" · ");
  return '<article class="vault-row">' +
    '<div class="vault-row-head">' +
    '<code class="vault-secret plain" title="' + esc(entry.password) + '">' + esc(entry.password || "（空密码）") + "</code>" +
    '<div class="vault-row-actions">' +
    '<button class="icon-btn" data-action="vault-copy" data-id="' + esc(entry.id) + '" title="复制密码">' + icon("copy") + "</button>" +
    '<button class="icon-btn danger" data-action="vault-delete" data-id="' + esc(entry.id) + '" title="删除">' + icon("trash") + "</button>" +
    "</div></div>" +
    '<div class="vault-row-foot">' + tags +
    '<select class="select vault-cat-select" data-action="vault-category" data-id="' + esc(entry.id) + '" title="修改分类">' +
    categoryOptions(s, categoryOf(entry)) + "</select>" +
    '<span class="vault-meta">' + esc(meta) + "</span></div>" +
    "</article>";
}

export function renderVault(s: AppState): string {
  const query = s.vaultQuery.trim().toLowerCase();
  const visible = s.vault.filter((entry) => matchesCategory(entry, s.vaultCategory) && matchesQuery(entry, query));
  const filtered = Boolean(query) || Boolean(s.vaultCategory);
  let list: string;
  if (!s.vault.length) {
    list = '<div class="vault-empty">' + icon("lock") +
      "<b>密码库还是空的</b><span>解压时需要密码的包，输入一次就会记在这里。</span></div>";
  } else if (!visible.length) {
    list = '<div class="vault-empty">' + icon("search") +
      "<b>没有匹配的密码</b><span>换个关键词，或清除分类筛选。</span>" +
      '<button class="btn small ghost" data-action="vault-clear-filter">清除筛选</button></div>';
  } else {
    list = visible.map((entry) => entryRow(s, entry)).join("");
  }
  return '<div class="page">' +
    '<div class="pagehead"><div><h1>密码库</h1><p>解压与补密码时自动尝试，也可以直接复制</p></div>' +
    '<div class="pagehead-note">' + s.vault.length + " 条 · 本地加密</div></div>" +
    toolbar(s) + chips(s) + editor(s) +
    '<section class="card vault-library">' +
    '<div class="card-h"><div><b>全部密码</b> <span class="muted">' +
    (filtered ? "显示 " + visible.length + " / " + s.vault.length : s.vault.length + " 条") + "</span></div>" +
    (filtered ? '<button class="link-btn" data-action="vault-clear-filter">清除筛选</button>' : "") +
    "</div><div class=\"vault-list\">" + list + "</div></section>" +
    "</div>";
}
