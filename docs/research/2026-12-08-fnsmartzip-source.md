# FnSmartZIP — implementation facts (source reading)

Date: 2026-12-08. Reference tree: `.scratch/refs/FnSmartZIP/` (fnOS fpk app, `manifest` version 1.2.0).
All paths below are relative to that tree; line numbers are from this snapshot.
Method: every file under `app/server`, `app/www`, `scripts`, `cmd`, `config`, plus `manifest`, `package.json` and both changelogs was read in full (8,916 source lines). The vendored `7zzs` binaries were not executed: no test suite is present in the tree, so claims that depend on 7-Zip internals are marked **unclear**.

## 0. Verdict

- There is no daemon, no HTTP listener and no port. fnOS runs two CGI scripts per request; the JSON API is one fresh `node` process per call (`app/ui/api.cgi:1-31`, `app/server/api.js:115-160`).
- One external engine only: bundled `7zzs` (7-Zip 26.02, per `scripts/update-7zip.ps1:2-21`). No unrar, bsdtar, unar or p7zip anywhere in `app/server` (grep, 0 hits).
- Extraction is asynchronous: the API creates an on-disk job and spawns a detached worker process (`app/server/lib/services.js:198-211`); the browser polls `status` every 250 ms (`app/www/js/main.js:1481`).
- Volume handling is delegated to 7-Zip. The app classifies and displays parts, warns about numeric gaps, but always hands 7-Zip only the first volume path (`app/server/lib/archive.js:50-140`, `app/server/lib/services.js:341-347`).
- There is no smart single-root extraction, no post-extract source deletion and no server-side password store. Passwords live in `localStorage` and are passed to 7-Zip on stdin.

## 1. Runtime and architecture

### 1.1 fpk package layout

| Path | Role |
|---|---|
| `manifest:1-14` | appname FnSmartZIP, version 1.2.0, platform x86, source thirdparty, `desktop_uidir=ui`, `desktop_applaunchname=FnSmartZIP.Application`, `install_dep_apps=nodejs_v22`, `micro_app=true` |
| `config/privilege:1-7` | run-as package, username and groupname `fn_smart_zip` — so the CGI node process and the worker run as that user, which is why ACL problems surface as `SOURCE_FILE_DENIED` |
| `config/resource:1-5` | `api-scope=["trim.file.userAccess"]` — the only fnOS API permission requested |
| `app/ui/config:1-35` | one iframe entry, title 智能解压, url `/cgi/ThirdParty/FnSmartZIP/index.cgi`, protocol http, `allUsers=false`, `noDisplay=true`, fileTypes 001, 7z, zip, rar, gz, tgz, tar, zst, iso and 15 more |
| `app/ui/index.cgi:1-112` | bash static file server for `app/www` (see 1.2) |
| `app/ui/api.cgi:1-31` | bash launcher that execs `node app/server/api.js` |
| `app/server/**` | all business logic, no framework, CommonJS |
| `app/vendor/7zip/linux-x64/7zzs`, `linux-arm64/7zzs` | engine binaries, one arch per fpk |
| `app/www/**` | vanilla HTML/CSS/JS UI, Inter 4.1 variable font, no build step |
| `cmd/*` | fnOS lifecycle hooks |
| `scripts/build-fpk.js`, `scripts/audit-fpk.js` | packaging and static audit |

### 1.2 Process model (no server)

```
fnOS web gateway
  |-- GET .../index.cgi/<asset>   -> index.cgi (bash) -> cat app/www/<asset>
  |-- GET/POST .../api.cgi?api=X  -> api.cgi (bash)   -> node app/server/api.js  (one process, one request)
                                                          |-> services.info/preview/directories
                                                          |     -> 7zzs l -slt   (spawnSync, blocking)
                                                          |-> services.extract
                                                                -> write job json + selection.txt + password.txt
                                                                -> spawn detached: node api.js --worker <jobId>
                                                                      -> 7zzs l (validate) then 7zzs x -bsp1
                                                                      -> update job json (progress, phase, log)
```

- No `http.createServer` and no `listen(` call exists in the whole tree (grep over `*.js`, 0 hits). The only HTTP surface is the two CGI scripts. Concurrency equals concurrent gateway requests; there is no job queue and no worker pool.
- `cmd/main:1-23`: `start` runs `cmd/sync_authorized_paths` then exits 0; `stop` and `status` exit 0 unconditionally. No process is kept alive between requests, so `status` is a no-op rather than a liveness probe.
- `cmd/sync_authorized_paths:3-31`: needs `TRIM_PKGVAR`; picks `/var/apps/nodejs_v22/target/bin/node`, else `command -v node`; runs `${TRIM_APPDEST:-/var/apps/FnSmartZIP/target}/server/sync-authorized-paths.js`, appends output to `${TRIM_PKGVAR}/logs/authorization-sync.log`, then `chown fn_smart_zip:fn_smart_zip` and `chmod 600` on `authorized-paths.json`. Called from `cmd/config_callback`, `install_callback`, `upgrade_callback` and `main start`.
- `app/server/sync-authorized-paths.js:10-27` calls `writeAuthorizationSnapshot($TRIM_PKGVAR/authorized-paths.json, env)`; the snapshot is the app-side copy of the fnOS share allow-list.
- `app/ui/index.cgi:33-56`: takes the substring of `REQUEST_URI` after `index.cgi`, strips the query, defaults to `/index.html`; `TARGET_FILE="${BASE_PATH}${REL_PATH}"` where `BASE_PATH` is `${SCRIPT_DIR%/ui}/www` with a `/var/apps/FnSmartZIP/target/www` fallback (18-20).
- Traversal defense is a substring test: any `..` in the relative path returns `Status: 400` (58-64). URL-encoded traversal is not decoded here; whether the fnOS gateway decodes before invoking is **unclear** (not testable from the tree).
- MIME map: html/htm, css, js, jpg/jpeg, png, gif, svg, woff2, txt/log, else `application/octet-stream` (74-105). Every response carries `Cache-Control: no-cache` (109); there is no ETag or Last-Modified.
- `app/ui/api.cgi:1-31`: exports `PATH=/var/apps/nodejs_v22/target/bin:$PATH`, resolves `${SCRIPT_DIR%/ui}/server/api.js` with a `/var/apps/FnSmartZIP/target/server/api.js` fallback, then `exec node "$API_SCRIPT"`. If node or the script is missing it prints a JSON `{success:false,code:500,msg}` body.

