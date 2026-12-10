# 构建 easyzip 的 x86_64 fpk（无签名，仅本地安装）。
#
# 用法（在仓库任意目录）：
#   powershell -NoProfile -ExecutionPolicy Bypass -File server/scripts/build-fpk.ps1
#
# 依赖：.tools/go、.tools/fnpack/fnpack.exe、web/node_modules（pnpm install）。
param(
  [string]$Version = "",
  [string]$Fnpack = "",
  [string]$GoBin = "",
  [switch]$SkipWebBuild,
  [switch]$SkipVendorCheck
)
$ErrorActionPreference = "Stop"
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

# CHANGELOG.md 的条目会渲染进 fpk manifest 的 desc：最新在前，便于安装界面直接看到每次更新。
function Convert-ChangelogInline([string]$Text) {
  $escaped = [System.Net.WebUtility]::HtmlEncode($Text)
  $escaped = [regex]::Replace($escaped, '`([^`]+)`', '<code>$1</code>')
  return [regex]::Replace($escaped, '\*\*([^*]+)\*\*', '<strong>$1</strong>')
}

function Convert-ChangelogToDesc([string]$Text) {
  $lines = $Text -split "\r?\n"
  $items = New-Object System.Collections.Generic.List[string]
  $entries = 0
  foreach ($raw in $lines) {
    $line = $raw.Trim()
    if ($line -match '^##\s+(.+)$') {
      if ($entries -gt 0) { $items.Add('<br/>') }
      $entries++
      $title = $Matches[1].Trim()
      $items.Add('<strong>v' + (Convert-ChangelogInline -Text $title) + '</strong><br/>')
      continue
    }
    if ($line -match '^[-*]\s+(.+)$') {
      $body = $Matches[1].Trim()
      $items.Add('• ' + (Convert-ChangelogInline -Text $body) + '<br/>')
    }
  }
  if ($entries -eq 0) { throw "CHANGELOG.md 没有以 ## <版本> 开头的条目" }
  return '<div><strong>智能解压 · 更新记录（最新在前）</strong><br/>' + [string]::Join('', $items) + '</div>'
}

$root = Split-Path -Parent $PSScriptRoot          # server/
$repo = Split-Path -Parent $root                  # 仓库根
if (-not $Fnpack) { $Fnpack = Join-Path $repo ".tools\fnpack\fnpack.exe" }
if (-not $GoBin) { $GoBin = Join-Path $repo ".tools\go\bin\go.exe" }
if (-not (Test-Path $Fnpack)) { throw "找不到 fnpack：$Fnpack" }
if (-not (Test-Path $GoBin)) { throw "找不到 Go：$GoBin" }
if (-not (Test-Path (Join-Path $root "go.mod"))) { throw "server/go.mod 不存在" }

$manifestPath = Join-Path $root "manifest"
$manifestText = Get-Content -Raw -LiteralPath $manifestPath
if (-not $Version) {
  $m = [regex]::Match($manifestText, '(?m)^version\s*=\s*(\S+)')
  if (-not $m.Success) { throw "manifest 缺少 version" }
  $Version = $m.Groups[1].Value
}

$changelogPath = Join-Path $repo "CHANGELOG.md"
if (-not (Test-Path $changelogPath)) { throw "缺少 CHANGELOG.md；每次打包前先补变更记录" }
$changelogText = Get-Content -Raw -LiteralPath $changelogPath -Encoding UTF8
$topEntry = [regex]::Match($changelogText, '(?m)^##\s+v?([0-9]+(?:\.[0-9]+)*)')
if (-not $topEntry.Success) { throw "CHANGELOG.md 缺少 ## <版本> - <日期> 条目" }
if ($topEntry.Groups[1].Value -ne $Version) {
  throw ("CHANGELOG.md 最新条目是 {0}，manifest version 是 {1}；先统一版本号再打包" -f $topEntry.Groups[1].Value, $Version)
}
$changelogDesc = Convert-ChangelogToDesc $changelogText
Write-Host "  CHANGELOG.md 最新条目 v$Version，已渲染进安装描述"

