import { readFileSync } from "node:fs";
import { defineConfig } from "vite";

// 打包脚本通过 EASYZIP_WEB_VERSION 注入与后端一致的版本；本地构建回落到 package.json。
const pkg = JSON.parse(readFileSync(new URL("./package.json", import.meta.url), "utf-8"));
const webVersion = process.env.EASYZIP_WEB_VERSION || pkg.version;

// 开发时把 /api 转发到本地 Go 服务（默认 127.0.0.1:8737）。
// base './' 让产物可以挂在 fnOS 网关的任意子路径下。
export default defineConfig({
  base: "./",
  define: {
    __EZ_WEB_VERSION__: JSON.stringify(webVersion)
  },
  server: {
    port: 5173,
    proxy: {
      "/api": "http://127.0.0.1:8737",
      "/healthz": "http://127.0.0.1:8737"
    }
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2022"
  }
});
