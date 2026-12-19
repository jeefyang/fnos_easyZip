import type { JobState, Theme } from "./types";

export function esc(value: unknown): string {
  return String(value ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function fmtBytes(bytes: number | null | undefined, digits = 1): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  const rounded = unit === 0 ? String(Math.round(value)) : value.toFixed(digits);
  return rounded + " " + units[unit];
}

export function fmtSpeed(bytesPerSecond: number | null | undefined): string {
  if (!bytesPerSecond || bytesPerSecond <= 0) return "—";
  return fmtBytes(bytesPerSecond, 1) + "/s";
}

export function fmtEta(seconds: number | null | undefined): string {
  if (seconds == null || seconds < 0) return "—";
  if (seconds < 60) return seconds + " 秒";
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  if (minutes < 60) return minutes + " 分 " + rest + " 秒";
  return Math.floor(minutes / 60) + " 小时 " + (minutes % 60) + " 分";
}

export function fmtWhen(iso: string | null | undefined): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  const now = new Date();
  const sameDay = date.toDateString() === now.toDateString();
  return date.toLocaleString("zh-CN", sameDay
    ? { hour: "2-digit", minute: "2-digit" }
    : { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

export function fmtDateTime(iso: string | null | undefined): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  const pad = (n: number) => String(n).padStart(2, "0");
  return date.getFullYear() + "-" + pad(date.getMonth() + 1) + "-" + pad(date.getDate()) +
    " " + pad(date.getHours()) + ":" + pad(date.getMinutes());
}

export function formatLabel(format: string): string {
  return format.toUpperCase();
}

export function formatClass(format: string): string {
  return "fmt-" + format.replace(/[^a-z0-9]+/gi, "-").toLowerCase();
}

export function jobStateMeta(state: JobState): { label: string; cls: string } {
  switch (state) {
    case "queued": return { label: "排队中", cls: "queued" };
    case "running": return { label: "进行中", cls: "running" };
    case "waiting_password": return { label: "等待密码", cls: "waiting" };
    case "cancelling": return { label: "正在取消", cls: "cancelling" };
    case "done": return { label: "已完成", cls: "done" };
    case "failed": return { label: "失败", cls: "failed" };
    case "cancelled": return { label: "已取消", cls: "cancelled" };
  }
}

export function themeLabel(theme: Theme): string {
  return theme === "dark" ? "深色" : "浅色";
}

export function encodingLabel(value: string): string {
  switch (value) {
    case "auto": return "自动检测";
    case "gb18030": return "GB18030（简体）";
    case "big5": return "Big5（繁体）";
    case "cp932": return "CP932（日文）";
    case "cp949": return "CP949（韩文）";
    case "cp1252": return "CP1252（西欧）";
    case "cp437": return "CP437（DOS）";
    default: return value;
  }
}

export function levelLabel(level: number): string {
  if (level === 0) return "存储";
  if (level === 9) return "极限";
  return "标准";
}

export function splitLabel(split: string): string {
  if (!split || split === "0") return "不分卷";
  return split;
}

type IconName =
  | "archive" | "compress" | "queue" | "settings" | "plus" | "folder"
  | "trash" | "eye" | "eyeOff" | "chevronDown" | "check" | "x" | "play"
  | "retry" | "info" | "shield" | "clock" | "download" | "upload"
  | "refresh" | "search" | "alert" | "file" | "fileText" | "image" | "lock" | "copy";

const paths: Record<IconName, string> = {
  archive: '<path d="M4 8.2 12 4l8 4.2v8.1L12 20l-8-3.7Z"/><path d="M4 8.2 12 12l8-3.8M12 12v8"/><path d="M9.4 6.2 14 3.8"/>',
  compress: '<path d="M9 4H5v4M15 20h4v-4M5 14v4h4M19 10V6h-4"/><path d="m5 19 4-4M15 9l4-4"/>',
  queue: '<path d="M4 6h10M4 12h16M4 18h7"/><path d="M18 6h2M13 18h7"/>',
  settings: '<path d="M4 7h8M16 7h4M4 17h4M12 17h8"/><circle cx="14" cy="7" r="2"/><circle cx="8" cy="17" r="2"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  folder: '<path d="M3 7.5A1.5 1.5 0 0 1 4.5 6H10l2 2h7.5A1.5 1.5 0 0 1 21 9.5v8A1.5 1.5 0 0 1 19.5 19h-15A1.5 1.5 0 0 1 3 17.5Z"/>',
  trash: '<path d="M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13M10 11v5M14 11v5"/>',
  eye: '<path d="M2.5 12s3.5-6 9.5-6 9.5 6 9.5 6-3.5 6-9.5 6-9.5-6-9.5-6Z"/><circle cx="12" cy="12" r="2.6"/>',
  eyeOff: '<path d="m3 3 18 18M10.6 6.2A10.8 10.8 0 0 1 12 6c6 0 9.5 6 9.5 6a17 17 0 0 1-3 3.6M6.2 6.9C3.9 8.6 2.5 12 2.5 12s3.5 6 9.5 6a9.7 9.7 0 0 0 4.2-.9"/><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2"/>',
  chevronDown: '<path d="m7 9 5 5 5-5"/>',
  check: '<path d="m5 12.5 4.3 4.3L19 7"/>',
  x: '<path d="M6 6l12 12M18 6 6 18"/>',
  play: '<path d="M8 5v14l11-7Z"/>',
  retry: '<path d="M20 7v5h-5M4 17v-5h5"/><path d="M6.1 9a7 7 0 0 1 11.5-2L20 9M4 15l2.4 2A7 7 0 0 0 18 15"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/>',
  shield: '<path d="M12 3 5 6v6c0 4.5 3 7.5 7 9 4-1.5 7-4.5 7-9V6Z"/><path d="m9 12 2 2 4-4"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>',
  download: '<path d="M12 3v12M7 10l5 5 5-5M4 20h16"/>',
  upload: '<path d="M12 21V9M7 14l5-5 5 5M4 4h16"/>',
  refresh: '<path d="M20 7v5h-5M4 17v-5h5"/><path d="M6.5 9A7 7 0 0 1 18 6l2 1M4 17l2 1a7 7 0 0 0 11.5-3"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="m20 20-4-4"/>',
  alert: '<path d="M12 3 2.8 20h18.4Z"/><path d="M12 9v5M12 17h.01"/>',
  file: '<path d="M6 3h8l4 4v14H6Z"/><path d="M14 3v4h4"/>',
  fileText: '<path d="M6 3h8l4 4v14H6Z"/><path d="M14 3v4h4M9 12h6M9 16h6"/>',
  image: '<rect x="3" y="4" width="18" height="16" rx="2"/><circle cx="9" cy="10" r="1.6"/><path d="m4 18 5-5 4 4 3-3 4 4"/>',
  lock: '<rect x="5" y="10" width="14" height="10" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M15 9V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h3"/>'
};

export function icon(name: IconName, cls = ""): string {
  return '<svg class="ic ' + cls + '" viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">' + paths[name] + "</svg>";
}

export interface SwitchOptions {
  field?: string;
  action?: string;
  id?: string;
  checked: boolean;
  mixed?: boolean;
  disabled?: boolean;
  title?: string;
}

export function switchEl(opts: SwitchOptions): string {
  const attrs: string[] = [];
  if (opts.field) attrs.push('data-field="' + esc(opts.field) + '"');
  if (opts.action) attrs.push('data-action="' + esc(opts.action) + '"');
  if (opts.id) attrs.push('data-id="' + esc(opts.id) + '"');
  const title = opts.title ? ' title="' + esc(opts.title) + '"' : "";
  return '<label class="switch' + (opts.mixed ? " mixed" : "") + (opts.disabled ? " disabled" : "") + '"' + title + ">" +
    '<input type="checkbox" ' + attrs.join(" ") + (opts.checked ? " checked" : "") + (opts.disabled ? " disabled" : "") + ">" +
    '<span class="knob"></span></label>';
}

export function emptyHint(text: string): string {
  return '<div class="empty-hint">' + icon("info") + "<span>" + esc(text) + "</span></div>";
}

export function formatOptions(): string {
  return ["7z", "zip", "tar", "gz", "bz2", "xz", "tar.zst", "tar.lz4", "tar.br", "zst", "lz4", "br"]
    .map((format) => '<option value="' + format + '">' + formatLabel(format) + "</option>")
    .join("");
}
