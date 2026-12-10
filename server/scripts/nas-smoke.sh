#!/bin/sh
# easyzip 真机冒烟（T17）：在 fnOS 上以 root 运行，经 app.sock 驱动真实平台与引擎。
#
# 只读应用配置，不修改应用；测试文件全部放在 $WORKDIR 下的一次性目录，结束后清理。
# 依赖：sh、curl、7zzs（随包）、sha256sum（仅热更步骤）。
#
# 用法：
#   sudo sh nas-smoke.sh --uid <登录用户的 uid> [--socket ...] [--workdir ...]
#                        [--report ...] [--hot-update <新版本二进制>] [--keep]
#
# 示例：
#   sudo sh nas-smoke.sh --uid 1000
#   sudo sh nas-smoke.sh --uid 1000 --hot-update /tmp/easyzip-0.1.1
#
# 报告写到 --report（默认 /tmp/easyzip-nas-smoke-<时间>），含 app.log、
# 生命周期日志、诊断 JSON 与 §15.3 环境证据。

set -u

SOCK=""
UID_ARG=""
USERNAME="smoke"
ADMIN="true"
WORKDIR=""
VAR_DIR=""
REPORT=""
HOTBIN=""
KEEP=0
PASSES=0
FAILS=0
WARNS=0
SMOKE_PASS="Easyzip-Smoke-2026"

usage() {
  sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'
  exit 2
}

die() {
  echo "ERROR: $1" >&2
  exit 1
}

while [ $# -gt 0 ]; do
  case "$1" in
    --socket) SOCK="$2"; shift 2 ;;
    --uid) UID_ARG="$2"; shift 2 ;;
    --username) USERNAME="$2"; shift 2 ;;
    --admin) ADMIN="$2"; shift 2 ;;
    --workdir) WORKDIR="$2"; shift 2 ;;
    --var) VAR_DIR="$2"; shift 2 ;;
    --report) REPORT="$2"; shift 2 ;;
    --hot-update) HOTBIN="$2"; shift 2 ;;
    --keep) KEEP=1; shift ;;
    -h|--help) usage ;;
    *) echo "未知参数：$1" >&2; usage ;;
  esac
done

[ "$(id -u)" = "0" ] || die "请用 root 运行（读取 socket、日志与测试目录属主）"
[ -n "$UID_ARG" ] || die "必须用 --uid 指定登录用户的 uid（platform checkUserACL 按它判定）"
command -v curl >/dev/null 2>&1 || die "缺少 curl；fnOS 的 Debian 底包通常自带"

# ---------- 定位安装与进程 ----------
if [ -z "$VAR_DIR" ]; then
  for cand in /var/apps/easyzip/var "${TRIM_PKGVAR:-}"; do
    [ -n "$cand" ] && [ -d "$cand" ] && VAR_DIR="$cand" && break
  done
fi
[ -n "$VAR_DIR" ] || die "找不到数据目录；用 --var 指定（通常 /var/apps/easyzip/var）"
DEST="${TRIM_APPDEST:-/var/apps/easyzip/target}"
[ -n "$SOCK" ] || SOCK="$DEST/app.sock"

PID=""
if [ -f "$VAR_DIR/easyzip.pid" ]; then
  PID=$(head -n 1 "$VAR_DIR/easyzip.pid" 2>/dev/null | tr -d '[:space:]')
fi
if [ -z "$PID" ] || [ ! -d "/proc/$PID" ]; then
  PID=$(ps -ef 2>/dev/null | awk '/[b]in\/easyzip/ {print $2; exit}')
fi
if [ -z "$PID" ]; then
  die "找不到 easyzip 进程；确认应用已启动"
fi

APP_USER=$(ps -o user= -p "$PID" 2>/dev/null | tr -d ' ')
[ -n "$APP_USER" ] || APP_USER=$(awk '/^Uid:/ {print $2; exit}' "/proc/$PID/status" 2>/dev/null)
[ -n "$APP_USER" ] || APP_USER="easyzip"
APP_UID=$(id -u "$APP_USER" 2>/dev/null || echo 0)
APP_GID=$(id -g "$APP_USER" 2>/dev/null || echo 0)

