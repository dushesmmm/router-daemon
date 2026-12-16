#!/bin/sh
# VPN-подсеть для заблокированного: отдельный Wi-Fi (по умолчанию радио 2,4 ГГц) → своя подсеть → tun-vpn
# (sing-box). Заблокированное в РФ (списки itdoginfo, Telegram, Meta, X, голос Discord, звонки)
# уходит через VLESS Reality, всё остальное (российские сайты, Steam/Dota) идёт напрямую через wan
# с обходом ztune. Остальные Wi-Fi и провод остаются в обычной сети без VPN.
#
#   sh vpn.sh import   # прочитать ссылку vless://…security=reality… со stdin и записать vpn.env
#   sh vpn.sh up       # настроить (можно повторять)
#   sh vpn.sh down     # вернуть Wi-Fi в обычную сеть и выключить sing-box
#   sh vpn.sh lists    # обновить списки заблокированного (cron, 04:40)
#   sh vpn.sh status
#
# Ключи и настройки лежат в /etc/ztune/vpn.env (только на роутере, chmod 600, никуда не копировать):
#   SERVER= PORT= SNI= PUB= UUID= SID=      # обязательно (VLESS + Reality, flow xtls-rprx-vision)
#   NET=192.168.20                          # подсеть VPN-Wi-Fi, не должна совпадать с lan и сетью провайдера
#   RADIO=default_radio0                    # секция wireless точки доступа, которая уходит в VPN
#   EXTRA="steamcommunity.com steam-chat.com" # свои домены через VPN сверх списков
# vpntun.input=ACCEPT обязателен: стек system возвращает пакеты в ядро через tun к слушателю sing-box.
# Если sing-box упал, маршрут через tun-vpn пропадает и подсеть уходит в wan напрямую (с обходом).
set -e

ENV=${VPN_ENV:-/etc/ztune/vpn.env}
NET=192.168.20
TABLE=120
# списки заблокированного: itdoginfo/allow-domains (домены берутся .srs из релиза через API, подсети файлами из репо);
# github.com у части провайдеров закрыт, api.github.com и raw.githubusercontent.com открыты
API=https://api.github.com/repos/itdoginfo/allow-domains/releases/latest
LISTS=https://raw.githubusercontent.com/itdoginfo/allow-domains/main
# свои домены через VPN, которых нет в списке (игровой трафик Steam/Dota идёт напрямую, это сайт сообщества)
EXTRA="steamcommunity.com steam-chat.com"
RADIO=default_radio0
# настройки из vpn.env перекрывают умолчания выше
[ -r "$ENV" ] && . "$ENV"

# phy: радио, на котором висит точка доступа RADIO (для wifi down/up)
phy() { uci -q get wireless.$RADIO.device || echo radio0; }

# fetch_srs скачивает .srs из последнего релиза; при ошибке остаётся прежний файл
fetch_srs() { # $1: файл в релизе, $2: тег
	u=$(echo "$REL_JSON" | grep -B3 "\"name\": \"$1\"" | grep -o "https://api.github.com/repos/[^\"]*assets/[0-9]*" | head -1)
	[ -n "$u" ] && curl -fsSL -m 60 -H "Accept: application/octet-stream" -o "/etc/sing-box/$2.srs.new" "$u" &&
		[ -s "/etc/sing-box/$2.srs.new" ] && mv "/etc/sing-box/$2.srs.new" "/etc/sing-box/$2.srs"
	rm -f "/etc/sing-box/$2.srs.new"
	[ -s "/etc/sing-box/$2.srs" ] || { echo "нет списка $2"; return 1; }
}