### 1.3 Request and response shapes

Every API call arrives as CGI: `QUERY_STRING` carries GET params, stdin carries a JSON body, and the response is CGI headers plus one JSON document (`app/server/api.js:15-23`).

| api | transport | inputs | returns | main error codes |
|---|---|---|---|---|
| `info` | GET | `path` | inspectArchive: filePath, fileName, selectedFilePath, selectedFileName, directory, outputStem, selection, partCount, parts[], missingParts[], warnings[], tool | SOURCE_NOT_FOUND, SOURCE_PARENT_DENIED, SOURCE_FILE_DENIED, SOURCE_NOT_FILE, SOURCE_REALPATH_FAILED, UNSUPPORTED |
| `preview` | POST | `path`, `password`, `codePage` | entries[], summary{fileCount,directoryCount,totalSize,encrypted}, format, type, parts[], passwordRequired, passwordVerified, passwordVerificationDeferred | MISSING_VOLUME, PASSWORD_REQUIRED, PASSWORD, PREVIEW_LIMIT, PREVIEW_INTERRUPTED, ENGINE, **当前文件类型不支持** (`archive-service.js:35`) |
| `directories` | GET | `archivePath`, `path` (empty = roots) | roots[], defaultPath, path, capabilities, children[{name,path,type,canBrowse,canSelect}] | DIRECTORY_NOT_AUTHORIZED, DIRECTORY_NOT_BROWSABLE (`paths.js:93-118`) |
| `create-directory` | POST | `archivePath`, `parentPath`, `name` | created directory node | DIRECTORY_EXISTS (`paths.js:321`), invalid name |
| `extract` | POST | `path`, `password`, `codePage`, `destinationRoot`, `selectedPaths` | job record | MISSING_VOLUME, SOURCE_*, PASSWORD_*, PREVIEW_LIMIT |
| `status` | GET | `jobId` | job record (status, phase, progress, currentFile, error, outputDir, partCount, log tail) | 任务不存在或已过期 (`services.js:493`) |
| `cancel` | POST | `jobId` | job record | 任务不存在或已过期 |
| `diagnostics` | GET | `path`, `requestId` | report {generatedAt, version 1.2.0, source, engine, runtimeRoot, authorizedRoots, logTail} | — |

Envelope (`app/server/api.js:107-112`, `172-183`): success is `{success:true, code:200, data, requestId}`; failure is `{success:false, code:404|500, error:{code,message,path}, msg, requestId}`. `requestId` is 16 hex chars from `randomBytes(8)` (`api.js:117`) and is also the correlation key for the JSONL log (`api.js:131-156`).

**CGI status-line quirk**: `sendJson` prints a `Status:` header only when the status argument is not 200 (`api.js:15-18`), and `runCli` passes 404 only for `NOT_FOUND`, else 200 (`api.js:183`). Therefore every real server error (including PASSWORD, MISSING_VOLUME, permission) is an HTTP 200 whose JSON body carries code 500. This is intentional CGI heritage, not a bug in the UI, and the front end reads `body.code`.

Request bookkeeping: `querystring.parse(process.env.QUERY_STRING)` (`api.js:121`), body read from stdin as UTF-8 (`25-32`), JSON parse errors become 请求 JSON 格式无效 (`34-43`), api name resolution order `query.api || query._api || body.api` (`45-47`). Every request first calls `services.store.cleanupExpired()` (`125`), so the 24 h job sweep piggybacks on traffic. Failures log code, message, errno, syscall, path, exitCode, signal and the last 8,192 bytes of 7-Zip output (`140-156`).

Worker CLI is the same file: `argv[2] === "--worker"` runs `runWorker(argv[3])` with `FNSMARTZIP_RUNTIME_ROOT` (`api.js:162-170`).

### 1.4 Where state lives

`defaultRuntimeRoot` = `TRIM_PKGTMP`, else `TRIM_PKGVAR`, else `os.tmpdir()`/FnSmartZIP, created 0700 (`services.js:55-70`). Under it: `jobs/` (job json plus per-job data dir), `fnsmartzip.log` plus rotated copies, and transient `nested-*` dirs.

## 2. Extraction engine

### 2.1 Tool discovery

`findSevenZip` (`app/server/lib/engine.js:26-56`) tries, in order:

| Order | Source | Detail |
|---|---|---|
| 1 | env | `FNSMARTZIP_SEVENZIP_PATH`, must exist, be a file and be executable |
| 2 | bundled | `<app>/vendor/7zip/{linux-arm64 or linux-x64}/7zzs`, then `7zz`; arch picked by `process.arch` (`engine.js:32-40`) |
| 3 | system | `sh -c command -v` over `7zzs`, `7zz`, `7z`, `7za`, `7zr` (`engine.js:14`, `42-53`) |
| 4 | none | `requireTool` throws 未找到内置或系统 7-Zip 解压引擎 (`services.js:75`) |

Environment for every 7-Zip process forces `LC_ALL=C` and `LANG=C` (`engine.js:151-158`) so the English log regexes in the classifier keep working on Chinese systems.

### 2.2 Exact command lines

Options are assembled in `app/server/lib/sevenzip.js:28-87`; order matters for readability only.