if [ -z "$WORKDIR" ]; then
  RAW_PATHS=$(tr '\0' '\n' < "/proc/$PID/environ" 2>/dev/null |
    sed -n 's/^TRIM_DATA_ACCESSIBLE_PATHS=//p' | head -n 1)
  CANDIDATES=$(printf '%s' "$RAW_PATHS" | tr ',;:' '\n\n\n' | tr -d '"[]' |
    sed 's/^[[:space:]]*//; s/[[:space:]]*$//')
  WORKDIR=$(printf '%s\n' "$CANDIDATES" | while IFS= read -r cand; do
    if [ -n "$cand" ] && [ -d "$cand" ]; then printf '%s' "$cand"; break; fi
  done)
fi
[ -n "$WORKDIR" ] || die "无法从进程环境推断授权目录；用 --workdir 指定一个当前用户可访问的目录"
[ -d "$WORKDIR" ] || die "工作目录不存在：$WORKDIR"
case "$WORKDIR" in *\"*|*\\*) die "工作目录不能包含引号或反斜杠：$WORKDIR" ;; esac
case "$UID_ARG" in ''|*[!0-9]*) die "--uid 必须是数字" ;; esac

SEVENZIP=""
for cand in "$DEST/vendor/7zip/linux-x64/7zzs" "$DEST/vendor/7zip/linux-x64/7zz" \
            "$DEST/bin/7zzs" "$DEST/bin/7zz"; do
  [ -x "$cand" ] && SEVENZIP="$cand" && break
done
[ -n "$SEVENZIP" ] || die "找不到随包 7zzs（$DEST/vendor/7zip/linux-x64/7zzs）"

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
GBK_FIXTURE="$SCRIPT_DIR/nas-fixtures/gbk.zip"
[ -f "$GBK_FIXTURE" ] || die "缺少 GBK 夹具：$GBK_FIXTURE"

if [ -z "$REPORT" ]; then
  REPORT="/tmp/easyzip-nas-smoke-$(date '+%Y%m%d-%H%M%S')"
fi
mkdir -p "$REPORT" || die "无法创建报告目录：$REPORT"
RDIR="$REPORT"
REPORT="$RDIR/report.txt"
: > "$REPORT"
BODY="$RDIR/last.json"
TEST=""

say() {
  printf '%s\n' "$1" | tee -a "$REPORT"
}
pass() {
  PASSES=$((PASSES + 1))
  say "PASS  $1"
}
fail() {
  FAILS=$((FAILS + 1))
  say "FAIL  $1  [$2]"
}
warn() {
  WARNS=$((WARNS + 1))
  say "WARN  $1  [$2]"
}

# ---------- HTTP ----------
# curl 走 unix socket；-G 用于 query，避免手工转义路径。
curl_auth() {
  curl -sS --max-time 30 --unix-socket "$SOCK" -o "$BODY" -w '%{http_code}' \
    -H "X-Trim-Userid: $UID_ARG" \
    -H "X-Trim-Username: $USERNAME" \
    -H "X-Trim-Isadmin: $ADMIN" "$@"
}

get_q() {
  # get_q <path> [curl -G --data-urlencode ...]
  curl_auth -G "$@"
}

jstr() {
  tr -d '\n' < "$BODY" | sed -n "s/.*\"$1\":\"\([^\"]*\)\".*/\1/p"
}

jnum() {
  tr -d '\n' < "$BODY" | sed -n "s/.*\"$1\":\([0-9][0-9]*\).*/\1/p"
}

jbool() {
  tr -d '\n' < "$BODY" | sed -n "s/.*\"$1\":\(true\|false\).*/\1/p"
}

has_text() {
  grep -Fq "$1" "$BODY"
}

job_state() {
  auth_st=$(curl_auth "http://unix/api/jobs/$1")
  [ "$auth_st" = "200" ] || return 1
  jstr state
}

wait_job() {
  # wait_job <id> <秒>；回显终态或 timeout
  n=0
  while [ "$n" -lt "$2" ]; do
    st=$(job_state "$1") || st=""
    case "$st" in
      done|failed|cancelled|waiting_password) echo "$st"; return 0 ;;
    esac
    sleep 2
    n=$((n + 2))
  done
  echo "timeout"
  return 1
}

