import type { AppState, Route } from "../types";
import { esc, icon } from "../ui";
import { renderExtract } from "./extract";
import { renderCompress } from "./compress";
import { renderEncodingPrompt, renderPasswordPrompt, renderPicker, renderVaultCategoryPrompt, renderVaultTemplates } from "./modals";
import { renderQueue } from "./queue";
import { renderSettings } from "./settings";
import { renderVault } from "./vault";

const tabs: { route: Route; label: string; icon: "archive" | "compress" | "queue" | "lock" | "settings" }[] = [
  { route: "extract", label: "解压", icon: "archive" },
  { route: "compress", label: "压缩", icon: "compress" },
  { route: "queue", label: "队列", icon: "queue" },
  { route: "vault", label: "密码", icon: "lock" },
  { route: "settings", label: "设置", icon: "settings" }
];

function renderView(s: AppState): string {
  switch (s.route) {
    case "extract": return renderExtract(s);
    case "compress": return renderCompress(s);
    case "queue": return renderQueue(s);
    case "vault": return renderVault(s);
    case "settings": return renderSettings(s);
  }
}

function tabbar(s: AppState): string {
  const activeJobs = s.jobs.filter((job) =>
    ["queued", "running", "waiting_password", "cancelling"].includes(job.state)).length;
  return '<nav class="tabbar" aria-label="主导航">' + tabs.map((tab) => {
    const active = s.route === tab.route;
    const badge = tab.route === "queue" && activeJobs > 0
      ? '<span class="tab-badge">' + activeJobs + "</span>" : "";
    return '<button class="tab' + (active ? " on" : "") + '" data-action="nav" data-route="' + tab.route + '"' +
      (active ? ' aria-current="page"' : "") + ">" +
      '<span class="tab-ic">' + icon(tab.icon) + badge + "</span>" +
      "<span>" + tab.label + "</span></button>";
  }).join("") + "</nav>";
}

function appbar(s: AppState): string {
  return '<header class="appbar">' +
    '<div class="applogo"><img src="./easyzip.svg" alt="" aria-hidden="true"></div>' +
    '<div class="apptitle"><b>智能解压</b><small>easyzip · v' + esc(s.context.version.app) + "</small></div>" +
    '<span class="grow"></span>' +
    (import.meta.env.DEV || s.mock
      ? '<button class="mode-chip ' + (s.mock ? "mock" : "live") + '" data-action="toggle-mock" title="切换 Mock / 真实 API">' +
        '<span class="mode-dot"></span>' + (s.mock ? "Mock" : "Live") + "</button>"
      : "") +
    (s.apiOffline ? '<span class="mode-chip offline" title="已连续多次无法连接服务">连接中断</span>' : "") +
    '<button class="version-chip' + (s.versionMismatch ? " mismatch" : "") + '"' +
    (s.versionMismatch ? ' data-action="reload-app" title="前后端版本不一致，点击重新加载前端"' : "") + ">v" +
    esc(s.context.version.app) + (s.versionMismatch ? " · 版本不一致，点击刷新" : "") + "</button>" +
    "</header>";
}

export function renderApp(s: AppState): string {
  const toast = s.toast ? '<div class="toast" role="status">' + esc(s.toast) + "</div>" : "";
  return '<div class="app">' + appbar(s) +
    '<main class="main">' + renderView(s) + "</main>" +
    tabbar(s) + toast + renderPicker(s) + renderPasswordPrompt(s) + renderEncodingPrompt(s) +
    renderVaultCategoryPrompt(s) + renderVaultTemplates(s) +
    "</div>";
}
