# 远端飞牛：改代码 → 看到效果 的最短链路

> 票 #11。证据来源：fnOS 官方/社区开发资料快照（developer.fnnas.com，FNOSP/fnos-developer-skill 2026-12-06 版）、100zip v0.5.20 源码与 v0.5.29 包内 `cmd/main` 对照、社区帖子关于 SSH 双开关。源码基线是 v0.5.20；v0.5.29 只用于对照生命周期脚本的差异。标「待真机确认」的条目没有在真机上跑过。

> 2026-12-08 复核：修正 v0.5.20 `--addr` 误判、fnpack 产物名、上传/日志路径与生命周期脚本版本混用；`manual-install` 标记待确认。

> **2026-12-08 方向变更（维护者裁决）**：远程隧道 / 远程控制测试**不做了**。测试便利性改由应用内热更新解决（票 #17：设置页上传新二进制或前端包，原地 `exec`，不重装 fpk）。本笔记的隧道与本地夹具章节保留作备查，不再作为开发流程的一部分。

## 0. 路径模型（先记住这一张）

安装后（`appname=easyzip`）：

```
/var/apps/easyzip            # TRIM_APPDEST 的父目录
├── cmd/main                 # start|stop|status（v0.5.20；v0.5.29 另有 restart）
├── config/privilege         # run-as=package, 用户 easyzip
├── target -> /vol{n}/@appcenter/easyzip   # 程序与前端
│   ├── bin/easyzip
│   ├── www/                 # 前端（可热改，见 §4C）
│   └── app.sock             # 统一网关连这个 socket
├── var    -> /vol{n}/@appdata/easyzip     # 数据、日志、密码库
└── etc    -> /vol{n}/@appconf/easyzip
```

网关入口：`/app/easyzip`（`ui/config` 里 `gatewayPrefix`+`gatewaySocket`）。**生产模式**只造一个 unix socket 给网关，不监听 TCP；开发模式可显式用 `--addr` 监听 loopback（见 §4B）。

## 1. 打开 SSH（两道开关，缺一登录即断）

1. 系统设置 → SSH → 打开（默认 22 端口）。
2. 系统设置 → 用户管理 → 你的管理员账号 → 更多 → **启用 SSH**。
   fnOS 1.1.19 起第二道是独立开关；只开第一道会出现「连上立刻断开」。
3. 登录与提权：

```bash
ssh <管理员账号>@<NAS-IP>
sudo -i          # 待真机确认：是否免密
```

## 2. 摸清设备上有什么

```bash
command -v appcenter-cli fnpack trim-cli 7z curl
appcenter-cli --help
```

已知存在的子命令（官方文档）：`install-fpk`、`install-fpk --env config.env`、`install-local`、`default-volume`、`list`、`start`、`stop`。
**待真机确认**：`install-local` 是否要求设备上另装 `fnpack`；`appcenter-cli` 是否必须 root 运行。

## 3. 装包 / 起停 / 卸包

本地打包（Windows 或 WSL 都能跑）：

```bash
fnpack build --nosign                 # 本地调试包；上架必须换成证书签名
# 产物是当前目录的 easyzip.fpk（fnpack 默认按 appname 命名，不带版本号）
```

上传并安装：

```bash
scp easyzip.fpk <管理员账号>@<NAS-IP>:/tmp/
ssh <管理员账号>@<NAS-IP> 'sudo appcenter-cli install-fpk /tmp/easyzip.fpk'
```

应用中心「手动安装」入口被关掉时：`sudo appcenter-cli manual-install enable`（**待真机确认**：该子命令未在官方文档出现，先 `appcenter-cli --help` 看是否存在）。

起停（`manifest` 里 `ctl_stop=true`，所以应用中心也显示启动/停止/状态按钮）：

```bash
sudo appcenter-cli list
sudo appcenter-cli stop easyzip
sudo appcenter-cli start easyzip
```

卸载：应用中心 → 卸载，两档（保留数据 / 清缓存）。

## 4. 三条循环，按快慢排

### A. 换二进制（秒级，不重装）

```bash
scp easyzip <管理员账号>@<NAS-IP>:/tmp/easyzip-new
ssh <管理员账号>@<NAS-IP> 'sudo install -m 755 /tmp/easyzip-new /var/apps/easyzip/target/bin/easyzip && sudo appcenter-cli stop easyzip && sudo appcenter-cli start easyzip && sudo /var/apps/easyzip/cmd/main status; echo status=$?'
```

为什么必须 stop/start：替换后旧进程仍持有旧 inode，不重启就是「文件换了、跑的还是旧的」。v0.5.29 的 `cmd/main` 会在 status/start 时比对 `/proc/PID/exe` inode 并清理 stale 进程；v0.5.20 的 `cmd/main` 只做 PID 存活检查，没有这层保护。