submit_extract() {
  # submit_extract <path> <options json>；回显 job id，失败为空
  req=$(printf '{"kind":"extract","items":[{"path":"%s","options":%s}],"defaults":{"smartExtract":true,"overwrite":"rename"}}' "$1" "$2")
  auth_st=$(curl_auth -X POST -H 'Content-Type: application/json' --data "$req" "http://unix/api/jobs")
  [ "$auth_st" = "200" ] || return 1
  tr -d '\n' < "$BODY" | sed -n 's/.*"jobs":\[{"id":"\([^"]*\)".*/\1/p'
}

auth_st=""

# ---------- 0. 健康检查与 socket ----------
say "== easyzip 真机冒烟 $(date '+%Y-%m-%d %H:%M:%S') =="
say "socket=$SOCK uid=$UID_ARG admin=$ADMIN workdir=$WORKDIR"
say "var=$VAR_DIR dest=$DEST appUser=$APP_USER($APP_UID:$APP_GID) pid=$PID"

st=$(curl_auth "http://unix/healthz")
if [ "$st" = "200" ] && [ "$(jbool ok)" = "true" ]; then
  pass "healthz 可访问"
else
  fail "healthz 可访问" "HTTP $st $(jstr code)"
fi
BUILTIN_VERSION=$(jstr version)
say "内置版本=$BUILTIN_VERSION"

[ -S "$SOCK" ] && pass "app.sock 是 unix socket" || fail "app.sock 是 unix socket" "$SOCK"

if command -v ss >/dev/null 2>&1; then
  if ss -ltnp 2>/dev/null | grep -Fq "pid=$PID,"; then
    fail "进程没有监听 TCP" "$(ss -ltnp 2>/dev/null | grep -F "pid=$PID," | head -1)"
  else
    pass "进程没有监听 TCP"
  fi
  ss -ltnp 2>/dev/null | grep -F "pid=$PID," >> "$REPORT" 2>/dev/null
else
  warn "进程没有监听 TCP" "没有 ss，需人工确认"
fi

# ---------- 1. 身份头 ----------
st=$(curl -sS --max-time 10 --unix-socket "$SOCK" -o "$BODY" -w '%{http_code}' "http://unix/api/context")
if [ "$st" = "401" ] && [ "$(jstr code)" = "AUTH_REQUIRED" ]; then
  pass "无身份头返回 401"
else
  fail "无身份头返回 401" "HTTP $st $(jstr code)"
fi

st=$(curl -sS --max-time 10 --unix-socket "$SOCK" -o "$BODY" -w '%{http_code}' \
  -H "X-Trim-Userid: $UID_ARG" "http://unix/api/context")
if [ "$st" = "401" ]; then
  pass "身份头不完整返回 401"
else
  fail "身份头不完整返回 401" "HTTP $st $(jstr code)"
fi

st=$(curl -sS --max-time 10 --unix-socket "$SOCK" -o "$BODY" -w '%{http_code}' \
  -H "X-Trim-Userid: $UID_ARG" -H "X-Trim-Userid: $UID_ARG" \
  -H "X-Trim-Username: $USERNAME" -H "X-Trim-Isadmin: false" \
  "http://unix/api/context")
if [ "$st" = "400" ]; then
  pass "重复身份头返回 400"
else
  fail "重复身份头返回 400" "HTTP $st $(jstr code)"
fi

st=$(curl_auth "http://unix/api/context")
if [ "$st" = "200" ] && [ "$(jnum uid)" = "$UID_ARG" ]; then
  pass "socket 身份头生效（uid=$UID_ARG）"
else
  fail "socket 身份头生效" "HTTP $st uid=$(jnum uid)"
fi
FOLDERS_OK=$(tr -d '\n' < "$BODY" | sed -n 's/.*"accessibleFolders":\["\([^"]*\)".*/\1/p')
[ -n "$FOLDERS_OK" ] && say "平台授权目录示例：$FOLDERS_OK"

