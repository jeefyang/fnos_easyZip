import "./style.css";

type Route = "extract" | "compress" | "queue" | "settings";

const routes: { id: Route; label: string; hint: string }[] = [
  { id: "extract", label: "解压", hint: "批量入箱、智能解压、密码与编码" },
  { id: "compress", label: "压缩", hint: "12 种格式、分卷与加密" },
  { id: "queue", label: "队列", hint: "进度、重试与历史" },
  { id: "settings", label: "设置", hint: "密码库、并发与热更新" }
];

function currentRoute(): Route {
  const id = location.hash.replace(/^#\/?/, "");
  return (routes.find((r) => r.id === id)?.id ?? "extract") as Route;
}

function render(): void {
  const route = currentRoute();
  const app = document.querySelector<HTMLDivElement>("#app");
  if (!app) return;
  app.innerHTML = `
    <header class="topbar">
      <strong>智能解压</strong>
      <nav>
        ${routes
          .map(
            (r) =>
              `<a href="#/${r.id}" class="${r.id === route ? "active" : ""}">${r.label}</a>`
          )
          .join("")}
      </nav>
    </header>
    <main class="panel">
      <h1>${routes.find((r) => r.id === route)?.label}</h1>
      <p class="hint">${routes.find((r) => r.id === route)?.hint}</p>
      <p class="todo">前端骨架已就位，页面内容按 T11 起逐屏实现。</p>
    </main>
  `;
}

window.addEventListener("hashchange", render);
render();