| Operation | argv (after the 7zzs path) |
|---|---|
| list | `l -slt` + `-sccUTF-8` when page is auto or utf8 + `-t<type>` when a type is known + `-mcp=<n>` only when format is zip and the page is explicit + bare `-p` when a password is supplied + `<firstVolume>` (`sevenzip.js:49-55`, `28-32`, `34-47`) |
| extract | `x -y -aou -mmt=on -bsp1 -bb1` + `-sccUTF-8` (auto/utf8) + `-t<type>` + `-mcp` (zip only) + `-p` + `-scsUTF-8 -spd -i@<selection.txt>` when a selection exists + `-o<outputDir>` + `<firstVolume>` (`sevenzip.js:65-87`) |
| test (defined, unused) | `t -mmt=on -bsp1` + same options (`sevenzip.js:57-63`); no caller exists — `buildTestArgs` appears only in the module export at `sevenzip.js:93` |
| streaming validator | `node app/server/lib/listing-validator.js <7zzs path> <cwd> <list argv...>` with `FNSMARTZIP_LISTING_ENCODING` in env, password on stdin, 8 MiB cap (`engine.js:234-263`) |

Flag meaning: `-y` assume yes, `-aou` auto-rename on collision (never overwrite), `-mmt=on` multithread, `-bsp1` progress to stdout, `-bb1` log every file, `-spd` disable wildcard matching so `-i@list` names are literal, `-scsUTF-8` declare the list file as UTF-8, `-sccUTF-8` declare the console charset, `-mcp=<n>` the zip filename code page, `-t<type>` force the archive type.

Both preview listing and the nested-tar preparation run synchronously inside the CGI request via `spawnSync` (`engine.js:200-232`): 10 min timeout, 64 MiB output cap, `encoding: null` and manual `TextDecoder` decoding (`210-211`). ENOBUFS maps to `PREVIEW_LIMIT` (压缩包预览输出超过大小限制), ETIMEDOUT during preview maps to `PREVIEW_INTERRUPTED` (`213-226`).

### 2.3 Password plumbing (details in section 5)

The secret never enters argv. `appendArchiveOptions` pushes a bare `-p` (`sevenzip.js:44-46`); `writePasswordStdin` writes password plus newline and ends stdin (`engine.js:175-186`); `spawnSevenZip` wires stdio pipes and detached process group (`engine.js:265-275`). `hasPasswordSwitch` deliberately matches only a bare `-p` or `-pX` (`sevenzip.js:24-26`), and the packaging audit enforces that pattern (`scripts/audit-fpk.js:127-132`).

### 2.4 Job store

`JobStore` (`app/server/lib/jobs.js`) is a file-backed store, not a queue:

- Dir `<runtimeRoot>/jobs` mode 0700; job file `<32 hex>.json` plus `<32 hex>.d/` for secrets (`jobs.js:25-48`).
- Id shape `/^[a-f0-9]{32}$/`; ids from 16 random bytes (`jobs.js:85-115`).
- Mutual exclusion via `O_EXCL` lock file, 200 tries of 5 ms `Atomics.wait`, stale handling, atomic tmp+rename with mode 0600 (`49-83`).
- Fields: id, requestId, status, phase, archivePath, outputDir, outputOwned, selection, sevenZipPath, sevenZipSource, codePage, selectionFile, passwordFile, partCount, sourceFingerprint, processGroupPid, workerPid, progress, currentFile, log, error, startedAt, finishedAt, cancelRequestedAt, createdAt (`85-115`).
- Statuses used: queued, running, cancelling, cancelled, success, failed; `TERMINAL_STATUSES` = cancelled, success, failed (`jobs.js:7`). Phases: validating, preparing, extracting, complete (`worker.js:300-410`).
- Retention: `cleanupExpired` drops jobs older than 24 h, keeps any job whose worker pid or process-group pid is still alive, deletes owned output dirs of non-terminal expired jobs, removes orphan data dirs, stale locks and tmp files, and sweeps `nested-*` / `validate-*` dirs (`jobs.js:131-217`).

### 2.5 Job lifecycle

1. `services.extract` (`services.js:341-488`) rejects missing parts (`343-347`), re-runs `preview` when `selectedPaths` is an array (`350-352`), resolves the destination against authorized roots (`354-358`), creates a unique output dir (`359`), writes the job (`372-386`), optionally writes `selection.txt` (`388-395`) and `password.txt` mode 0600 (`397-404`), then spawns the worker with stdio ignored and `detached: true` (`198-211`, `412-416`).
2. Worker start reads and immediately deletes the password file (`worker.js:226-237`, `282`), verifies the source fingerprint (`298`), marks the job running/validating (`300-306`), optionally unpacks an outer tar into `<job>.d/nested` with progress 0-50 (`312-339`), runs the streaming listing validation (`346-372`), runs the real extraction (`376-393`), applies the codepage rename pass (`394`), and marks success with progress 100 (`396-410`).
3. Any failure runs `cleanupOutput` (`239-243`) — which deletes the entire owned output dir — then records failed with `{code, message}`, or cancelled with `error: null` (`418-460`). Secrets and the nested dir are removed in `finally`; `passwordFile` and `selectionFile` fields are blanked.
4. Source fingerprint = realpath plus `{dev, ino, size, mtimeMs}` per part (`source.js:5-17`); the worker verifies it three times (`worker.js:298`, `333`, `373`) and, when it changed, fails with `SOURCE_CHANGED` 源压缩包或分卷在任务启动后发生变化 (`source.js:19-49`).

### 2.6 Cancellation

`requestCancellation` (`jobs.js:232-287`): refuses nothing, sets `status: cancelling` plus `cancelRequestedAt`, waits up to 3 s (30 x 100 ms) for the worker to publish `processGroupPid`, sends `SIGTERM` to `-pid`, polls up to 3 s, then `SIGKILL` to the group; `ESRCH` is tolerated. The worker also checks cancellation before each phase (`worker.js:251-260`, `313`, `334`, `373`, `396-399`) and `registerProcessGroup` kills the group immediately if cancellation arrived first (`62-84`). 7-Zip exit 255 with a cancelling job is classified `CANCELLED` (`engine.js:60-62`), producing 任务已取消 and deletion of the partial output.