st=$(curl -sS --max-time 10 --unix-socket "$SOCK" -o "$BODY" -w '%{http_code}' \
  -H "X-Trim-Userid: $UID_ARG" -H "X-Trim-Username: $USERNAME" \
  -H "X-Trim-Isadmin: 1" -H 'Content-Type: application/json' \
  --data '{"n":2}' -X PUT "http://unix/api/admin/concurrency")
if [ "$st" = "403" ]; then
  pass "Isadmin 只认严格 true/false"
else
  fail "Isadmin 只认严格 true/false" "HTTP $st $(jstr code)"
fi

# ---------- 2. 授权 ----------
st=$(get_q "http://unix/api/fs/list" --data-urlencode "path=$WORKDIR")
if [ "$st" = "200" ] && [ "$(jbool ok)" = "true" ]; then
  pass "授权目录可读：$WORKDIR"
else
  fail "授权目录可读" "HTTP $st $(jstr code)"
fi

st=$(get_q "http://unix/api/fs/list" --data-urlencode "path=/etc")
if [ "$st" = "403" ] && [ "$(jstr code)" = "PATH_NOT_AUTHORIZED" ]; then
  pass "未授权路径被拒绝（/etc）"
else
  fail "未授权路径被拒绝（/etc）" "HTTP $st $(jstr code)"
fi

st=$(get_q "http://unix/api/fs/list" --data-urlencode "path=$WORKDIR/../../etc")
if [ "$st" = "403" ] || [ "$st" = "404" ]; then
  pass "路径穿越被拒绝"
else
  fail "路径穿越被拒绝" "HTTP $st $(jstr code)"
fi

# ---------- 3. 测试目录与夹具 ----------
TS=$(date '+%Y%m%d%H%M%S')
TEST="$WORKDIR/easyzip-smoke-$TS.$$"
mkdir -p "$TEST" || die "无法创建测试目录：$TEST"
chown "$APP_UID:$APP_GID" "$TEST" 2>/dev/null || true
chmod 0775 "$TEST" 2>/dev/null || true
cleanup() {
  if [ "$KEEP" = "1" ] || [ "$FAILS" -gt 0 ]; then
    say "测试目录保留：$TEST"
  else
    rm -rf "$TEST"
  fi
}
trap cleanup EXIT INT TERM
say "测试目录：$TEST"

mkdir -p "$TEST/src"
head -c 120000 /dev/urandom > "$TEST/src/a.bin" 2>/dev/null
head -c 120000 /dev/urandom > "$TEST/src/b.bin" 2>/dev/null
head -c 120000 /dev/urandom > "$TEST/src/c.bin" 2>/dev/null
(cd "$TEST" && "$SEVENZIP" a -t7z -mx=1 -v100k multi.7z src >/dev/null 2>&1)
rm -rf "$TEST/src"
VOLS=$(ls "$TEST"/multi.7z.0* 2>/dev/null | wc -l | tr -d '[:space:]')
if [ -f "$TEST/multi.7z.001" ] && [ "$VOLS" -ge 3 ]; then
  pass "多卷夹具已生成（$VOLS 卷）"
else
  fail "多卷夹具已生成" "7zz 未产出足够分卷"
fi

mkdir -p "$TEST/encsrc"
printf 'easyzip-smoke\n' > "$TEST/encsrc/secret.txt"
(cd "$TEST/encsrc" && "$SEVENZIP" a -tzip -p"$SMOKE_PASS" -mem=AES256 "$TEST/enc.zip" secret.txt >/dev/null 2>&1)
rm -rf "$TEST/encsrc"
cp "$TEST/enc.zip" "$TEST/enc-wrong.zip"
[ -f "$TEST/enc.zip" ] && pass "AES-256 zip 夹具已生成" || fail "AES-256 zip 夹具已生成" "7zz 失败"

mkdir -p "$TEST/deldir"
printf 'keep\n' > "$TEST/deldir/keep.txt"
(cd "$TEST" && "$SEVENZIP" a -tzip del.zip deldir >/dev/null 2>&1)
rm -rf "$TEST/deldir"
[ -f "$TEST/del.zip" ] && pass "删源夹具已生成" || fail "删源夹具已生成" "7zz 失败"

