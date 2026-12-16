# Подбор стратегий YouTube и Discord на этом ПК и сборка батника для Flowseal (без роутера).
#   powershell -ExecutionPolicy Bypass -File windows\make-bat.ps1 -Flowseal "C:\zapret-discord-youtube"
# Параметры:
#   -Flowseal  папка Flowseal zapret-discord-youtube (там bin\winws2.exe, lua\, service.bat)
#   -Minutes   минут подбора на категорию (по умолчанию 15; чем больше, тем лучше результат)
#   -Iface     сетевой адаптер для проверок (по умолчанию первый физический подключённый, мимо VPN)
# Нужны права администратора (winws2 работает через WinDivert): без них скрипт перезапустится
# с запросом UAC, а журнал покажет здесь же. Перед запуском закрой zapret/winws2. VPN-клиент можно
# не выключать: проверки идут через физический адаптер мимо туннеля.
# Итог: "<Flowseal>\general (ZTUNE).bat". Рейтинг копится в utils\ztune\state, повторный запуск улучшает.
param(
    [Parameter(Mandatory = $true)][string]$Flowseal,
    [int]$Minutes = 15,
    [string]$Iface = "",
    [switch]$Elevated
)
$ErrorActionPreference = "Stop"

# Invoke-Ztune запускает ztune.exe так, чтобы весь вывод (и stderr) попал в журнал Start-Transcript
function Invoke-Ztune {
    $old = $ErrorActionPreference; $ErrorActionPreference = "Continue"
    & $script:exe -c $script:cfgPath @args 2>&1 | ForEach-Object { Write-Host "$_" }
    $ErrorActionPreference = $old
}
$Flowseal = (Resolve-Path $Flowseal).Path
$zt = Join-Path $Flowseal "utils\ztune"
$log = Join-Path $zt "make-bat.log"
$root = Split-Path $PSScriptRoot -Parent

$admin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $admin) {
    New-Item -ItemType Directory -Force $zt | Out-Null
    Remove-Item $log -ErrorAction SilentlyContinue
    Write-Host "нужны права администратора, подтверди запрос UAC. Подбор идёт примерно $(2 * $Minutes + 3) минут..."
    $a = "-NoProfile -ExecutionPolicy Bypass -File `"$PSCommandPath`" -Flowseal `"$Flowseal`" -Minutes $Minutes -Elevated"
    if ($Iface) { $a += " -Iface `"$Iface`"" }
    $p = Start-Process powershell -Verb RunAs -ArgumentList $a -Wait -PassThru -WindowStyle Minimized
    if (Test-Path $log) { Get-Content $log -Encoding UTF8 }
    exit $p.ExitCode
}

New-Item -ItemType Directory -Force $zt | Out-Null
if ($Elevated) { Start-Transcript -Path $log -Force | Out-Null }
try {
    foreach ($f in "bin\winws2.exe", "lua\blobs.lua", "lua\zapret-lib.lua", "lua\zapret-antidpi.lua", "service.bat") {
        if (-not (Test-Path (Join-Path $Flowseal $f))) { throw "в $Flowseal нет $f. Это точно папка Flowseal на winws2 (версия 2.x)?" }
    }
    $run = Get-Process winws, winws2 -ErrorAction SilentlyContinue
    if ($run) { throw "уже работает $($run[0].Name). Закрой zapret (окно winws2 или service.bat → удалить службу) и запусти снова" }

    if (-not $Iface) {
        $Iface = (Get-NetAdapter -Physical | Where-Object Status -eq "Up" | Sort-Object { $_.MediaType -notlike "*802.3*" }, ifIndex | Select-Object -First 1).Name
        if (-not $Iface) { throw "не нашёл подключённый сетевой адаптер, укажи -Iface" }
    }
    Write-Host "адаптер для проверок: $Iface"

    $exe = Join-Path $root "dist\ztune.exe"
    # собираем свежий, если есть Go (после git pull в dist может лежать старый)
    if ((Get-Command go -ErrorAction SilentlyContinue) -or (Test-Path "C:\Program Files\Go\bin\go.exe")) {
        & (Join-Path $root "router\build.ps1") | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "сборка ztune не удалась" }
    }
    if (-not (Test-Path $exe)) { throw "нет dist\ztune.exe и нет Go, поставь: winget install GoLang.Go" }
    Copy-Item $exe (Join-Path $zt "ztune.exe") -Force
    $exe = Join-Path $zt "ztune.exe"

    $cfg = [ordered]@{
        state_dir      = "$zt\state" -replace "\\", "/"
        run_dir        = "$zt\run" -replace "\\", "/"
        blob_dir       = "$Flowseal\bin" -replace "\\", "/"
        list_dir       = "$zt\lists" -replace "\\", "/"
        zapret_dir     = ""
        win_bind_iface = $Iface
        winws_path     = "$Flowseal\bin\winws2.exe" -replace "\\", "/"
        win_lua_dir    = "$Flowseal\lua" -replace "\\", "/"
        categories     = @("youtube", "discord")
    }
    $cfgPath = Join-Path $zt "config.json"
    # без BOM: Go не читает JSON с BOM
    [IO.File]::WriteAllText($cfgPath, ($cfg | ConvertTo-Json), (New-Object Text.UTF8Encoding $false))

    Write-Host "`n== без обхода"
    Invoke-Ztune probe youtube
    Invoke-Ztune probe discord
    foreach ($cat in "youtube", "discord") {
        Write-Host "`n== подбор $cat ($Minutes мин)"
        Invoke-Ztune tune $cat --minutes $Minutes
        if ($LASTEXITCODE -ne 0) { throw "подбор $cat упал" }
    }
    Write-Host "`n== батник"
    Invoke-Ztune bat
    if ($LASTEXITCODE -ne 0) { throw "батник не собрался" }
    Write-Host "`nготово: запусти `"$Flowseal\general (ZTUNE).bat`""
    $code = 0
}
catch {
    Write-Host "ошибка: $_"
    $code = 1
}
finally {
    if ($Elevated) { Stop-Transcript | Out-Null }
}
exit $code