# gen скачивает списки и пишет /etc/sing-box/config.json
gen() {
	umask 077
	mkdir -p /etc/sing-box
	REL_JSON=$(curl -fsS -m 30 "$API" 2>/dev/null || true)
	fetch_srs russia_inside.srs blocked
	fetch_srs telegram.srs telegram
	fetch_srs geoblock.srs geoblock
	fetch_srs google_ai.srs google-ai
	# подсети сервисов, которые ходят по IP без имени (Telegram, звонки, приложения Meta и X)
	CIDR=""
	for l in telegram meta twitter; do
		f=$(curl -fsS -m 30 "$LISTS/Subnets/IPv4/$l.lst" 2>/dev/null || cat "/etc/sing-box/$l.lst" 2>/dev/null || true)
		[ -n "$f" ] && echo "$f" > "/etc/sing-box/$l.lst"
		for c in $f; do CIDR="$CIDR\"$c\","; done
	done
	CIDR=${CIDR%,}
	DOM=""
	for d in $EXTRA; do DOM="$DOM\"$d\","; done
	DOM=${DOM%,}
	cat > /etc/sing-box/config.json <<EOF
{
  "log": {"level": "warn"},
  "dns": {
    "servers": [
      {"type": "udp", "tag": "remote", "server": "1.1.1.1", "detour": "vpn"},
      {"type": "udp", "tag": "local", "server": "127.0.0.1"}
    ],
    "rules": [{"rule_set": ["blocked", "telegram", "geoblock", "google-ai"], "server": "remote"},
              {"domain_suffix": [$DOM], "server": "remote"}],
    "final": "local"
  },
  "inbounds": [{
    "type": "tun", "tag": "tun", "interface_name": "tun-vpn",
    "address": ["172.19.0.1/30"], "mtu": 1500, "auto_route": false, "stack": "system"
  }, {
    "type": "mixed", "tag": "check", "listen": "127.0.0.1", "listen_port": 2081
  }],
  "outbounds": [
    {"type": "vless", "tag": "vpn", "server": "$SERVER", "server_port": $PORT,
     "uuid": "$UUID", "flow": "xtls-rprx-vision",
     "tls": {"enabled": true, "server_name": "$SNI",
             "utls": {"enabled": true, "fingerprint": "chrome"},
             "reality": {"enabled": true, "public_key": "$PUB", "short_id": "$SID"}}},
    {"type": "direct", "tag": "direct"}
  ],
  "route": {
    "rules": [
      {"inbound": "check", "outbound": "vpn"},
      {"action": "sniff"},
      {"protocol": "dns", "action": "hijack-dns"},
      {"ip_is_private": true, "outbound": "direct"},
      {"rule_set": ["blocked", "telegram", "geoblock", "google-ai"], "outbound": "vpn"},
      {"domain_suffix": [$DOM], "outbound": "vpn"},
      {"ip_cidr": [$CIDR], "outbound": "vpn"},
      {"network": "udp", "port": [3478], "port_range": ["50000:50100", "590:1400"], "outbound": "vpn"}
    ],
    "rule_set": [
      {"type": "local", "tag": "blocked", "format": "binary", "path": "/etc/sing-box/blocked.srs"},
      {"type": "local", "tag": "telegram", "format": "binary", "path": "/etc/sing-box/telegram.srs"},
      {"type": "local", "tag": "geoblock", "format": "binary", "path": "/etc/sing-box/geoblock.srs"},
      {"type": "local", "tag": "google-ai", "format": "binary", "path": "/etc/sing-box/google-ai.srs"}
    ],
    "final": "direct",
    "default_domain_resolver": "local"
  },
  "experimental": {}
}
EOF
	sing-box check -c /etc/sing-box/config.json
	umask 022
}