cp "$GBK_FIXTURE" "$TEST/gbk.zip"
[ -f "$TEST/gbk.zip" ] && pass "GBK 夹具已就位" || fail "GBK 夹具已就位" "$GBK_FIXTURE"

# ---------- 4. 多卷（只选中间卷） ----------
if [ -f "$TEST/multi.7z.002" ]; then
  JID=$(submit_extract "$TEST/multi.7z.002" '{"smartExtract":true}') || JID=""
  [ -n "$JID" ] && pass "只选中间卷入队成功" || fail "只选中间卷入队成功" "$(tr -d '\n' < "$BODY" | head -c 300)"
fi
if [ -n "${JID:-}" ]; then
  JSTATE=$(wait_job "$JID" 180)
  [ "$JSTATE" = "done" ] && pass "多卷入队自动补齐并解压完成" || fail "多卷解压" "state=$JSTATE $(jstr code)"
  JVOL=$(jnum total)
  [ "$JVOL" = "$VOLS" ] && pass "卷组识别为 $VOLS 卷" || fail "卷组识别为 $VOLS 卷" "total=$JVOL"
  [ -f "$TEST/src/a.bin" ] && [ -f "$TEST/src/c.bin" ] && pass "多卷内容落位完整" || fail "多卷内容落位完整" "$TEST/src"
  [ -f "$TEST/multi.7z.001" ] && pass "未勾选删源时源保留" || fail "未勾选删源时源保留" "multi.7z.001 消失"
fi

# ---------- 5. 加密 zip：中央目录、正确密码、错误密码 ----------
st=$(get_q "http://unix/api/archives/entries" \
  --data-urlencode "path=$TEST/enc.zip" --data-urlencode "password=$SMOKE_PASS" \
  --data-urlencode "offset=0" --data-urlencode "limit=100")
if [ "$st" = "200" ] && has_text 'secret.txt'; then
  pass "加密 zip 中央目录可读（带密码）"
else
  fail "加密 zip 中央目录可读（带密码）" "HTTP $st $(jstr code)"
fi

JID=$(submit_extract "$TEST/enc.zip" "{\"password\":\"$SMOKE_PASS\"}") || JID=""
if [ -n "$JID" ]; then
  JSTATE=$(wait_job "$JID" 120)
  [ "$JSTATE" = "done" ] && pass "AES-256 zip 解压完成" || fail "AES-256 zip 解压" "state=$JSTATE $(jstr code)"
  [ -f "$TEST/enc/secret.txt" ] && pass "密码解压内容正确" || fail "密码解压内容正确" "$TEST/enc/secret.txt"
else
  fail "AES-256 zip 入队" "$(tr -d '\n' < "$BODY" | head -c 300)"
fi

JID=$(submit_extract "$TEST/enc-wrong.zip" '{"password":"definitely-wrong"}') || JID=""
if [ -n "$JID" ]; then
  JSTATE=$(wait_job "$JID" 120)
  [ "$JSTATE" = "waiting_password" ] && pass "错误密码转 waiting_password" || fail "错误密码转 waiting_password" "state=$JSTATE"
  curl_auth -X POST -H 'Content-Type: application/json' --data '{}' \
    "http://unix/api/jobs/$JID/cancel" >/dev/null 2>&1
  wait_job "$JID" 30 >/dev/null 2>&1
else
  fail "错误密码任务入队" "$(tr -d '\n' < "$BODY" | head -c 300)"
fi

# ---------- 6. GBK 文件名 ----------
JID=$(submit_extract "$TEST/gbk.zip" '{}') || JID=""
if [ -n "$JID" ]; then
  JSTATE=$(wait_job "$JID" 120)
  [ "$JSTATE" = "done" ] && pass "GBK zip 解压完成" || fail "GBK zip 解压" "state=$JSTATE $(jstr code)"
  if [ -f "$TEST/gbk/中文名.txt" ]; then
    pass "GBK 文件名自动修复为 中文名.txt"
  else
    fail "GBK 文件名自动修复" "$(find "$TEST/gbk" -maxdepth 1 -type f 2>/dev/null | head -3 | tr '\n' ' ')"
  fi
else
  fail "GBK zip 入队" "$(tr -d '\n' < "$BODY" | head -c 300)"
fi

