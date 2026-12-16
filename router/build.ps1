# Сборка ztune под роутер (linux/<arch>) и под ПК (windows/amd64).
# Запуск из корня проекта:
#   powershell -File router\build.ps1              # arm64 (Cudy WR3000S, Xiaomi AX3000T, большинство MT7981/MT7986)
#   powershell -File router\build.ps1 -Arch mipsle # MT7621 и прочие mipsel
# Arch: arm64 | arm | mipsle | mips | amd64 (как GOARCH). deploy.ps1 выбирает сам по uname -m роутера.
param([string]$Arch = "arm64")
$ErrorActionPreference = "Stop"
if (Test-Path "C:\Program Files\Go\bin") { $env:Path = "C:\Program Files\Go\bin;$env:Path" }
Set-Location (Split-Path $PSScriptRoot -Parent)

$ver = (Get-Date).ToUniversalTime().ToString("yyyy.MM.dd-HHmm") # UTC: с ним сравнивается дата релиза
$ld = "-s -w -X main.version=$ver"
New-Item -ItemType Directory -Force dist | Out-Null

$env:CGO_ENABLED = "0"
$env:GOOS = "linux"; $env:GOARCH = $Arch
switch ($Arch) {
    "arm" { $env:GOARM = "7" }
    { $_ -in "mips", "mipsle" } { $env:GOMIPS = "softfloat" }
}
go build -trimpath -ldflags $ld -o "dist/ztune-linux-$Arch" ./cmd/ztune
if ($LASTEXITCODE -ne 0) { exit 1 }
Remove-Item Env:GOARM, Env:GOMIPS -ErrorAction SilentlyContinue

$env:GOOS = "windows"; $env:GOARCH = "amd64"
go build -trimpath -ldflags $ld -o dist/ztune.exe ./cmd/ztune
if ($LASTEXITCODE -ne 0) { exit 1 }

Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
Get-ChildItem dist | Format-Table Name, Length
Write-Host "версия $ver"
