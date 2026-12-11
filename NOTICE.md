# NOTICE

本项目以 **100zip v0.5.20**（https://github.com/Alicace/100zip ，MIT）为代码底座。
基线文件位于探路工作区 `.scratch/refs/100zip`（不入库），本仓库只保留改编后的代码。

## 导入范围

- `server/go.mod`、`server/go.sum`、`server/LICENSE`（MIT 原文）
- `server/cmd/*`：fnOS 生命周期脚本（已把应用名、二进制名、socket 与 PID 路径改为 easyzip）
- `server/config/privilege`、`server/config/resource`（运行身份与 fnOS API 申请）
- `server/manifest`（已改为 easyzip / 智能解压 / 0.1.0）
- `server/internal/apperr`、`internal/paths`、`internal/disk`、`internal/codepage` 及其测试
- `server/ICON.PNG`、`ICON_256.PNG`（占位图标，发布前重绘）

## 未导入（按 #37 决定删除）

- 旧前端 `app/www` 与 `app/ui`
- 旧引擎 `internal/engine`、旧任务层 `internal/jobs`、旧密码库 `internal/vault`
- 旧 HTTP 处理器 `internal/httpapi/httpapi.go`（改为最小骨架）
- 打包脚本 `scripts/*`、图标工具 `tools/*`、`vendor.lock.json`、`version.json`、旧 README/CHANGELOG

## 修改说明

- Go 模块路径 `github.com/100zip/100zip` → `easyzip`。
- 服务入口只保留监听、静态前端与 healthz；业务路由从 T3 起按 SPEC §9.2 重建。
- 旧实现中的密码重跑整套解压、每候选密码重跑、vault 无鉴权读明文等问题不再复用（见 ADR 0001、SPEC §15）。

## 测试夹具

- `server/internal/engine/testdata` 中的 `rar5.rar`、`comp.rar` 来自 libarchive 测试集（BSD-2-Clause）。
- `rar3-old.*`、`rar3-vols.part*.rar`、`rar3-comment-psw.rar`、`rar5-hpsw.rar` 来自 markokr/rarfile 测试文件（ISC）。

## 第三方依赖

- `golang.org/x/crypto`（BSD-3-Clause）：GPG（OpenPGP）口令解密使用其 `openpgp` 包。
- `golang.org/x/text`（BSD-3-Clause）：文件名编码处理。
- `github.com/klauspost/compress`、`github.com/andybalholm/brotli`、`github.com/pierrec/lz4`：纯 Go 压缩流。

## 许可证边界

100zip v0.5.23 起改为 Proprietary，禁止修改、逆向与派生。本项目只使用 v0.5.20（MIT）的代码；
功能对齐最新发布版时只参照行为与信息架构，不复制其代码、CSS、图标或文案。