# ---------- 7. 删源 ----------
JID=$(submit_extract "$TEST/del.zip" '{"deleteSource":true}') || JID=""
if [ -n "$JID" ]; then
  JSTATE=$(wait_job "$JID" 120)
  [ "$JSTATE" = "done" ] && pass "删源任务完成" || fail "删源任务完成" "state=$JSTATE $(jstr code)"
  [ ! -f "$TEST/del.zip" ] && pass "源压缩包已删除" || fail "源压缩包已删除" "del.zip 仍存在"
  [ -f "$TEST/deldir/keep.txt" ] && pass "删源后解压内容完整" || fail "删源后解压内容完整" "$TEST/deldir"
  has_text '"deleted"' && pass "任务记录了已删源路径" || warn "任务记录了已删源路径" "deleted 字段为空"
else
  fail "删源任务入队" "$(tr -d '\n' < "$BODY" | head -c 300)"
fi

# ---------- 8. 压缩再解压（tar.zst） ----------
mkdir -p "$TEST/csrc" "$TEST/rt-out"
printf 'roundtrip\n' > "$TEST/csrc/hello.txt"
chown -R "$APP_UID:$APP_GID" "$TEST/rt-out" 2>/dev/null || true
CHMOD_REQ=$(printf '{"kind":"compress","sources":["%s"],"dest":"%s/roundtrip.tar.zst","format":"tar.zst","level":5,"testAfter":true}' "$TEST/csrc" "$TEST")
auth_st=$(curl_auth -X POST -H 'Content-Type: application/json' --data "$CHMOD_REQ" "http://unix/api/jobs")
JID=$(tr -d '\n' < "$BODY" | sed -n 's/.*"job":{"id":"\([^"]*\)".*/\1/p')
if [ "$auth_st" = "200" ] && [ -n "$JID" ]; then
  JSTATE=$(wait_job "$JID" 180)
  [ "$JSTATE" = "done" ] && pass "tar.zst 压缩完成（含自检）" || fail "tar.zst 压缩" "state=$JSTATE $(jstr code)"
  [ -f "$TEST/roundtrip.tar.zst" ] && pass "tar.zst 产物存在" || fail "tar.zst 产物存在" "缺少 roundtrip.tar.zst"
  JID=$(submit_extract "$TEST/roundtrip.tar.zst" "{\"destMode\":\"custom\",\"dest\":\"$TEST/rt-out\"}") || JID=""
  if [ -n "$JID" ]; then
    JSTATE=$(wait_job "$JID" 120)
    [ "$JSTATE" = "done" ] && pass "tar.zst 解压完成" || fail "tar.zst 解压" "state=$JSTATE $(jstr code)"
    [ -f "$TEST/rt-out/csrc/hello.txt" ] && pass "tar.zst 往返内容正确" || fail "tar.zst 往返内容正确" "$TEST/rt-out"
  else
    fail "tar.zst 解压入队" "$(tr -d '\n' < "$BODY" | head -c 300)"
  fi
else
  fail "tar.zst 压缩入队" "HTTP $auth_st $(tr -d '\n' < "$BODY" | head -c 300)"
fi