### B. 完全脱离平台（最快，不碰生产）

```bash
scp easyzip admin@<NAS-IP>:/tmp/
scp -r app/ui    admin@<NAS-IP>:/tmp/easyzip-dev/www/
ssh <管理员账号>@<NAS-IP> 'cd /tmp && ./easyzip --addr 127.0.0.1:8737 --data /tmp/easyzip-dev/data --www /tmp/easyzip-dev/www'
```

本机：

```bash
ssh -L 8080:127.0.0.1:8737 admin@<NAS-IP>
# 浏览器打开 http://127.0.0.1:8080
```

两个前提：

- `--addr` 是 v0.5.20 已有的开发参数（只允许 127.0.0.1/localhost/::1）；`--dev-user` 是本 fork 要新增的便利参数，规格里定下来。
- 这条链路没有网关，所以要自己伪造身份头：`--dev-user 1000` 等价于注入 `X-Trim-Userid: 1000`（该参数尚未实现；先用 `curl -H 'X-Trim-Userid: 1000'` 验证，浏览器需扩展或本地反代注入）。**只在 loopback 监听时生效**，非 loopback 一律拒绝启动。

### C. 只改前端（秒级，连重启都不用）

前端从 `target/www` 磁盘读（不内嵌）：

```bash
scp -r app/ui/* admin@<NAS-IP>:/tmp/ui-new/
ssh admin@<NAS-IP> 'sudo cp -r /tmp/ui-new/. /var/apps/easyzip/target/www/'
```

浏览器硬刷新即可。若最终包把前端内嵌进二进制（100zip v0.5.29 的生产构建已内嵌加密 bundle），这条失效，只能走 A。

## 5. 日志与状态（出问题先看这四行）

```bash
sudo tail -F /var/apps/easyzip/var/logs/app.log       # 应用日志（经 var 符号链接，等价于 $TRIM_PKGVAR/logs/app.log）
sudo tail -F /tmp/easyzip-lifecycle.log               # cmd/main 的 diag：每次 start/stop 的时间、参数、失败尾巴
sudo /var/apps/easyzip/cmd/main status; echo $?       # 0 运行 / 3 未运行
curl -s --unix-socket /var/apps/easyzip/target/app.sock http://localhost/healthz
```

页面打得开但 502：先看 socket 在不在、网关有没有权连（socket 属主是 `easyzip`）。安装向导阶段的错误写在 `TRIM_TEMP_LOGFILE`，应用中心会展示。

### 想调开放 API，开发实例需要 Token

平台启动应用时注入 `TRIM_API_TOKEN`、`TRIM_DATA_ACCESSIBLE_PATHS` 等环境变量；手动起的实例没有。从已安装实例里借一份：

```bash
sudo tr '\0' '\n' < /proc/$(pgrep -f '/var/apps/easyzip/target/bin/easyzip' | head -1)/environ | grep -E '^TRIM_(API_TOKEN|DATA_ACCESSIBLE_PATHS)='
```

拿到后 `export` 给开发实例即可。**Token 不外传、不落盘、不进日志。**

## 6. 最短验收：一次装完跑什么

```bash
sudo appcenter-cli stop easyzip && sudo appcenter-cli start easyzip
pgrep -a easyzip
ls -l /var/apps/easyzip/target/app.sock
curl -s --unix-socket /var/apps/easyzip/target/app.sock http://localhost/healthz
```

再打开桌面卡片（`/app/easyzip`），点一次「选文件夹入队」，日志里应出现入队记录。

## 7. 待真机确认（每条一条命令）

| # | 问题 | 一条命令 |
|---|---|---|
| 1 | sudo 是否免密 | `sudo -n true; echo $?` |
| 2 | appcenter-cli 实际路径与子命令 | `sudo appcenter-cli --help` |
| 3 | install-local 是否需设备侧 fnpack | `fnpack --version` 有/无 |
| 4 | 重启后 `/app/easyzip` 入口是否还在 | 重启应用后浏览器开一次 |
| 5 | 应用日志是否被平台另行收集 | `ls /var/apps/easyzip/var/logs/` 与 `/var/log/trim*` |

这五条归 #16 真机验证时一并跑完；#16 评论已逐条列出（2026-12-08 复核补录）。

## 8. 「它到底在不在跑」——四层，别混成一层

同一个问题，四个不同答案。只查一层就会误判（最常见：status 说在跑，其实跑的是旧二进制；或者进程在，socket 没应答）。