### 2.7 Progress reporting

7-Zip is invoked with `-bsp1`, so percent lines go to stdout. `appendJobLog` (`worker.js:44-60`) keeps an 8 KiB log tail, re-parses it with `parseProgress` (`engine.js:108-149`), maps the phase percent into the phase window (`worker.js:37-42`), and stores `progress: Math.max(previous, mapped)` so the bar never regresses (the 1.1.0 fix for jumping to 100). `parseProgress` strips ANSI, understands inline `NN% name`, standalone `NN%`, `^- name` lines and backspace redraw sequences, clamps to 100, and extracts the current file name. The job json carries percent plus `currentFile`; the UI polls and paints both (`main.js:1494-1543`).

## 3. Format and volume recognition

### 3.1 Classification table

`classifyArchive` (`app/server/lib/archive.js:50-140`) tests in this exact order; first match wins.

| Kind | Detection | Format | Type passed as -t | First volume passed to 7z | Notes |
|---|---|---|---|---|---|
| rar-parts | `<stem>.part<N>.rar`, case-insensitive (`53-71`) | rar | rar | `<stem>.part0001.rar`, zero-padded to the selected width (`69`) | partNumber < 1 rejected; outputStem strips a known extension |
| split | `<stem>.<N>` with N of 3+ digits (`73-91`) | from stem: .7z, .zip, .rar, else null (`37-48`) | 7z.split, zip.split, rar.split, or null | `<stem>.001` zero-padded to the selected width (`89`) | generic `.001` accepted; unknown inner format still inspectable via detected listing format |
| zip-z | `<stem>.z<NN>`, 2+ digits (`93-106`) | zip | zip | `<stem>.zip` (`104`) | the main `.zip` must exist; the opened `.z01` redirects to it |
| rar-old | `<stem>.r<NN>` (`108-121`) | rar | rar | `<stem>.rar` (`119`) | partNumber = N + 2, so `.r00` is 2 and `.rar` is 1; outputStem keeps the stem unchanged |
| single | ordered table (`5-26`, `123-137`) | 7z, zip, rar, tar, gzip, bzip2, xz, zstd, cab, iso, arj, lzh | same as format where a type exists | the file itself | tar-compressed variants also carry innerFormat tar (see 3.5) |
| none | anything else | — | — | — | error 当前文件类型不支持 (`archive-service.js:35`) |

Single-format table (`archive.js:5-26`): .tar.gz, .tar.bz2, .tar.xz, .tar.zst/.tar.zstd, .7z, .zip, .rar, .tar, .tgz, .gz, .tbz/.tbz2, .bz2, .txz, .xz, .tzst, .zst/.zstd, .cab, .iso, .arj, .lzh/.lha. Note .tbz is treated as bzip2+tar while .tar.bz2 is a separate entry with the same result.

### 3.2 Volume collection and validation

`collectVolumeNames` (`archive.js:153-247`) matches sibling directory entries, never opens them:

| Kind | Sibling matcher | Sort | Missing detection | names[] order returned |
|---|---|---|---|---|
| split | `<stem>.<3+ digits>` (`158-173`) | numeric part, then name | `missingRange` 1..max (`171`) | ascending part |
| rar-parts | `<stem>.part<N>.rar` (`176-191`) | numeric part, then name | 1..max (`189`) | ascending part |
| zip-z | `<stem>.z<NN>` (`195-214`) | numeric part, then name | 1..max over z numbers (`211`) | all `.zNN` ascending, then the main `.zip` appended last (`209`) |
| rar-old | `<stem>.r<NN>` (`217-236`) | numeric part, then name | 0..max (`233`) | main `.rar` first, then `.rNN` ascending |
| single | exact basename (`239-246`) | — | none | just the selected file |

`archive-service.inspectArchive` (`app/server/lib/archive-service.js:24-78`) requires an absolute path, runs `inspectSourceFile` (source existence plus per-component traversal check, `source-access.js:85-170`), classifies, then stats the resolved first volume, reads the directory (unless single), collects volumes, and returns warnings (检测到分卷缺失) plus the parts array with index, path, name, size, modified. `info`, `preview`, `directories`, `createDirectory` and `extract` all start from this function.

### 3.3 What is validated, and what is left to 7-Zip

- Validation is naming-level only: part numbers are contiguous from 1 (0 for rar-old), the first volume exists, the first volume is readable, and later the source fingerprint must match (3.2, `source.js:19-49`). No size or CRC check of parts exists before extraction.
- Extraction passes only `firstVolumeName` (`services.js:374`, `sevenzip.js:85`): 7-Zip itself discovers the rest by its own naming convention. The `parts[]` list is display, partCount and fingerprint material only.
- Consequence: correctly ordered and named volumes work through 7-Zip; a set whose files were renamed (for example `a.7z.001` to `a.7z.part001`) fails despite complete data, and surfaces as `MISSING_VOLUME` from the English log (`engine.js:83-88`: missing volume, unexpected end of archive, can not open as archive: 1).
- Middle-volume opens: opening `x.7z.005` resolves `firstVolumeName` to `x.7z.001` and stats it (`archive-service.js:38-43`). If the first volume is absent the call fails as source-not-found, even when later volumes exist. This is reasonable but worth knowing for product expectations.
- The composite types are a real risk: `.7z.001` is listed and extracted with `-t7z.split` (`archive.js:39`, `sevenzip.js:35-37`), and `.zip.001` with `-t zip.split`. 7-Zip type names normally denote a single handler (`7z`, `zip`, `split`); whether the bundled 26.02 accepts a dotted compound name is **unclear** from this tree — no tests or logs are present. If it rejects the type, preview fails as `ENGINE 7-Zip 执行失败` rather than `UNSUPPORTED`, because the classifier regexes (`engine.js:58-106`) have no rule for an unsupported type message. This is the first thing to smoke-test on a real box with a real `.7z.001` set.
- Gaps are detected inside `[1..max]` only, using the exact stem. Parts with a different width or stem are invisible and extraction then fails inside 7-Zip.
- Duplicate part numbers (two files resolving to the same numeric part) both sort into the list; nothing deduplicates by number, only by file name.

