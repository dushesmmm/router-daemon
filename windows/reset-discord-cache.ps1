# Сброс кэша Discord на Windows. Помогает, когда после смены обхода Discord висит на загрузке
# или показывает старую ошибку подключения. Запускать от своего обычного пользователя:
#   powershell -NoProfile -ExecutionPolicy Bypass -File windows\reset-discord-cache.ps1
# Закрывает Discord и переименовывает Cache, Code Cache и GPUCache в *.bak-<дата>. Вход в аккаунт,
# настройки и сам Discord не трогаются. Откат: закрыть Discord, удалить новые папки, вернуть имена.
$ErrorActionPreference = "Stop"
$stamp = Get-Date -Format "yyyyMMdd-HHmmss"
$roots = @("discord", "discordptb", "discordcanary") | ForEach-Object { Join-Path $env:APPDATA $_ } | Where-Object { Test-Path $_ }
if (-not $roots) { Write-Host "Discord не найден в $env:APPDATA"; exit 1 }

Get-Process Discord, DiscordPTB, DiscordCanary -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Seconds 2

foreach ($r in $roots) {
    foreach ($d in "Cache", "Code Cache", "GPUCache") {
        $p = Join-Path $r $d
        if (Test-Path $p) {
            Rename-Item $p "$d.bak-$stamp"
            Write-Host "переименовал $p"
        }
    }
}
Write-Host "Готово, запускай Discord. Старый кэш лежит рядом с суффиксом .bak-$stamp, удалить можно руками."
