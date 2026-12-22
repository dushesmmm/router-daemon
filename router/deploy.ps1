# Сборка, заливка на роутер и установка. Нужен вход по SSH под root (пароль или ключ).
#   powershell -File router\deploy.ps1                       # роутер 192.168.1.1
#   powershell -File router\deploy.ps1 -Router 192.168.10.1
# Архитектура берётся из uname -m роутера. Повторный запуск обновляет ztune, настройки не трогает.
param([string]$Router = "192.168.1.1")
$ErrorActionPreference = "Stop"
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root

$m = (ssh "root@$Router" "uname -m").Trim()
if ($LASTEXITCODE -ne 0) { Write-Host "нет входа по SSH на root@$Router"; exit 1 }
if ($m -like "aarch64*") { $arch = "arm64" }
elseif ($m -like "armv7*") { $arch = "arm" }
elseif ($m -like "x86_64*") { $arch = "amd64" }
elseif ($m -like "mips*") {
    # uname пишет mips и для mipsel (MT7621 и большинство домашних), смотрим DISTRIB_ARCH
    $le = (ssh "root@$Router" "grep -q mipsel /etc/openwrt_release && echo le").Trim()
    $arch = if ($le -eq "le") { "mipsle" } else { "mips" }
}
else { Write-Host "не знаю архитектуру $m"; exit 1 }
Write-Host "роутер: $m → $arch"

& "$PSScriptRoot\build.ps1" -Arch $arch
if ($LASTEXITCODE -ne 0) { exit 1 }

$stage = Join-Path $env:TEMP "ztune-install"
Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force "$stage\files" | Out-Null
Copy-Item "dist\ztune-linux-$arch" "$stage\ztune"
Copy-Item router\install.sh, router\vpn.sh "$stage\"
Copy-Item router\files\* "$stage\files\"

# скрипты для sh должны быть с LF
Get-ChildItem $stage -Recurse -Include *.sh, *.init | ForEach-Object {
    $t = [IO.File]::ReadAllText($_.FullName) -replace "`r`n", "`n"
    [IO.File]::WriteAllText($_.FullName, $t)
}

# у dropbear нет sftp, поэтому scp -O (старый протокол)
ssh "root@$Router" "rm -rf /tmp/ztune-install"
scp -O -r $stage "root@${Router}:/tmp/"
# /tmp у роутера в ОЗУ, поэтому установщик за собой убираем
ssh "root@$Router" "sh /tmp/ztune-install/install.sh; r=`$?; rm -rf /tmp/ztune-install; exit `$r"
