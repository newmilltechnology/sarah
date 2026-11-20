# Bedstone installer build (Windows PowerShell 5.1). Synthetic data only.
#
# Verified assumptions, checked on Frigg 2026-11-20 (crew-verified-script):
#   Go 1.27.3 at C:\Program Files\Go\bin (go version)
#   NSIS 3.13 at C:\Program Files (x86)\NSIS\makensis.exe (installed by Nicky, winget NSIS.NSIS)
#   wails3 v3.0.0 at %USERPROFILE%\go\bin\wails3.exe (wails3 version); flag -dir of
#     "generate webview2bootstrapper" checked against its --help
#   PostgreSQL 18.6 (EnterpriseDB) at C:\Program Files\PostgreSQL\18, bin\ lib\ share\ present
#   vcruntime140.dll, vcruntime140_1.dll, msvcp140.dll in C:\Windows\System32
#     (Microsoft VC++ runtime, copied app-local next to postgres.exe for machines without it)
# Inferred: a clean Windows 11 has WebView2; the installer installs it only where missing.
# Unknown: whether a clean machine needs any further runtime; the first clean-machine test shows it.
#
# Signing (added later, with no other change): set BEDSTONE_SIGN_CMD to a command
# that signs one file given as its last argument, for example a signtool line.
# When it is set, Bedstone.exe, bedstone-server.exe, bedstone-setup.exe and the
# finished installer are each signed; when it is not, nothing is signed and the
# build says so. No certificate, password or key is read or stored by this script.
#
# Usage, from the repository root:  .\packaging\windows\build-installer.ps1 [-Version 0.1.0]

param(
    [string]$Version = "0.1.0",
    [string]$PgDir = "C:\Program Files\PostgreSQL\18",
    [string]$Makensis = "C:\Program Files (x86)\NSIS\makensis.exe",
    [string]$Wails3 = "$env:USERPROFILE\go\bin\wails3.exe"
)

$ErrorActionPreference = "Stop"
$root = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$here = $PSScriptRoot
$stage = Join-Path $here "stage"
$out = Join-Path $here "out"

function Step($text) { Write-Host "== $text" }

function Sign-File($path) {
    if (-not $env:BEDSTONE_SIGN_CMD) { return }
    Step "sign $(Split-Path $path -Leaf)"
    & cmd.exe /c "$env:BEDSTONE_SIGN_CMD `"$path`""
    if ($LASTEXITCODE -ne 0) { throw "signing failed: $(Split-Path $path -Leaf)" }
}

foreach ($p in @($Makensis, $Wails3, (Join-Path $PgDir "bin\postgres.exe"))) {
    if (-not (Test-Path $p)) { throw "missing: $p" }
}

Step "clean stage"
if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
New-Item -ItemType Directory -Force $stage, $out | Out-Null

Push-Location $root
try {
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    Step "build Bedstone.exe"
    & go build -tags production -trimpath -buildvcs=false -ldflags "-s -w -H windowsgui" -o (Join-Path $stage "Bedstone.exe") ./client
    if ($LASTEXITCODE -ne 0) { throw "go build client failed" }
    Step "build bedstone-server.exe"
    & go build -trimpath -buildvcs=false -ldflags "-s -w -H windowsgui" -o (Join-Path $stage "bedstone-server.exe") ./cmd/server
    if ($LASTEXITCODE -ne 0) { throw "go build server failed" }
    Step "build bedstone-setup.exe"
    & go build -trimpath -buildvcs=false -ldflags "-s -w" -o (Join-Path $stage "bedstone-setup.exe") ./cmd/bedstone-setup
    if ($LASTEXITCODE -ne 0) { throw "go build setup failed" }
} finally {
    Pop-Location
}

foreach ($exe in @("Bedstone.exe", "bedstone-server.exe", "bedstone-setup.exe")) { Sign-File (Join-Path $stage $exe) }

Step "WebView2 bootstrapper"
# wails3 writes progress to stderr, which PowerShell 5.1 would treat as a failure.
$ErrorActionPreference = "Continue"
& $Wails3 generate webview2bootstrapper -dir $stage 2>&1 | Out-Null
$ErrorActionPreference = "Stop"
if (-not (Test-Path (Join-Path $stage "MicrosoftEdgeWebview2Setup.exe"))) { throw "WebView2 bootstrapper missing" }

Step "stage PostgreSQL 18 (EnterpriseDB binaries as shipped)"
$pg = Join-Path $stage "pgsql"
New-Item -ItemType Directory -Force (Join-Path $pg "bin"), (Join-Path $pg "lib") | Out-Null
Get-ChildItem (Join-Path $PgDir "bin") -File |
    Where-Object { $_.Name -notlike "wx*" -and $_.Name -ne "stackbuilder.exe" -and $_.Extension -ne ".lib" } |
    Copy-Item -Destination (Join-Path $pg "bin")
Get-ChildItem (Join-Path $PgDir "lib") -File |
    Where-Object { $_.Extension -eq ".dll" } |
    Copy-Item -Destination (Join-Path $pg "lib")
Copy-Item -Recurse (Join-Path $PgDir "share") (Join-Path $pg "share")
Copy-Item (Join-Path $PgDir "server_license.txt") $pg
foreach ($dll in @("vcruntime140.dll", "vcruntime140_1.dll", "msvcp140.dll")) {
    Copy-Item (Join-Path $env:WINDIR "System32\$dll") (Join-Path $pg "bin")
}

Step "pack the installer"
$outFile = Join-Path $out "Bedstone-Setup-$Version.exe"
Push-Location $here
try {
    & $Makensis /V2 "/DVERSION=$Version" "/DOUTFILE=$outFile" bedstone.nsi
    if ($LASTEXITCODE -ne 0) { throw "makensis failed" }
} finally {
    Pop-Location
}
Sign-File $outFile
if (-not $env:BEDSTONE_SIGN_CMD) { Write-Host "note: not signed (BEDSTONE_SIGN_CMD is not set)" }

$hash = (Get-FileHash -Algorithm SHA256 $outFile).Hash.ToLower()
$size = [math]::Round((Get-Item $outFile).Length / 1MB, 1)
Write-Host "built $outFile ($size MB) sha256 $hash"