### 3.4 Nested tar inside a compressor

For `.tar.gz`, `.tgz`, `.tar.bz2`, `.tbz`, `.tar.xz`, `.txz`, `.tar.zst`, `.tar.zstd` the single-format table sets `innerFormat: "tar"` (`archive.js:6-21`), which makes the selection "nested" (`nested.js:6-8`). Both preview and the worker then unpack the outer layer to a temp dir, require exactly one `.tar` inside (symlinks rejected with `UNSAFE_PATH`, zero or multiple with `UNSUPPORTED`, `nested.js:19-44`), and run the real listing and extraction against the inner tar (`services.js:102-158`, `worker.js:312-339`). Guard rails: inner size above 8 GiB or above 80 percent of free space aborts preview with `PREVIEW_LIMIT` 内部 TAR 归档过大，预览已降级为整包解压 (`services.js:100-101`, `129-136`).

## 4. Encoding and mojibake

Five code pages plus auto (`app/server/lib/sevenzip.js:7-14`, `app/server/lib/code-page.js:6-13`):

| id | 7z `-mcp` | `-sccUTF-8` | TextDecoder used for the listing | post-extract rename pass |
|---|---|---|---|---|
| auto | not set | yes | utf-8 | skipped |
| utf8 | 65001 (zip only) | yes | utf-8 | skipped |
| gbk | 936 (zip only) | no | gbk | yes |
| big5 | 950 (zip only) | no | big5 | yes |
| shift_jis | 932 (zip only) | no | shift_jis | yes |
| korean | 949 (zip only) | no | windows-949 | yes |

Decision flow:

1. `normalizeCodePage` maps the id to a number and rejects anything else with 不支持的代码页选项 (`sevenzip.js:16-22`); `code-page.js` normalizes unknown ids back to auto for decoding (`15-18`).
2. For auto and utf8, `-sccUTF-8` makes 7-Zip emit UTF-8 on the console, and the listing is decoded as UTF-8 with a non-fatal decoder (`code-page.js:24-34`). For an explicit legacy page, `-sccUTF-8` is omitted so 7-Zip writes raw stored bytes, and the server decodes them with `TextDecoder("gbk" | "big5" | "shift_jis" | "windows-949")` (`sevenzip.js:28-32`, `code-page.js:29-34`).
3. `-mcp=<n>` is added only when the container is zip and the page is explicit (`sevenzip.js:39-42`). So for zip, 7-Zip itself converts names to UTF-8 on disk and the rename pass finds valid UTF-8 and does nothing. For rar, 7z, tar and friends no flag is passed; names are written as raw bytes and the rename pass fixes them afterwards.
4. Rename pass: `recodeExtractedTree` walks the output dir with raw Buffer directory entries (`code-page.js:54-91`). Only entries whose name bytes are not valid UTF-8 are renamed to the decoded string; names that decode empty, contain a separator, or equal `.` / `..` are skipped, as is any rename whose target already exists (`74-88`). Count returned but unused.

Important consequences:

- There is no charset detection. Auto means UTF-8 only; a GBK zip previewed under auto shows mojibake until the user picks 简体中文 GBK in the select (`app/www/index.html:124`), which re-runs the listing with the legacy page. The 1.2.0 changelog records the mojibake repair (`UPDATE_1.2.0.txt:3-5`).
- Selected extraction from a legacy-codepage archive is the risky combination: the tree holds paths decoded with the chosen page, `selection.txt` is written as UTF-8 (`selection.js:34-42`) and passed with `-scsUTF-8 -spd` (`sevenzip.js:77-83`); 7-Zip must match those UTF-8 strings against its own internal name conversion. For zip the `-mcp` flag makes this consistent; for rar and 7z the matching behaviour is **unclear** and was not tested here. Whole-archive extraction (`selectedPaths: null`, `main.js:1466-1469`) avoids the question entirely.
- No Unicode normalization (NFC/NFD) is applied anywhere; macOS-origin archives with decomposed names stay decomposed.
- The rename pass cannot fix collisions: if the decoded target exists, the original byte name is kept, so a mixed-encoding archive can end up with a partially mojibaked tree.
- Diagnostics redact secrets: any argument matching `-pXXX` becomes `-p[REDACTED]` and any key containing password or secret is fully masked (`app/server/lib/diagnostics.js:8-39`).

## 5. Password handling

### 5.1 Server side

- Preview without a password runs the listing with no `-p` (`services.js:262-264`). A header-encrypted archive fails as `PASSWORD_REQUIRED` 压缩包需要密码 (`engine.js:64-70`).
- Preview with a password first runs a listing with an empty password (`services.js:247-259`). If that succeeds, the archive is only file-encrypted, so verification is deferred (`passwordVerificationDeferred: true`) and the real check happens later in the worker; otherwise the pre-list failure is swallowed only for `PASSWORD_REQUIRED` and `PREVIEW_INTERRUPTED`, and the listing is retried with the supplied password (`260-261`). `passwordVerified` is then `!deferred` (`261`).
- The worker always performs a listing validation with the password and then the real extraction (`worker.js:341-393`); the data test is the extraction itself — the dedicated `t` command exists but is unused (2.2). 1.1.0 removed a duplicate full-archive test before extraction (`UPDATE_1.1.0.txt:5-11`).
- Passwords exist on disk only between `extract` and worker start: `jobs/<id>.d/password.txt` mode 0600 (`services.js:397-404`), read and deleted at worker start (`worker.js:226-237`). They are never written to logs (redaction above) and never placed in argv (2.3).
- Wrong password versus damaged archive is decided by English log regexes in a fixed order: cancelled, password-required, wrong-password, missing-volume, permission, unsupported, data-error (`engine.js:58-106`). `data error`/`crc failed` become `PASSWORD` when a password was supplied, else `DAMAGED`. This ordering is the 1.2.0 fix for wrong passwords being reported as 压缩包已损坏.

