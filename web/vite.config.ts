import { defineConfig } from "vite";

// 开发时把 /api 转发到本地 Go 服务（默认 127.0.0.1:8737）。
// base './' 让产物可以挂在 fnOS 网关的任意子路径下。
export default defineConfig({
  base: "./",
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