# ---------- 1. vendor 校验
if (-not $SkipVendorCheck) {
  $lock = Get-Content -Raw -LiteralPath (Join-Path $root "vendor.lock.json") | ConvertFrom-Json
  foreach ($engine in $lock.PSObject.Properties) {
    foreach ($arch in $engine.Value.arch.PSObject.Properties) {
      $entry = $arch.Value
      $file = Join-Path $root $entry.file
      if (-not (Test-Path $file)) { throw "缺少引擎文件：$($entry.file)" }
      $bytes = (Get-Item -LiteralPath $file).Length
      if ($bytes -ne $entry.bytes) { throw "$($entry.file) 字节数 $bytes，期望 $($entry.bytes)" }
      $sha = (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash.ToLowerInvariant()
      if ($sha -ne $entry.sha256) { throw "$($entry.file) sha256=$sha，期望 $($entry.sha256)" }
    }
  }
  Write-Host "  vendor.lock.json 校验通过"
}

# ---------- 2. 前端构建
$web = Join-Path $repo "web"
$webDist = Join-Path $web "dist"
if (-not $SkipWebBuild) {
  Push-Location $web
  # 与后端 -X main.version 使用同一版本号，供前端比对「后端已更新，前端未同步」。
  $env:EASYZIP_WEB_VERSION = $Version
  try {
    & pnpm build
    if ($LASTEXITCODE -ne 0) { throw "前端构建失败" }
  } finally {
    Remove-Item Env:EASYZIP_WEB_VERSION -ErrorAction SilentlyContinue
    Pop-Location
  }
}
if (-not (Test-Path (Join-Path $webDist "index.html"))) { throw "web/dist/index.html 不存在，先构建前端" }

# ---------- 3. staging
$stage = Join-Path $repo "build\staging\easyzip-x86"
if (Test-Path $stage) {
  $resolved = (Resolve-Path $stage).Path
  if (-not $resolved.StartsWith((Resolve-Path $repo).Path)) { throw "拒绝清理仓库外目录：$resolved" }
  Remove-Item -Recurse -Force -LiteralPath $stage
}
New-Item -ItemType Directory -Force -Path $stage | Out-Null

foreach ($item in @("manifest", "config", "cmd", "wizard", "app", "ICON.PNG", "ICON_256.PNG")) {
  $src = Join-Path $root $item
  if (-not (Test-Path $src)) { throw "缺少打包项：$item" }
  Copy-Item -LiteralPath $src -Destination $stage -Recurse -Force
}
Remove-Item -LiteralPath (Join-Path $stage "wizard\.gitkeep") -Force -ErrorAction SilentlyContinue

$binDir = Join-Path $stage "app\bin"
$wwwDir = Join-Path $stage "app\www"
New-Item -ItemType Directory -Force -Path $binDir, $wwwDir | Out-Null
Copy-Item -Path (Join-Path $webDist "*") -Destination $wwwDir -Recurse -Force

# ---------- 4. Go 静态交叉编译
$env:CGO_ENABLED = "0"
$env:GOOS = "linux"
$env:GOARCH = "amd64"
Push-Location $root
try {
  & $GoBin build -trimpath -ldflags "-s -w -X main.version=$Version" -o (Join-Path $binDir "easyzip") .
  if ($LASTEXITCODE -ne 0) { throw "Go 构建失败" }
} finally { Pop-Location }

# ---------- 5. manifest 平台防御与生命周期脚本检查
$stagedManifest = Join-Path $stage "manifest"
$text = [IO.File]::ReadAllText($stagedManifest)
$text = $text -replace '(?m)^platform\s*=.*$', 'platform              = x86'
$text = $text -replace '(?m)^version\s*=.*$', ("version               = " + $Version)
if ($text -notmatch '(?m)^desc\s*=') { throw "manifest 缺少 desc" }
# desc 含 HTML 与中文，用 MatchEvaluator 注入，避免 $ 被当成替换组引用。
$descLine = "desc                  = " + $changelogDesc
$text = [regex]::Replace($text, '(?m)^desc\s*=.*$', [System.Text.RegularExpressions.MatchEvaluator]{ param($m) $descLine })
[IO.File]::WriteAllText($stagedManifest, $text, (New-Object System.Text.UTF8Encoding($false)))

$bashisms = @(
  @{ Pattern = 'local\s+\w+\s*\('; Desc = 'bash 数组赋值' },
  @{ Pattern = '\[\[';             Desc = 'bash [[ ]]' },
  @{ Pattern = 'declare\s+-';      Desc = 'bash declare' },
  @{ Pattern = '^\s*function\s+';  Desc = 'bash function' },
  @{ Pattern = '\$\{?\w+\[@\]\}?'; Desc = 'bash 数组展开' }
)
foreach ($f in Get-ChildItem (Join-Path $stage "cmd") -File) {
  $raw = [IO.File]::ReadAllText($f.FullName)
  if ($raw -match "`r") { throw ("cmd/{0} 含 CRLF 换行" -f $f.Name) }
  $codeLines = ($raw -split "`n") | Where-Object { $_ -notmatch '^\s*#' }
  foreach ($b in $bashisms) {
    foreach ($line in $codeLines) {
      if ($line -match $b.Pattern) {
        throw ("cmd/{0} 含 {1}，sh(dash) 无法解析：{2}" -f $f.Name, $b.Desc, $line.Trim())
      }
    }
  }
}
Write-Host "  lifecycle 脚本检查通过（POSIX sh、LF）"

# ---------- 6. fnpack 打包
$dist = Join-Path $repo "dist"
New-Item -ItemType Directory -Force -Path $dist | Out-Null
Get-ChildItem -LiteralPath $dist -Filter "easyzip*.fpk" -File -ErrorAction SilentlyContinue | Remove-Item -Force
Push-Location $dist
try {
  & $Fnpack build --directory $stage --nosign
  if ($LASTEXITCODE -ne 0) { throw "fnpack 打包失败" }
} finally { Pop-Location }

$produced = Join-Path $dist "easyzip.fpk"
if (-not (Test-Path $produced)) {
  $candidate = Get-ChildItem -LiteralPath $dist -Filter "*.fpk" -File | Select-Object -First 1
  if (-not $candidate) { throw "fnpack 未产出 fpk" }
  $produced = $candidate.FullName
}

# ---------- 7. 修正 Unix 权限位（工具用 Windows 本机二进制）
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$toolsBin = Join-Path $repo ".tools\bin"
New-Item -ItemType Directory -Force -Path $toolsBin | Out-Null
$fixer = Join-Path $toolsBin "fixmodes.exe"
Push-Location $root
try {
  & $GoBin build -trimpath -o $fixer ./tools/fixmodes
  if ($LASTEXITCODE -ne 0) { throw "fixmodes 构建失败" }
} finally { Pop-Location }

$fixed = Join-Path $dist "easyzip-fixed.fpk"
& $fixer -in $produced -out $fixed
if ($LASTEXITCODE -ne 0) { throw "权限修正失败" }
Remove-Item -LiteralPath $produced -Force
$final = Join-Path $dist "easyzip_${Version}_x86_64.fpk"
Move-Item -LiteralPath $fixed -Destination $final -Force

# ---------- 8. 审计与校验文件
$auditor = Join-Path $toolsBin "fpkaudit.exe"
Push-Location $root
try {
  & $GoBin build -trimpath -o $auditor ./tools/fpkaudit
  if ($LASTEXITCODE -ne 0) { throw "fpkaudit 构建失败" }
  & $auditor -fpk $final -lock (Join-Path $root "vendor.lock.json")
  if ($LASTEXITCODE -ne 0) { throw "fpk 审计失败" }
} finally { Pop-Location }

$sha = (Get-FileHash -Algorithm SHA256 -LiteralPath $final).Hash.ToLowerInvariant()
$sumFile = Join-Path $dist "SHA256SUMS.txt"
[IO.File]::WriteAllText($sumFile, "$sha  $(Split-Path -Leaf $final)`n", (New-Object System.Text.UTF8Encoding($false)))
Write-Host ("打包完成：{0}  ({1:N0} KB)  sha256={2}" -f (Split-Path -Leaf $final), ((Get-Item $final).Length / 1KB), $sha)
