#!/bin/sh
# Установка ztune на OpenWrt 24.10+ (проверено на Cudy WR3000S v1, OpenWrt 25.12). Запуск на роутере:
#   sh /tmp/ztune-install/install.sh
# Повторный запуск безопасен: обновит бинарник и скрипты, настройки не трогает.
set -e

SRC=$(cd "$(dirname "$0")" && pwd)

say() { echo "== $*"; }

[ -f "$SRC/ztune" ] || { echo "нет $SRC/ztune (собери: router/build.ps1)"; exit 1; }
chmod +x "$SRC/ztune" # scp из Windows не переносит право на запуск
"$SRC/ztune" version >/dev/null 2>&1 || { echo "ztune не запускается: собран не под $(uname -m)?"; exit 1; }

say "пакеты"
if command -v apk >/dev/null 2>&1; then
	apk update || echo "!! apk update с ошибкой, ставлю из того, что есть"
	apk add kmod-nft-queue kmod-nfnetlink-queue kmod-nft-nat ca-bundle
else
	opkg update || true
	opkg install kmod-nft-queue kmod-nfnetlink-queue kmod-nft-nat ca-bundle
fi

say "flow offloading выключаю (иначе пакеты идут мимо nfqws2)"
uci -q set firewall.@defaults[0].flow_offloading='0'
uci -q set firewall.@defaults[0].flow_offloading_hw='0'
uci commit firewall
/etc/init.d/firewall reload || true

say "файлы"
/etc/init.d/ztune stop 2>/dev/null || true
cp "$SRC/ztune" /usr/bin/ztune.new
chmod 755 /usr/bin/ztune.new
mv /usr/bin/ztune.new /usr/bin/ztune
cp "$SRC/files/ztune.init" /etc/init.d/ztune
cp "$SRC/files/ztune-engine.init" /etc/init.d/ztune-engine
chmod 755 /etc/init.d/ztune /etc/init.d/ztune-engine
mkdir -p /etc/ztune/blobs /etc/ztune/lists
# VPN-подсеть ставится отдельно и только по желанию: sh /etc/ztune/vpn.sh help
[ -f "$SRC/vpn.sh" ] && cp "$SRC/vpn.sh" /etc/ztune/vpn.sh && chmod 755 /etc/ztune/vpn.sh

# конфиг и состояние переживают sysupgrade
grep -qx '/etc/ztune/' /etc/sysupgrade.conf 2>/dev/null || echo '/etc/ztune/' >> /etc/sysupgrade.conf

say "ztune init: списки, блобы, zapret2, стартовый боевой конфиг"
/usr/bin/ztune init

# VPN-подсеть уже включена: пересобрать конфиг sing-box под новый vpn.sh (вход для сторожа и т. п.)
if [ -f /etc/ztune/vpn.env ] && [ "$(uci -q get sing-box.main.enabled)" = "1" ]; then
	say "VPN-подсеть: обновляю конфиг sing-box"
	sh /etc/ztune/vpn.sh lists || echo "!! vpn.sh lists с ошибкой, VPN-подсеть работает на старом конфиге"
fi

say "запуск"
/etc/init.d/ztune-engine enable
/etc/init.d/ztune enable
/etc/init.d/ztune-engine restart
/etc/init.d/ztune restart

LAN=$(uci -q get network.lan.ipaddr || echo 192.168.1.1); LAN=${LAN%%/*}
say "готово. Админка: http://$LAN:8099"
echo "Проверка: ztune probe --prod ; logread -e ztune ; logread -e nfqws2"
