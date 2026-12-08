import { defineConfig } from "vite";

// 开发时把 /api 转发到本地 Go 服务（默认 127.0.0.1:8737）。
export default defineConfig({
  server: {
    port: 5173,
    proxy: {
      "/api": "http://127.0.0.1:8737",
      "/healthz": "http://127.0.0.1:8737"
    }
  }
});