### 5.2 Browser side

- Store: `localStorage` key `fnsmartzip.passwords.v1`, maximum 50 entries (`app/www/js/password-store.js:12-13`). Entry shape `{id, label, password, archiveKey, createdAt, lastUsedAt}` with string validation (`22-29`, `88-95`). Plaintext JSON — the UI says 密码仅保存在当前浏览器本地，不会同步到服务器 (`app/www/index.html:259`).
- `save` rejects an empty password, uses `crypto.randomUUID`, defaults the label to 已保存密码, keeps `createdAt` when editing, and returns false silently when the quota write fails (`77-106`). `read` drops invalid entries and swallows JSON errors (`35-46`). `list` sorts by `lastUsedAt` desc, then label (`61-71`).
- There is no archive binding in practice: `savePasswordRecord` always stores `archiveKey: ""` (`main.js:683`), so `matchArchive` (`password-store.js:124-130`) is dead code and no password is ever offered automatically for a specific archive.
- Typed passwords are not saved automatically: `rememberPasswordAfterSuccessfulPreview` only updates `lastUsedAt` when the typed value still equals the active saved entry (`main.js:649-667`). To persist a password the user must open the manager and add it (dialog chain in `index.html:202-282`).
- Prompt flow: `preview` without a password → server `PASSWORD_REQUIRED` → the UI opens the prompt and sets `passwordRequired` (`main.js:1050-1056`); submitting posts `preview` with the password and, on success, shows 密码验证成功 or 密码将在解压前由后台校验 (`1005-1017`); a wrong password keeps the previous tree, shows the error and reopens the prompt (`1027-1036`, `1057-1066`). Extraction failures with `PASSWORD` or `PASSWORD_REQUIRED` reopen the same prompt (`1523-1528`).

### 5.3 Retry semantics

- One password per attempt. There is no password list on the server, no automatic candidate iteration and no attempt counter (grep for plural passwords in `app/server`: 0 hits). Each retry is a fresh `preview` (25 s 7-Zip listing) or a fresh `extract` job.
- No lockout, no rate limit, no delay after a wrong password. Repeated attempts are cheap for header-encrypted archives and expensive for huge archives because every try re-lists.
- `extract` accepts a password that preview could not verify (the UI treats `passwordVerificationDeferred` as ready, `main.js:1419-1424`); the job then fails with `PASSWORD` after the worker listing and deletes the created output dir.

## 6. Smart extract and auto-delete

Neither exists in this source:

- **No single-root-folder detection.** Grep over `app/server` for smart, singleRoot, rootFolder, flatten, commonRoot returns only unrelated env names. `extract` always creates a new directory named after `outputStem` inside the chosen destination and lets 7-Zip recreate the stored tree (`services.js:355-359`). A tarball with one root folder therefore lands as `dest/archiveName/rootFolder/...` — the extra level is not removed.
- Output name rules: `outputStem` comes from classification (`archive.js:28-35`, `66`, `86`, `101`); `sanitizeOutputStem` replaces `<>:"/|?*` and control characters with underscore, strips trailing dots and spaces, and falls back to `archive` (`paths.js:152-158`); `createUniqueOutputDir` tries `stem`, `stem (2)` … up to 9999, mkdir mode 0750 (`paths.js:160-178`).
- Within the archive, collisions are handled by 7-Zip `-aou` (auto rename), never overwrite (`sevenzip.js:66-73`).
- **No source deletion.** No unlink/rm of the archive exists anywhere in `app/server`; the only deletions are the owned output dir on failure or cancel (`worker.js:239-243`, `418-423`), job secrets, and 24 h cleanup (`jobs.js:131-217`).
- Cancel is destructive by design: a cancelled extraction loses everything already unpacked (the UI states 未完成的任务目录已清理, `main.js:1531-1539`); there is no resume.

## 7. UI

`app/www` is a single 356-line page with four classic scripts, no framework, no bundler, light theme only.

### 7.1 Screen layout

| Region | Content | Evidence |
|---|---|---|
| header | brand, `#toolStatus` engine badge | `index.html:12-21` |
| archive summary | type badge, title, full path, warnings, 分卷 / 文件 / 总大小 metrics | `23-45` |
| notice row | `#notice`, diagnostics button | `47-50` |
| left pane (file panel) | selection summary, 重新预览, 全选, search box, archive tree | `53-79` |
| right pane (settings) | password manager entry, 解压路径 picker and output preview, 已识别分卷 list, 代码页 select | `81-134` |
| job bar | state text, progress bar and percent, current file, 停止 / 开始解压 | `137-152` |
| dialogs | directory browser, create directory, password prompt, password manager, password record, permission guide, result, diagnostics | `index.html:174-345` |

There is no archive list: each window is bound to one archive path from the URL (`?path=`), opened from the fnOS file manager context menu. `getQueryPath` reads `URLSearchParams(location.search).get("path")` (`main.js:134-136`), and `loadApp` fetches info, directory roots and preview in that order (`1669-1698`). So the product surface is per-archive, not a library.

The left pane is a tree of names only — there is no content preview: no text viewer, no image viewer, no video. Grep for video and img preview code in `app/www` returns 0 hits, so the README claims of a 2.0.0 UI with image and video preview (`README.md:34-36`) do not describe this code.

