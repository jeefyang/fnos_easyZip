// 飞牛官方文件选择器。嵌入桌面时用 SDK 的 pickUserFile 选择并授权路径；
// 独立浏览器或 SDK 不可用时返回 null，由调用方回落到应用内目录浏览。
import { TrimApp } from "@trimjs/web-app";

const ARCHIVE_ACCEPT = [
  ".7z", ".zip", ".rar", ".tar", ".gz", ".tgz", ".bz2", ".tbz2",
  ".xz", ".txz", ".zst", ".tzst", ".lz4", ".tlz4", ".br", ".tbr", ".001", ".gpg", ".pgp", ".asc"
];

let app: TrimApp | null = null;
let initState: "host" | "standalone" | "unknown" | null = null;
let initPromise: Promise<"host" | "standalone"> | null = null;

function sdk(): TrimApp {
  if (!app) app = new TrimApp({ appName: "easyzip" });
  return app;
}

// 提前开始与宿主的握手，用户点按钮时通常已就绪。
void sdk().ready().catch(() => undefined);

async function platformState(): Promise<"host" | "standalone" | "unknown"> {
  if (initState) return initState;
  // 顶层窗口不可能是飞牛宿主 iframe；直接回落，避免开发浏览器里等握手超时。
  if (window === window.top) {
    initState = "standalone";
    return initState;
  }
  if (!initPromise) {
    initPromise = sdk().ready().then(
      (): "host" | "standalone" => (sdk().isStandaloneWeb ? "standalone" : "host"),
      (): "host" | "standalone" => "standalone"
    );
  }
  const timeout = new Promise<"unknown">((resolve) => setTimeout(() => resolve("unknown"), 3000));
  const state = await Promise.race([initPromise, timeout]);
  if (state !== "unknown") initState = state;
  return state;
}

export interface PickOptions {
  directory: boolean;
  multiple?: boolean;
  title: string;
  okText: string;
  accept?: string[];
}

// 返回 null 表示当前环境不支持官方选择器；空数组表示用户取消。
export async function pickUserPaths(options: PickOptions): Promise<string[] | null> {
  if ((await platformState()) !== "host") return null;
  try {
    const res = await sdk().pickUserFile({
      directory: options.directory,
      multiple: options.multiple ?? false,
      title: options.title,
      okText: options.okText,
      accept: options.accept
    });
    return res?.data ?? [];
  } catch {
    return null;
  }
}

export function pickArchiveFiles(): Promise<string[] | null> {
  return pickUserPaths({
    directory: false,
    multiple: true,
    title: "选择压缩包",
    okText: "加入入箱",
    accept: ARCHIVE_ACCEPT
  });
}

export function pickSourceFiles(): Promise<string[] | null> {
  return pickUserPaths({
    directory: false,
    multiple: true,
    title: "选择要压缩的文件",
    okText: "加入来源"
  });
}

export function pickFolder(title = "选择文件夹"): Promise<string[] | null> {
  return pickUserPaths({ directory: true, multiple: false, title, okText: "选择" });
}
