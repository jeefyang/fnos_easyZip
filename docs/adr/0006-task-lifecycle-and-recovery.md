# ADR 0006：任务按阶段落盘恢复、单层状态、按用户分片

## Status

已接受（2026-12-08，#10 决议，#15 收口）。

## Context

解压是一个外部进程（7zz / unrar / bsdtar）加一段应用内的收尾：临时目录、原子落位、删源。NAS 上断电、OOM、平台重启、进程崩溃都可能把它拦腰打断。底座 100zip 的做法是「重启后 running 与 queued 一律判失败」，用户重开发现队列空了、也不知道已经解到哪一步（z100-src §5）。

同时有三件互相牵制的事：

1. 落位与删源不是幂等的，重跑整套解压可能重复占用空间，甚至删掉刚解好的东西；
2. 状态名是界面与接口共用的词汇，越少越不容易错；
3. 多用户共享一个服务进程，历史与队列要按用户隔离，又不能各自为政地抢并发。

## Decision

1. **阶段落盘**：任务写 `phase`：`extracting`（引擎运行）→ `extracted`（退出 0、临时目录已成）→ `landing`（临时目录到最终路径的原子 rename）→ `landed`（最终路径已存在）→ `deleting`（可选，删源）。重启按 §8.2 的表逐阶段收敛：`extracting` 判 `INTERRUPTED` 并清临时；`extracted`/`landing` 不重解压，只重做落位；`landed`/`deleting` 记 `done` + `SOURCE_DELETE_INTERRUPTED`，不自动续删；`cancelling` 落 `cancelled`；`waiting_password` 保留队列位置、试过集合清零（#10 Q10）。
2. **只清自己的临时目录**：只删任务元数据里登记为属于该 job 的临时目录，绝不扫描未知 `.easyzip-tmp-*`，永不自动删最终输出（#10 Q10）。
3. **单层状态**：状态只有 `queued`/`running`/`waiting_password`/`cancelling`/`done`/`failed`/`cancelled`。`INTERRUPTED`、`STALLED`、`DISK_FULL`、`MISSING_VOLUME`、`PASSWORD_WRONG`、`CORRUPT` 是 `failed` 的 `error.code`；删源失败是 `done` 的 `warnings[]`；不引入 `done_with_warning`（#10 Q14）。
4. **按用户分片**：任务表放 `users/<uid>/jobs.json`（0600，原子写），调度器启动时合并到内存；每用户一条 order，queued 与 waiting_password 可拖拽，running 固定；每用户保留最近 10000 条终态，UI 50 条/页（#10 Q13）（#15 C10）。
5. **调度**：全局并发默认 2、可调 1–4，仅管理员可改；按用户轮转，waiting_password 与试库不占解压槽；槽位覆盖解压 → 落位 → 删源（#10 Q3）。
6. **重试**：手动重试复用同一 job id、放队首、重跑前复核源组；自动重试只覆盖 `EBUSY`/`EAGAIN`/`ENFILE`/`EMFILE`，延迟 2 秒、最多 1 次；损坏、缺卷、密码错、ENOSPC、ACL 拒绝、删源失败都不自动重试（#10 Q12）。
7. **热更只等 running**（已废弃，v0.6.0 移除热更新）：`queued` 与 `waiting_password` 不阻塞换进程；exec 后新进程重载任务表，queued 继续（#10 Q11）。
8. **运行中进度不落盘**：进度、速度、当前文件只在内存，重启后按阶段收敛，不恢复百分比（#10 Q9）。

## Consequences

- 正面：断电后最多重做一次落位，不重复解压、不重复占空间；用户能看到「解压完成但删源中断」而不是一个模糊的失败。
- 正面：状态与错误码分开以后，界面文案与接口语义都不再需要为组合情况造新状态。
- 负面：每次落位与删源之间都要多一次原子写，任务表写入次数增加。
- 负面：`landing` 阶段如果最终路径与临时目录都不存在，只能判中断，无法自动判断用户是否手动清理过。
- 负面：每用户 10000 条上限意味着历史不是无限；管理员视角的「全部历史」需要合并所有分片。
- 遗留：`STALLED` 的 30 分钟阈值是否随任务规模自适应，留给实施阶段按真机数据决定（SPEC §15.3）。

## Alternatives

- **一律判失败重排队列**（底座做法）：用户重开看到队列清空、临时目录残留，代价转嫁给用户。否决。
- **重跑整套解压**：已落位的内容可能被覆盖或重复占空间，删源语义也会错。否决。
- **全局单文件任务表 + 文件锁**：多用户并发写会互相阻塞，且与「按用户隔离」的审查口径不一致。否决。
- **多状态命名**（`done_with_warning`、`interrupted`）：状态数与界面分支翻倍，收益只是少一次读 `warnings` 字段。否决。