### 7.2 Modules

| File | Lines | Responsibility |
|---|---|---|
| `app/www/js/main.js` | 1835 | state machine, API calls, tree rendering, selection, search, password UX, directory browser, permission recovery, diagnostics, polling |
| `app/www/js/tree.js` | 216 | pure tree utilities exported as `window.XinZipTree`: build, sort, filter, search, debounce, batched render |
| `app/www/js/password-store.js` | 161 | localStorage password repository exposed as `createPasswordStore` |
| `app/www/js/fnos-bridge.js` | 110 | fnOS SDK discovery and path authorization (`authorizeKnownPath`) |
| `app/www/index.html` | 356 | static structure and all dialogs |
| `app/www/css/style.css` | 1349 | design tokens, layout, responsive rules at 860 px and 680 px only |

### 7.3 State and persistence

One mutable object holds filePath, info, entries, tree, allFilePaths, `selectedPaths` Set, `expandedPaths` Set, directory roots/cache/expanded, selectedDirectory, jobId, pollTimer, running, preview flags, password flags, permissionError, diagnosticsReport, activeSavedPasswordId, previewRequestId, searchRenderId (`main.js:8-43`).

The only persisted key is `fnsmartzip.passwords.v1` (7.2). Selection, destination directory, code page, search text and job id are not persisted: a page reload loses all of them and re-runs the preview, re-selecting every file.

### 7.4 Behaviour worth knowing

- All files are selected as soon as a preview succeeds (`main.js:981`), and `extract` sends `selectedPaths: null` when everything is selected, so the common path is one whole-archive extraction without `-i@` (`1466-1469`).
- API base is derived from the page URL by replacing the `index.cgi` segment with `api.cgi` (`main.js:138-148`); requests are JSON POSTs with `cache: no-store` (`161-196`).
- Tree selection propagates to descendants and shows mixed state (`tree.js:85-98`); search matches file names only and still shows ancestor directories (`128-146`); the tree re-renders wholesale on each change (`main.js:726-760`), with 200 rows per animation frame in the utility renderer (`tree.js:183-205`).
- Directory browser is lazy and cached, with request-id guards (`main.js:1207-1259`), plus create-directory (`1361`). The output preview text is `selectedDirectory + "/" + info.outputStem` (`714-724`).
- Permission recovery: on `SOURCE_FILE_DENIED` or `SOURCE_PARENT_DENIED` the UI opens a three-step fnOS ACL guide (`main.js:218-254`, `index.html:293-316`); 授权并继续 calls `fnosBridge.authorizeKnownPath` for the archive or its parent and reloads (`main.js:1626`). The bridge only recognizes codes for source errors — a destination directory that is not authorized (`paths.js:68-91`, no error code) surfaces as a generic 500 and does not open the guide. This is a real gap for the default destination when the target share is not yet authorized.
- Polling: `setInterval(pollStatus, 250)` after extract (`main.js:1481`), cache-busted URL, terminal status stops the timer; failure shows message plus requestId and the password prompt where relevant (`1494-1543`).
- Diagnostics: downloads a JSON blob named `FnSmartZIP-diagnostics-<timestamp>.json` and copies text with a clipboard fallback (`main.js:272-343`).

## 8. Packaging and build

### 8.1 Build script

`scripts/build-fpk.js` (279 lines):

| Step | Detail |
|---|---|
| Stage items | `ICON.PNG`, `ICON_256.PNG`, `app`, `cmd`, `config`, `manifest` (`9-16`) |
| Platform map | x86 to vendor `linux-x64` and suffix `x86_64`; arm to `linux-arm64` and `arm64` (`17-26`) |
| Variants | `search-fixed`, `no-search` (`27`) |
| Stage | copy into `build/staging/FnSmartZIP-<variant>-<platform>` (98-137) |
| Manifest rewrite | rewrites the `platform` line to the platform key (`36-42`) |
| no-search variant | strips the `<label class="search-field">…</label>` block and adds `is-search-disabled` to the tree toolbar; fails if the marker is absent (`44-66`) |
| Prune | deletes the other arch vendor directory (`126-134`) |
| Modes | everything 0755 dirs / 0644 files, then 0755 on `app/ui/api.cgi`, `app/ui/index.cgi`, the vendored `7zzs` and every `cmd/*` (`68-96`) |
| Pack | `fnpack build --directory <stage>` inside `dist`, then rename `dist/FnSmartZIP.fpk` to `FnSmartZIP_<version>_<variant>_<suffix>.fpk` (`159-198`) |
| CLI | `--platform`, `--variant`, `--fnpack`, `--stage-only`; defaults both arches and `search-fixed` (`200-258`) |

`fnpack` comes from `FNPACK_PATH` or `PATH`; there is no download step, so the build host must already have it.

### 8.2 Audit

`scripts/audit-fpk.js` (149 lines) is a static gate over the two published artifacts `FnSmartZIP_1.2.0_search-fixed_x86_64.fpk` and `..._arm64.fpk`: sha256 against `dist/SHA256SUMS.txt` (`13`, `76-97`), inner `manifest` version and platform, exactly one vendored arch (`106-113`), pinned Inter font and license hashes (`15-16`, `121-123`), presence of @font-face and `授权并继续`, and source-shape assertions including the bare `-p` rule and the absence of `-p` plus interpolated secret (`127-132`). It also checks the ELF magic and `e_machine` of `7zzs` (62 for x86_64, 183 for arm64) with a tar-based extraction (`17-34`, `141-142`).

### 8.3 Engine updates and sizes