# lists: ночное обновление списков (cron): перезапуск sing-box, только если конфиг или списки поменялись
lists() {
	old=$(cat /etc/sing-box/*.srs /etc/sing-box/config.json 2>/dev/null | md5sum)
	gen
	new=$(cat /etc/sing-box/*.srs /etc/sing-box/config.json | md5sum)
	[ "$old" = "$new" ] && { echo "списки без изменений"; return 0; }
	/etc/init.d/sing-box restart
	echo "списки обновлены"
}

up() {
	[ -r "$ENV" ] || { echo "нет $ENV (сделай: sh vpn.sh import < ссылка)"; exit 1; }
	uci -q get wireless.$RADIO >/dev/null || { echo "нет точки доступа wireless.$RADIO, укажи RADIO= в $ENV"; exit 1; }
	LAN=$(uci -q get network.lan.ipaddr); LAN=${LAN%%/*}
	case "$LAN" in "$NET".*) echo "lan $LAN совпадает с NET=$NET, укажи другой NET= в $ENV"; exit 1 ;; esac
	for v in SERVER PORT SNI PUB UUID; do
		eval "[ -n \"\$$v\" ]" || { echo "в $ENV нет $v"; exit 1; }
	done
	command -v sing-box >/dev/null || apk add sing-box kmod-tun

	gen

	# сеть: пустой мост под Wi-Fi и tun как интерфейс без протокола (netifd поднимет, когда появится)
	uci -q batch <<EOF
set network.br_vpn=device
set network.br_vpn.type='bridge'
set network.br_vpn.name='br-vpn'
set network.br_vpn.bridge_empty='1'
set network.vpnlan=interface
set network.vpnlan.proto='static'
set network.vpnlan.device='br-vpn'
set network.vpnlan.ipaddr='$NET.1/24'
set network.vpntun=interface
set network.vpntun.proto='none'
set network.vpntun.device='tun-vpn'
set network.vpn_default=route
set network.vpn_default.interface='vpntun'
set network.vpn_default.target='0.0.0.0/0'
set network.vpn_default.table='$TABLE'
set network.vpn_local=rule
set network.vpn_local.src='$NET.0/24'
set network.vpn_local.dest='192.168.0.0/16'
set network.vpn_local.lookup='main'
set network.vpn_local.priority='90'
set network.vpn_rule=rule
set network.vpn_rule.src='$NET.0/24'
set network.vpn_rule.lookup='$TABLE'
set network.vpn_rule.priority='100'
set dhcp.vpnlan=dhcp
set dhcp.vpnlan.interface='vpnlan'
set dhcp.vpnlan.start='100'
set dhcp.vpnlan.limit='150'
set dhcp.vpnlan.leasetime='12h'
delete dhcp.vpnlan.dhcp_option
add_list dhcp.vpnlan.dhcp_option='6,1.1.1.1,8.8.8.8'
set firewall.vpnlan=zone
set firewall.vpnlan.name='vpnlan'
set firewall.vpnlan.network='vpnlan'
set firewall.vpnlan.input='ACCEPT'
set firewall.vpnlan.output='ACCEPT'
set firewall.vpnlan.forward='REJECT'
set firewall.vpntun=zone
set firewall.vpntun.name='vpntun'
set firewall.vpntun.network='vpntun'
set firewall.vpntun.input='ACCEPT'
set firewall.vpntun.output='ACCEPT'
set firewall.vpntun.forward='REJECT'
set firewall.vpntun.mtu_fix='1'
set firewall.vpn_fwd=forwarding
set firewall.vpn_fwd.src='vpnlan'
set firewall.vpn_fwd.dest='vpntun'
set firewall.vpn_fallback=forwarding
set firewall.vpn_fallback.src='vpnlan'
set firewall.vpn_fallback.dest='wan'
set wireless.$RADIO.network='vpnlan'
set sing-box.main.enabled='1'
set sing-box.main.user='root'
EOF
	uci commit network; uci commit dhcp; uci commit firewall; uci commit wireless; uci commit sing-box
	/etc/init.d/sing-box enable
	grep -q 'vpn.sh lists' /etc/crontabs/root 2>/dev/null ||
		echo '40 4 * * * sh /etc/ztune/vpn.sh lists >/dev/null 2>&1' >> /etc/crontabs/root
	/etc/init.d/cron restart
	/etc/init.d/network reload
	/etc/init.d/sing-box restart
	/etc/init.d/firewall reload
	/etc/init.d/dnsmasq reload
	# wifi reload не переносит точку доступа в другой мост, нужен down/up радио
	wifi down $(phy); sleep 2; wifi up $(phy)
	sleep 5
	status
}

down() {
	uci -q set wireless.$RADIO.network='lan' || true
	for s in network.br_vpn network.vpnlan network.vpntun network.vpn_default network.vpn_local network.vpn_rule \
		dhcp.vpnlan firewall.vpnlan firewall.vpntun firewall.vpn_fwd firewall.vpn_fallback; do
		uci -q delete $s || true
	done
	uci -q set sing-box.main.enabled='0' || true
	sed -i '/vpn.sh lists/d' /etc/crontabs/root 2>/dev/null || true
	uci commit network; uci commit dhcp; uci commit firewall; uci commit wireless; uci commit sing-box
	/etc/init.d/sing-box stop || true
	/etc/init.d/sing-box disable || true
	/etc/init.d/network reload
	/etc/init.d/firewall reload
	/etc/init.d/dnsmasq reload
	# wifi reload не переносит точку доступа в другой мост, нужен down/up радио
	wifi down $(phy); sleep 2; wifi up $(phy)
	echo "VPN-подсеть убрана, Wi-Fi $RADIO снова в обычной сети"
}

status() {
	echo "sing-box: $(pgrep -f 'sing-box run' >/dev/null && echo работает || echo не запущен)"
	ip -4 addr show tun-vpn 2>/dev/null | grep -q inet && echo "tun-vpn: есть" || echo "tun-vpn: нет"
	echo "маршрут: $(ip route show table $TABLE 2>/dev/null | head -1)"
	ip rule | grep -E "^(90|100):" || true
	echo "Wi-Fi $(uci -q get wireless.$RADIO.ssid) ($RADIO): сеть $(uci -q get wireless.$RADIO.network)"
}

# import разбирает vless://UUID@HOST:PORT?security=reality&pbk=…&sid=…&sni=…#имя со stdin.
# Ссылку не печатаем и не передаём аргументом (попала бы в историю и ps).
import_link() {
	read -r L || true
	case "$L" in vless://*) ;; *) echo "нужна ссылка vless:// на stdin"; exit 1 ;; esac
	L=${L#vless://}; L=${L%%#*}
	q=${L#*\?}; hp=${L%%\?*}
	UUID=${hp%%@*}; hp=${hp#*@}; SERVER=${hp%:*}; PORT=${hp##*:}
	SERVER=${SERVER#[}; SERVER=${SERVER%]}
	p() { echo "&$q" | tr '&' '\n' | sed -n "s/^$1=//p" | head -1 | sed 's/%2F/\//g; s/%3D/=/g; s/%2B/+/g'; }
	[ "$(p security)" = reality ] || { echo "поддерживается только security=reality"; exit 1; }
	PUB=$(p pbk); SID=$(p sid); SNI=$(p sni)
	f=$(p flow); [ -z "$f" ] || [ "$f" = xtls-rprx-vision ] || echo "!! flow=$f, sing-box настроен на xtls-rprx-vision"
	for v in SERVER PORT SNI PUB UUID; do
		eval "[ -n \"\$$v\" ]" || { echo "в ссылке нет $v"; exit 1; }
	done
	umask 077
	mkdir -p "$(dirname "$ENV")"
	keep=$(grep -E '^(NET|RADIO|EXTRA)=' "$ENV" 2>/dev/null || true)
	{
		echo "SERVER=$SERVER"; echo "PORT=$PORT"; echo "SNI=$SNI"
		echo "PUB=$PUB"; echo "UUID=$UUID"; echo "SID=$SID"
		[ -n "$keep" ] && echo "$keep"
	} > "$ENV"
	chmod 600 "$ENV"
	echo "записал $ENV (сервер $SERVER:$PORT), дальше: sh vpn.sh up"
}

case "$1" in
import) import_link ;;
up) up ;;
lists) lists ;;
down) down ;;
status | "") status ;;
*) echo "использование: $0 import|up|down|lists|status"; exit 2 ;;
esac