| 层 | 问题 | 怎么判 | 误判长什么样 |
|---|---|---|---|
| 1 平台 | 应用中心认为它在跑吗 | `cmd/main status; echo $?`（0 跑 / 3 停）+ `appcenter-cli list` | 上次崩溃后 pid 文件残留 → 说在跑，实际没有 |
| 2 进程 | 真有进程，且是**当前这版**二进制吗 | `pgrep -af bin/easyzip` + 比对 `/proc/PID/exe` 与磁盘二进制 inode（v0.5.20 的 `cmd/main` 不做这个检查，得手动比） | 换了包没 stop/start → 文件新、进程旧 |
| 3 服务 | 它愿意接活吗 | socket 在 + `curl --unix-socket .../healthz` + `/api/jobs` 有正常 JSON | 进程活着但启动崩在监听前 |
| 4 页面 | 浏览器画出来了吗 | **不隧道看不到**：把平台 Web 端口 `ssh -L` 到本机（§9），用浏览器或 Playwright | 白屏、JS 报错、网关 502 只在第 4 层 |

一条命令跑完前三层（临时粘进 NAS，不落盘）：

```bash
APP=easyzip; D=/var/apps/$APP/target; V=/var/apps/$APP/var; BIN=$D/bin/$APP
echo "== 1 平台 =="; sudo /var/apps/$APP/cmd/main status; echo " status_exit=$?"
echo "== 2 进程 =="; disk=$(sudo stat -Lc '%d:%i' "$BIN"); echo " disk_inode=$disk"
for p in $(pgrep -f "$BIN"); do echo " pid=$p exe_inode=$(sudo stat -Lc '%d:%i' /proc/$p/exe) age=$(ps -o etime= -p $p)"; done
echo "== 3 服务 =="; sudo ss -xlp | grep -F app.sock; sudo curl -sS -m 3 --unix-socket $D/app.sock http://localhost/healthz; echo " <- healthz"
echo "== 4 日志 =="; sudo tail -n 20 "$V/logs/app.log"
```

读法：`status_exit=0` 但第二节没有 pid → pid 文件是假的；有 pid 但 `exe_inode ≠ disk_inode` → 换包没重启；两者都对但 healthz 空 → 起来就崩，直接看日志尾巴。

开发实例（§4B 手动起的那个）会同时出现在 `pgrep` 里，用命令行里有没有 `--addr 127.0.0.1` 区分，别把它当成平台实例。

第 4 层的补法见 §9：把平台 Web 端口隧道出来，页面就进本机浏览器了。

## 9. 把「看到界面」也接回来：把平台 Web 隧道到本机

§8 说第 4 层 SSH 看不到——那是指**不隧道**的情况。隧道一下就能看：

```bash
# NAS 上先确认平台 Web 监听在哪、监听哪个地址
sudo ss -ltnp | grep -E ':(80|443|5666)\b'
# 本机：<addr> 填上一步看到的地址；127.0.0.1 不通就填 LAN IP
ssh -L 8080:<addr>:80 <管理员账号>@<NAS-IP>
# 浏览器开 http://127.0.0.1:8080 → 登录 → /app/easyzip
```

这样网关页面、iframe、授权弹窗、白屏全进本机浏览器，Playwright 也能直接驱动截图、抓 console。第 4 层解决了，而且不需要你坐在 NAS 前。

两个待真机确认：① 平台 Web 的实际端口与监听地址；② 网关是否校验 `Host`/`Origin`——隧道后 Host 变成 `127.0.0.1:8080`，若被拒，curl 用 `--resolve`、浏览器改本地 hosts，把原域名指到 127.0.0.1。强制 https 时改用 `-L 8443:<addr>:443` 并接受证书告警。

## 10. 本地夹具：把「必须上 NAS」的面积压到最小

远程链路不该是唯一验证手段。第一性原理：**能在本地跑的，就别上 NAS 跑。**

- 同一个二进制本地跑（WSL2 或 Docker，linux/amd64），用假网关代替平台：unix socket + 伪造 `X-Trim-*` 头（即 §4B 计划中的 `--dev-user`）。
- 夹具放 `testdata/`：普通 zip、单根 7z、多根 rar、带密码的 zip/rar/7z、分卷 `.001/.z01/.part1`、GBK/BIG5/SJIS 文件名、空包、损坏包、`tar.gz`/`tar.zst`。
- 本地就能覆盖：智能解压落点与单根判定、编码探测与改名、密码遍历顺序与终止、分卷并组、删源、队列并发与重试。
- 只能上 NAS 的：网关 iframe 与入口、授权快照与 `checkUserACL`、多用户隔离、真实 IO/CPU 性能。
- 结论：远程链路是最后一道闸，不是唯一验证手段；日常开发在本地，NAS 做集成验收。