- `scripts/update-7zip.ps1:2-21` pins 7-Zip 26.02 with per-arch SHA256, downloads `7z2602-linux-{x64,arm64}.tar.xz` from 7-zip.org into `../.codex-cache/7zip-26.02`, verifies, extracts, and copies only `7zzs` per arch plus the x64 `License.txt` and `readme.txt` into `app/vendor/7zip` (`36-43`).
- `scripts/update-inter.ps1:3-34` pins Inter 4.1 with archive, font and license hashes, downloads from the rsms/inter v4.1 release, verifies before and after copying, and refuses cache paths outside the workspace.
- Size evidence: `app/vendor/7zip/linux-x64/7zzs` is 3,763,320 bytes, `linux-arm64/7zzs` 3,121,928; `InterVariable.woff2` 352,240; `style.css` 24,057; `main.js` 72,284; `index.html` 18,911. Each fpk ships exactly one 7zzs, so the uncompressed payload is roughly 4.4-4.6 MB dominated by the binary.
- The compressed fpk size is not evident: no `dist/` directory and no `*.fpk` exist in this tree, and the audit expects `dist/SHA256SUMS.txt`, which is absent. Any published download size would be **unclear** from source alone.

## 9. Limitations, TODOs and past-bug clues

No TODO, FIXME, HACK, 待办 or 已知问题 markers exist in `app/server` or `app/www` (grep, 0 hits), and the `package.json` `node --test` suite is absent from this snapshot, so there are no tests to cite.

Limitations and risks, in rough product-impact order:

1. `.7z.001` and `.zip.001` are passed as `-t7z.split` / `-t zip.split` (`archive.js:39-46`, `sevenzip.js:35-37`); acceptance by 7-Zip 26.02 is **unclear**. Verify before relying on split support.
2. No smart single-root extraction; archives with one top folder gain an extra nesting level (section 6).
3. No post-extract source deletion, no move, no open-folder action; the result dialog only shows the output path.
4. Extraction with any file selection costs a second full listing in the CGI process (`services.js:350-352`); for tar.gz it unpacks the outer layer once for preview and again for the job (`services.js:112-147`, `worker.js:312-339`). Large mixed selections are slow.
5. Preview is synchronous inside the request: 25 s timeout, 64 MiB output cap, so very large or very deep archives can fail preview with `PREVIEW_LIMIT` / `PREVIEW_INTERRUPTED` and fall back to whole-archive extract (`services.js:226-242`, `engine.js:213-226`).
6. No charset detection and only five legacy pages; selection matching under legacy pages is unverified for rar/7z (section 4).
7. Destination authorization failures do not open the permission guide (7.4).
8. Passwords are plaintext in localStorage, unbound to archives (`archiveKey` always empty), and lost on another browser; the server has no password store at all.
9. No concurrency control: each extract spawns a full node worker and a 7-Zip process; N parallel extracts compete for disk and CPU with no admission control (`services.js:198-211`).
10. No resume and destructive cancel; a cancelled job deletes partial output (`worker.js:239-243`).
11. Job retention is 24 h and cleanup only runs when some API request arrives (`api.js:125`, `jobs.js:131-217`); an idle appliance keeps stale job json and directories until the next call.
12. The README advertises a 2.0.0 feature set (dark mode, image and video preview, settings page) that this 1.2.0 source does not contain (`README.md:34-36` versus `manifest:1-14`, zero video or theme hits in `app/www`).
13. `cmd/main` reports status success unconditionally (`cmd/main:1-23`); whether fnOS expects a 3 exit code for stopped apps is **unclear**.
14. Progress parsing re-scans an 8 KiB tail on every chunk (`worker.js:44-60`), acceptable at this size but noted for large multi-part sets.

Past bugs visible in the changelogs (useful as a risk list): progress jumping to 100 and Linux backspace progress output, encrypted archives stuck at 正在验证, password manager not opening, a redundant pre-extract test, wrong password reported as damaged, ZIP codepage mojibake, and extraction blocked by missing manual folder permission (`UPDATE_1.1.0.txt:5-11`, `UPDATE_1.2.0.txt:3-5`). Each maps to code noted above: monotonic progress (`worker.js:53-56`), backspace parsing (`engine.js:108-149`), deferred password verification (`services.js:247-261`), removed test usage (`sevenzip.js:57-63` unused), classifier order (`engine.js:58-106`), `-mcp` plus rename pass (section 4), and the fnOS authorize bridge (`fnos-bridge.js:74-103`).

## Appendix A. File inventory (lines)

`app/server/api.js` 199, `lib/archive-service.js` 82, `lib/archive.js` 258, `lib/authorization-paths.js` 130, `lib/code-page.js` 106, `lib/diagnostics.js` 236, `lib/engine.js` 286, `lib/jobs.js` 294, `lib/listing-validator.js` 124, `lib/nested.js` 50, `lib/paths.js` 346, `lib/preview.js` 261, `lib/selection.js` 47, `lib/services.js` 600, `lib/sevenzip.js` 96, `lib/source-access.js` 176, `lib/source.js` 54, `lib/worker.js` 480, `sync-authorized-paths.js` 31, `app/ui/api.cgi` 31, `app/ui/index.cgi` 112, `app/ui/config` 35, `app/www/index.html` 356, `app/www/css/style.css` 1349, `app/www/js/main.js` 1835, `app/www/js/tree.js` 216, `app/www/js/password-store.js` 161, `app/www/js/fnos-bridge.js` 110, `scripts/build-fpk.js` 279, `scripts/audit-fpk.js` 149, `cmd/*` 5-31 each.

## Appendix B. What was not verified

- Running any of it: no node process was started, no 7z invocation was made.
- Whether 7-Zip accepts the dotted split type names.
- Whether fnOS passes `TRIM_DATA_ACCESSIBLE_PATHS` / `TRIM_DATA_SHARE_PATHS` with single or multiple shares, and whether the gateway URL-decodes paths before CGI (both affect discovery and traversal defense).
- The published fpk size and checksum (dist artifacts absent).
- RAR and 7z filename decoding behaviour inside 7-Zip for non-UTF-8 names, which decides whether selected extraction from legacy-codepage rar/7z archives works.
