# ADR 0007：解压侧不传 -p，密码只经提示与 stdin 进入 7zz

## Status

已接受（2026-12-08，T2 #26 实现期实测修订）。

## Context

SPEC 与 ADR 0003 原先写的是「裸 `-p` 加 stdin 送入，密码永不进 argv」，这个口径在压缩侧成立，在解压侧是错的。T2 用 7-Zip 25.00 与 26.06 源码实测：

- `.scratch/tmp/7zsrc/7zip/UI/Console/ArchiveCommandLine.cpp:1566`：`options.PasswordEnabled = parser[kPassword].ThereIs`。裸 `-p` 让 `ThereIs` 为真，密码串为空。
- `.scratch/tmp/7zsrc/7zip/UI/Console/Main.cpp:1356/1374`：`PasswordIsDefined` 直接取自 `options.PasswordEnabled`。
- `.scratch/tmp/7zsrc/7zip/UI/Console/OpenCallbackConsole.cpp:87-92`：只有 `!PasswordIsDefined` 时才 `GetPassword_HRESULT` 读 stdin。

所以解压/列表/测试带裸 `-p` 时，7zz 认为密码已定义且为空串，既不提示也不读 stdin，直接报 `Wrong password`。实测 `7z x enc_known.zip` 不加 `-p` + stdin 写 `password` 成功；加裸 `-p` 同样 stdin 则失败；`-ppassword` 能成功但密码进 argv。

压缩侧不同：`.scratch/tmp/7zsrc/7zip/UI/Console/UpdateCallbackConsole.cpp:843-849` 与 `Main.cpp:1587` 的 `AskPassword = PasswordEnabled && Password.IsEmpty()`，裸 `-p` 正好触发提示并读 stdin。

## Decision

1. 解压、列表、测试**一律不传 `-p`**（包括裸 `-p` 与 `-p<pw>`）。有密码时由 7zz 在需要时提示，进程把密码写入 stdin。
2. 压缩保留裸 `-p`，让它触发提示并从 stdin 读密码，密码仍不进 argv。
3. unrar 同样不传 `-p`：加密包由 unrar 自己提示后读 stdin；该行为尚未用真实 unrar 验证，列入 T17 真机复核。
4. 密码只存在于内存与 stdin，任何日志、命令行、临时文件都不得出现明文。

## Consequences

- 正面：加密 zip/7z 在真实 7zz 上可用，且密码仍不进 argv。
- 正面：无密码包不会因为多传 `-p` 被当成空密码而误报。
- 负面：密码输入依赖引擎的交互提示，输出解析要容忍 `Enter password` 文案；不能靠参数保证顺序。
- 风险：unrar 对 stdin 提示的行为未验证；若某些版本不提示，需要在 T17 用真实二进制补参数或改用 `-p-` 语义并另立 ADR。

## Alternatives

- **继续裸 `-p` + stdin**：实测解压必失败，且正是 FnSmartZIP 密码不好用的根因之一（它对 list/test/extract 一律加 `-p`，见 `.scratch/refs/FnSmartZIP/app/server/lib/sevenzip.js:44-46`）。否决。
- **`-p<pw>` 直接进 argv**：密码可从进程列表读到，违背 #14㉖。否决。
- **用 7zz t 反复试密码**：成本高，已由 ADR 0003 的两级验证取代。否决。

## 证据

- 集成测试 `TestIntegrationZipEncrypted`：修复前 PASSWORD_WRONG，修复后通过。
- 集成测试 `TestIntegrationCompress7zEncrypted`：压缩侧裸 `-p` + stdin 仍可产出加密 7z。
- 集成测试 `TestIntegrationRar5HeaderEncrypted`、`TestIntegrationRar3DataEncrypted`：RAR5 头部加密与 RAR4 数据加密只用 stdin 也能列包、测试、解压，错密码归 `PASSWORD_WRONG`。
- 单元测试 `TestSevenZipExtractNeverCarriesPasswordFlag`、`TestDecompressArgsHaveNoPasswordFlag`、`TestPasswordOnlyViaStdin`。