# ---------- 9. 热更新（可选） ----------
if [ -n "$HOTBIN" ]; then
  if [ -f "$HOTBIN" ] && command -v sha256sum >/dev/null 2>&1; then
    HOT_SHA=$(sha256sum "$HOTBIN" | awk '{print $1}')
    st=$(curl_auth -F "file=@$HOTBIN;filename=easyzip" -F "sha256=$HOT_SHA" \
      "http://unix/api/admin/update")
    HOT_VER=$(jstr version)
    if [ "$st" = "200" ] && [ -n "$HOT_VER" ]; then
      pass "热更上传已接受（v$HOT_VER）"
    else
      fail "热更上传已接受" "HTTP $st $(jstr code)"
    fi
    n=0
    while [ "$n" -lt 90 ]; do
      st=$(curl_auth "http://unix/healthz")
      [ "$(jstr version)" = "$HOT_VER" ] && break
      sleep 2
      n=$((n + 2))
    done
    if [ "$(jstr version)" = "$HOT_VER" ]; then
      pass "热更后 healthz 返回新版本 v$HOT_VER"
    else
      fail "热更后 healthz 返回新版本" "version=$(jstr version) 期望=$HOT_VER"
    fi
    st=$(curl_auth "http://unix/api/admin/update")
    [ "$(jbool canRollback)" = "true" ] && pass "热更状态可回滚" || fail "热更状态可回滚" "canRollback=$(jbool canRollback)"
    st=$(curl_auth -X POST -H 'Content-Type: application/json' --data '{}' "http://unix/api/admin/rollback")
    n=0
    while [ "$n" -lt 90 ]; do
      st=$(curl_auth "http://unix/healthz")
      [ "$(jstr version)" = "$BUILTIN_VERSION" ] && break
      sleep 2
      n=$((n + 2))
    done
    if [ "$(jstr version)" = "$BUILTIN_VERSION" ]; then
      pass "回滚后 healthz 回到 v$BUILTIN_VERSION"
    else
      fail "回滚后 healthz 回到内置版本" "version=$(jstr version) 期望=$BUILTIN_VERSION"
    fi
  else
    warn "热更新" "缺少二进制或 sha256sum，跳过"
  fi
else
  warn "热更新" "未提供 --hot-update，跳过（真机验收应执行一次）"
fi

# ---------- 10. 证据收集 ----------
st=$(curl_auth "http://unix/api/diagnostics")
if [ "$st" = "200" ]; then
  cp "$BODY" "$RDIR/diagnostics.json" 2>/dev/null || true
fi
cp "$VAR_DIR/logs/app.log" "$RDIR/app.log" 2>/dev/null || warn "app.log" "未找到 $VAR_DIR/logs/app.log"
cp /tmp/easyzip-lifecycle.log "$RDIR/lifecycle.log" 2>/dev/null || warn "生命周期日志" "未找到 /tmp/easyzip-lifecycle.log"
{
  echo "## 时间"
  date '+%Y-%m-%d %H:%M:%S %Z'
  echo "## 系统"
  uname -a
  cat /etc/os-release 2>/dev/null
  cat /etc/fnos-release 2>/dev/null
  echo "## locale"
  locale 2>/dev/null
  getconf GNU_LIBC_VERSION 2>/dev/null
  echo "## socket"
  ls -l "$SOCK" 2>/dev/null
  echo "## 进程"
  ps -o pid,user,args -p "$PID" 2>/dev/null
  echo "## 引擎"
  for f in "$SEVENZIP" \
           "$DEST/vendor/unrar/linux-x64/unrar" \
           "$DEST/vendor/libarchive/linux-x64/bsdtar" \
           "$DEST/bin/easyzip" "$DEST/app/bin/easyzip"; do
    [ -f "$f" ] || continue
    ls -l "$f"
    if command -v file >/dev/null 2>&1; then file "$f"; fi
    if command -v ldd >/dev/null 2>&1; then ldd "$f" 2>&1 | head -8; fi
  done
  echo "## 7zz i"
  "$SEVENZIP" i 2>&1 | head -40
  echo "## bsdtar"
  BSDTAR="$DEST/vendor/libarchive/linux-x64/bsdtar"
  [ -x "$BSDTAR" ] && "$BSDTAR" --version 2>&1 | head -4
} > "$RDIR/env.txt" 2>&1

say ""
say "== 手动项（需在飞牛网页端完成，结论写进票 #28） =="
say "1. 网关头：打开应用后在开发者工具 Console 执行"
say "   fetch('api/context',{headers:{'X-Trim-Userid':'999999'}}).then(r=>r.json()).then(console.log)"
say "   期望 uid 仍为真实用户；若返回 400 身份头重复，说明网关没有剥离伪造头。"
say "2. 授权即时性：撤销某目录对测试用户的授权后不重启应用，再列目录并解压一次，应立即被拒。"
say "3. 多用户归属：两个用户分别打开应用，context 的 uid/username/admin 应各自正确，且只能列出自己的目录。"

say "== 汇总 PASS=$PASSES FAIL=$FAILS WARN=$WARNS =="
say "报告目录：$RDIR"
[ "$FAILS" -eq 0 ] || exit 1
exit 0
