#!/bin/sh
# Установка router-daemon прямо с роутера, без компьютера с Go и без ИИ-агента с терминалом.
# Нужен OpenWrt 24.10+ и вход по SSH под root. На роутере:
#   wget -O /tmp/get.sh https://raw.githubusercontent.com/dushesmmm/router-daemon/main/router/get.sh && sh /tmp/get.sh
# Берёт последний релиз, сверяет sha256 и запускает install.sh. Повторный запуск обновляет, настройки не трогает.
# Если github.com не открывается, можно указать зеркало: MIRROR=https://зеркало/ sh /tmp/get.sh
set -e

BASE="${MIRROR}https://github.com/dushesmmm/router-daemon/releases/latest/download"
DIR=/tmp/ztune-install

API=https://api.github.com/repos/dushesmmm/router-daemon/releases/latest

# github.com у части провайдеров отвечает через раз, поэтому второй путь - через API
fetch() {
	wget -q -T 10 -O "$1" "$BASE/$1" && return 0
	[ -s release.json ] || wget -q -T 10 -O release.json "$API" || return 1
	url=$(jsonfilter -i release.json -e "@.assets[@.name='$1'].url")
	[ -n "$url" ] && wget -q -T 20 --header='Accept: application/octet-stream' -O "$1" "$url"
}

die() { echo "!! $*"; rm -rf "$DIR"; exit 1; }

[ -f /etc/openwrt_release ] || die "это не OpenWrt. Команду надо запускать на роутере, а не на компьютере"
[ "$(id -u)" = 0 ] || die "нужен root"
. /etc/openwrt_release
case "$(uname -m)" in
aarch64*) ARCH=arm64 ;;
armv7*) ARCH=arm ;;
x86_64) ARCH=x86_64 ;;
mips*) case "$DISTRIB_ARCH" in mipsel*) ARCH=mipsel ;; *) ARCH=mips ;; esac ;; # uname пишет mips и для mipsel
*) die "не знаю процессор $(uname -m)" ;;
esac
RAM=$(awk '/^MemTotal/ {print int($2 / 1024)}' /proc/meminfo)
echo "== роутер: $(cat /tmp/sysinfo/model 2>/dev/null), OpenWrt $DISTRIB_RELEASE, $ARCH, ОЗУ $RAM МБ"
[ "$RAM" -ge 100 ] || die "мало памяти, нужно от 128 МБ"

rm -rf "$DIR"
mkdir -p "$DIR"
cd "$DIR"
for f in sha256sum.txt install.tar.gz "ztune-linux-$ARCH"; do
	echo "== качаю $f"
	n=1
	until fetch "$f"; do
		[ $n -lt 3 ] || die "не скачался $f. Проверь интернет на роутере, а если GitHub заблокирован, укажи MIRROR (см. начало скрипта)"
		n=$((n + 1))
		sleep 3
	done
done
for f in install.tar.gz "ztune-linux-$ARCH"; do
	want=$(awk -v f="$f" '$2 == f || $2 == "*" f {print $1}' sha256sum.txt)
	[ -n "$want" ] && [ "$(sha256sum "$f" | cut -d' ' -f1)" = "$want" ] || die "$f скачался битым, запусти ещё раз"
done
tar -xzf install.tar.gz
mv "ztune-linux-$ARCH" ztune
sh ./install.sh
cd /
rm -rf "$DIR"
