#!/bin/sh
# VPN-подсеть для заблокированного: отдельный Wi-Fi (по умолчанию радио 2,4 ГГц) → своя подсеть → tun-vpn
# (sing-box). Заблокированное в РФ (списки itdoginfo, Telegram, Meta, X, голос Discord, звонки)
# уходит через VLESS Reality, всё остальное (российские сайты, Steam/Dota) идёт напрямую через wan
# с обходом ztune. Остальные Wi-Fi и провод остаются в обычной сети, через VPN там идут только LAN_DOMAINS
# и WEB_CIDR.
#
#   sh vpn.sh import   # спросить ссылку от VPN (подписка https://… или vless://…) и записать vpn.env
#   sh vpn.sh up       # настроить (можно повторять)
#   sh vpn.sh down     # вернуть Wi-Fi в обычную сеть и выключить sing-box
#   sh vpn.sh lists    # обновить списки заблокированного (cron, 04:40)
#   sh vpn.sh sites    # применить свои сайты из /etc/ztune/vpn-sites.txt (их добавляет админка)
#   sh vpn.sh status
#
# Ключи и настройки лежат в /etc/ztune/vpn.env (только на роутере, chmod 600, никуда не копировать):
#   SERVER= PORT= SNI= PUB= UUID= SID=      # обязательно (VLESS + Reality, flow xtls-rprx-vision)
#   NET=192.168.20                          # подсеть VPN-Wi-Fi, не должна совпадать с lan и сетью провайдера
#   RADIO=default_radio0                    # секция wireless точки доступа, которая уходит в VPN
#   EXTRA="steamcommunity.com steam-chat.com" # свои домены через VPN сверх списков
#   LAN_DOMAINS="tiktok.com"                # домены через VPN и в обычной сети (lan). По умолчанию TikTok, WhatsApp,
#                                           # нейросети и список качеств Twitch. Добавить свой: LAN_DOMAINS="$LAN_DOMAINS site.com",
#                                           # выключить: LAN_DOMAINS=""
#   WEB_CIDR="104.16.0.0/13"                # подсети, сайты в которых (порты 80 и 443) идут через VPN во всех сетях.
#                                           # По умолчанию Cloudflare и Vercel, WEB_CIDR="" выключает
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
# LAN_DOMAINS идут через VPN во всех сетях роутера.
# TikTok сам отдаёт российским IP урезанную ленту.
# Список: itdoginfo Services/tiktok.lst (в russia_inside нет tik-tokapi.com)
TIKTOK="tiktok.com tiktokv.com tiktokv.us tiktokv.eu tiktokw.us tik-tokapi.com tiktokcdn.com tiktokcdn-us.com tiktokcdn-eu.com tiktokd.net tiktokd.org ttwstatic.com byteoversea.com ibytedtos.com muscdn.com musical.ly"
# WhatsApp провайдер режет по IP
WHATSAPP="whatsapp.com whatsapp.net whatsapp.biz wa.me"
# Нейросети сами отказывают российским IP
AI="openai.com chatgpt.com chat.com sora.com oaistatic.com oaiusercontent.com production-openaicom-storage.azureedge.net
anthropic.com claude.ai claude.com claudeusercontent.com
x.ai grok.com grok.x.com
gemini.google.com gemini.google aistudio.google.com ai.google.dev makersuite.google.com notebooklm.google.com notebooklm.google
generativelanguage.googleapis.com generativeai.google bard.google.com labs.google jules.google.com jules.google stitch.withgoogle.com
antigravity.google antigravity.googleapis.com antigravity-pa.googleapis.com antigravity-unleash.goog deepmind.com deepmind.google
aida.googleapis.com aisandbox-pa.googleapis.com geller-pa.googleapis.com proactivebackend-pa.googleapis.com
robinfrontend-pa.googleapis.com speechs3proto2-pa.googleapis.com clients6.google.com
copilot.microsoft.com designer.microsoft.com githubcopilot.com
perplexity.ai pplx.ai mistral.ai meta.ai poe.com character.ai groq.com openrouter.ai manus.im genspark.ai deepl.com
cursor.com cursor.sh cursorapi.com cursor-cdn.com windsurf.com codeium.com trae.ai augmentcode.com lovable.dev bolt.new v0.app v0.dev
midjourney.com ideogram.ai leonardo.ai recraft.ai krea.ai runwayml.com lumalabs.ai pika.art elevenlabs.io suno.com suno.ai udio.com"
# Twitch режет качество до 720p по стране, а страну смотрит на этом адресе, где выдаёт список качеств.
# Само видео идёт с других адресов напрямую, VPN не грузит
TWITCH="usher.ttvnw.net"
LAN_DOMAINS="$TIKTOK $WHATSAPP $AI $TWITCH"
# dnsmasq отдаёт LAN_DOMAINS в sing-box (этот порт), тот отвечает адресами FAKENET, а они маршрутом уходят в tun
LANDNS=127.0.0.1#5354
FAKENET=198.18.0.0/15
# Cloudflare (cloudflare.com/ips-v4 и две подсети, которых там нет) и Vercel: провайдер режет часть
# адресов и часть имён вразнобой, стратегией не лечится
WEB_CIDR="173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22 141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20 197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13 104.24.0.0/14 172.64.0.0/13 131.0.72.0/22 8.6.112.0/24 8.47.69.0/24 76.76.21.0/24 66.33.60.0/24 216.198.79.0/24 64.29.17.0/24 64.239.64.0/18 216.150.1.0/24 216.150.16.0/24"
WEBTABLE=121
# свои сайты из админки, строка «домен сеть»: all - все сети, vpn - только VPN-Wi-Fi, lan - только обычная сеть
SITES=/etc/ztune/vpn-sites.txt
FLOW=xtls-rprx-vision # в старых vpn.env его нет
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

# sites_for: домены из SITES для сети $1 (vpn или lan)
sites_for() {
	[ -r "$SITES" ] || return 0
	awk -v n="$1" '$1 ~ /^[a-z0-9.-]+$/ && ($2 == "all" || $2 == n) {print $1}' "$SITES"
}

# lan_all: всё, что dnsmasq отдаёт в sing-box, без повторов
lan_all() { { printf '%s\n' $LAN_DOMAINS; sites_for lan; } | awk 'NF && !s[$0]++'; }

# site_set пишет список сайтов сети $1 в user-$1.json. sing-box сам перечитывает файл, перезапуск не нужен.
# ztune.invalid - чтобы список не был пустым
site_set() {
	l='"ztune.invalid"'
	for d in $(sites_for "$1"); do l="$l,\"$d\""; done
	f=/etc/sing-box/user-$1.json
	echo "{\"version\": 3, \"rules\": [{\"domain_suffix\": [$l]}]}" > "$f.new"
	cmp -s "$f.new" "$f" 2>/dev/null && rm "$f.new" || mv "$f.new" "$f"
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
	for d in $EXTRA $LAN_DOMAINS; do DOM="$DOM\"$d\","; done
	DOM=${DOM%,}
	WEB=""
	for c in $WEB_CIDR; do WEB="$WEB\"$c\","; done
	WEB=${WEB%,}
	# Discord в обычной сети идёт напрямую, его пробивает стратегия ztune
	DC=""
	for d in $(grep -hoE '^[a-z0-9.-]+' /etc/ztune/lists/discord.txt 2>/dev/null || echo discord.com); do DC="$DC\"$d\","; done
	DC=${DC%,}
	LANIP=$(uci -q get network.lan.ipaddr || echo 192.168.1.1); LANIP=${LANIP%%/*}
	LANNET="${LANIP%.*}.0/24"
	site_set vpn; site_set lan
	cat > /etc/sing-box/config.json <<EOF
{
  "log": {"level": "warn"},
  "dns": {
    "servers": [
      {"type": "udp", "tag": "remote", "server": "1.1.1.1", "detour": "vpn"},
      {"type": "udp", "tag": "local", "server": "127.0.0.1"},
      {"type": "https", "tag": "plain", "server": "1.1.1.1"},
      {"type": "fakeip", "tag": "fake", "inet4_range": "$FAKENET"}
    ],
    "rules": [{"inbound": "dns-lan", "query_type": ["A"], "server": "fake", "rewrite_ttl": 60},
              {"inbound": "dns-lan", "action": "predefined", "rcode": "NOERROR"},
              {"rule_set": ["user-vpn"], "server": "remote"},
              $([ -z "$DOM" ] || echo "{\"domain_suffix\": [$DOM], \"server\": \"remote\"},")
              {"rule_set": ["blocked", "telegram", "geoblock", "google-ai"], "server": "remote"},
              {"rule_set": ["user-lan"], "server": "plain"}],
    "final": "local"
  },
  "inbounds": [{
    "type": "tun", "tag": "tun", "interface_name": "tun-vpn",
    "address": ["172.19.0.1/30"], "mtu": 1500, "auto_route": false, "stack": "system"
  }, {
    "type": "mixed", "tag": "check", "listen": "127.0.0.1", "listen_port": 2081
  }, {
    "type": "direct", "tag": "dns-lan", "listen": "${LANDNS%#*}", "listen_port": ${LANDNS#*#}
  }],
  "outbounds": [
    {"type": "vless", "tag": "vpn", "server": "$SERVER", "server_port": $PORT,
     "uuid": "$UUID", "flow": "$FLOW",
     "tls": {"enabled": true, "server_name": "$SNI",
             "utls": {"enabled": true, "fingerprint": "chrome"},
             "reality": {"enabled": true, "public_key": "$PUB", "short_id": "$SID"}}},
    {"type": "direct", "tag": "direct", "domain_resolver": "plain"},
    {"type": "selector", "tag": "web", "outbounds": ["vpn", "direct"], "default": "vpn"}
  ],
  "route": {
    "rules": [
      {"inbound": "check", "outbound": "vpn"},
      {"inbound": "dns-lan", "action": "hijack-dns"},
      {"action": "sniff"},
      {"protocol": "dns", "action": "hijack-dns"},
      {"ip_is_private": true, "outbound": "direct"},
      $([ -z "$DOM" ] || echo "{\"domain_suffix\": [$DOM], \"outbound\": \"vpn\"},")
      {"source_ip_cidr": ["$NET.0/24"], "rule_set": ["user-vpn"], "outbound": "vpn"},
      {"source_ip_cidr": ["$LANNET", "172.19.0.1/32"], "rule_set": ["user-lan"], "outbound": "vpn"},
      {"source_ip_cidr": ["$LANNET"], "domain_suffix": [$DC], "outbound": "direct"},
      {"type": "logical", "mode": "and", "outbound": "direct",
       "rules": [{"source_ip_cidr": ["$LANNET"]}, {"port": [80, 443], "invert": true}]},
      {"rule_set": ["blocked", "telegram", "geoblock", "google-ai"], "outbound": "vpn"},
      {"ip_cidr": [$CIDR], "outbound": "vpn"},
      $([ -z "$WEB" ] || echo "{\"ip_cidr\": [$WEB], \"port\": [80, 443], \"outbound\": \"web\"},")
      {"network": "udp", "port": [3478], "port_range": ["50000:50100", "590:1400"], "outbound": "vpn"}
    ],
    "rule_set": [
      {"type": "local", "tag": "blocked", "format": "binary", "path": "/etc/sing-box/blocked.srs"},
      {"type": "local", "tag": "telegram", "format": "binary", "path": "/etc/sing-box/telegram.srs"},
      {"type": "local", "tag": "geoblock", "format": "binary", "path": "/etc/sing-box/geoblock.srs"},
      {"type": "local", "tag": "google-ai", "format": "binary", "path": "/etc/sing-box/google-ai.srs"},
      {"type": "local", "tag": "user-vpn", "format": "source", "path": "/etc/sing-box/user-vpn.json"},
      {"type": "local", "tag": "user-lan", "format": "source", "path": "/etc/sing-box/user-lan.json"}
    ],
    "final": "direct",
    "default_domain_resolver": "local"
  },
  "experimental": {"cache_file": {"enabled": true, "path": "/tmp/sing-box-cache.db", "store_fakeip": true},
                   "clash_api": {"external_controller": "127.0.0.1:9095"}}
}
EOF
	sing-box check -c /etc/sing-box/config.json
	umask 022
}

# web_clean убирает маршруты WEB_CIDR из uci (без commit)
web_clean() {
	for s in $(uci -q show network | sed -n 's/^network\.\(vpn_web[_0-9]*\)=.*/\1/p'); do uci -q delete network.$s || true; done
}

# lan_dns прописывает LAN_DOMAINS в dnsmasq, по записи на домен: строка конфига dnsmasq не длиннее 1024 (пустой аргумент убирает), dnsmasq трогает только при изменениях
lan_dns() {
	want=""
	for d in $1; do want="$want/$d/$LANDNS "; done
	have=""
	for v in $(uci -q get dhcp.@dnsmasq[0].server || true); do
		case "$v" in */"$LANDNS") have="$have$v " ;; esac
	done
	[ "$have" = "$want" ] && return 0
	for v in $(uci -q get dhcp.@dnsmasq[0].server || true); do
		case "$v" in */"$LANDNS") uci del_list dhcp.@dnsmasq[0].server="$v" ;; esac
	done
	for v in $want; do uci add_list dhcp.@dnsmasq[0].server="$v"; done
	uci commit dhcp
	/etc/init.d/dnsmasq restart
}

# lan_net: маршруты FAKENET и WEB_CIDR в туннель и проход lan → vpntun. WEB_CIDR лежит в своей таблице
# и только для трафика из lan: сам роутер (пробы ztune, ретранслятор Telegram) ходит напрямую.
# Если sing-box упал, маршруты пропадают вместе с tun и сайты идут через wan.
lan_net() {
	have=$(uci -q show network | sed -n "s/^network\.vpn_web_[0-9]*\.target='\(.*\)'/\1/p" | tr '\n' ' ')
	want=$(for c in $WEB_CIDR; do printf '%s ' "$c"; done)
	[ "$(uci -q get network.vpn_fake.target)" = "$FAKENET" ] && [ -n "$(uci -q get firewall.vpn_lan)" ] &&
		[ "$have" = "$want" ] && return 0
	web_clean
	if [ -n "$WEB_CIDR" ]; then
		n=0
		for c in $WEB_CIDR; do
			n=$((n + 1))
			uci -q batch <<EOF
set network.vpn_web_$n=route
set network.vpn_web_$n.interface='vpntun'
set network.vpn_web_$n.target='$c'
set network.vpn_web_$n.table='$WEBTABLE'
EOF
		done
		uci -q batch <<EOF
set network.vpn_web=rule
set network.vpn_web.in='lan'
set network.vpn_web.lookup='$WEBTABLE'
set network.vpn_web.priority='95'
EOF
	fi
	uci -q batch <<EOF
set network.vpn_fake=route
set network.vpn_fake.interface='vpntun'
set network.vpn_fake.target='$FAKENET'
set firewall.vpn_lan=forwarding
set firewall.vpn_lan.src='lan'
set firewall.vpn_lan.dest='vpntun'
EOF
	uci commit network; uci commit firewall
	/etc/init.d/network reload
	/etc/init.d/firewall reload
}

# lists: ночное обновление списков (cron): перезапуск sing-box, только если конфиг или списки поменялись
lists() {
	old=$(cat /etc/sing-box/*.srs /etc/sing-box/config.json 2>/dev/null | md5sum)
	gen
	new=$(cat /etc/sing-box/*.srs /etc/sing-box/config.json | md5sum)
	lan_net
	if [ "$old" = "$new" ]; then
		echo "списки без изменений"
	else
		/etc/init.d/sing-box restart
		echo "списки обновлены"
	fi
	lan_dns "$(lan_all)"
}

# sites: применить SITES без скачивания списков и без перезапуска sing-box
sites() {
	[ -s /etc/sing-box/user-lan.json ] || { echo "VPN-подсеть не настроена или старый конфиг, запусти: sh vpn.sh lists"; exit 1; }
	umask 077
	site_set vpn; site_set lan
	umask 022
	lan_dns "$(lan_all)"
}

up() {
	[ -r "$ENV" ] || { echo "нет $ENV (сначала: sh /etc/ztune/vpn.sh import)"; exit 1; }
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
	lan_net
	/etc/init.d/sing-box enable
	grep -q 'vpn.sh lists' /etc/crontabs/root 2>/dev/null ||
		echo '40 4 * * * sh /etc/ztune/vpn.sh lists >/dev/null 2>&1' >> /etc/crontabs/root
	/etc/init.d/cron restart
	/etc/init.d/network reload
	/etc/init.d/sing-box restart
	/etc/init.d/firewall reload
	/etc/init.d/dnsmasq reload
	lan_dns "$(lan_all)"
	# wifi reload не переносит точку доступа в другой мост, нужен down/up радио
	wifi down $(phy); sleep 2; wifi up $(phy)
	sleep 5
	status
}

down() {
	lan_dns ""
	uci -q set wireless.$RADIO.network='lan' || true
	for s in network.br_vpn network.vpnlan network.vpntun network.vpn_default network.vpn_local network.vpn_rule network.vpn_fake \
		dhcp.vpnlan firewall.vpnlan firewall.vpntun firewall.vpn_fwd firewall.vpn_fallback firewall.vpn_lan; do
		uci -q delete $s || true
	done
	web_clean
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
	n=0; for c in $WEB_CIDR; do n=$((n + 1)); done
	echo "Cloudflare и Vercel через VPN: подсетей $n, маршрутов $(ip route show table $WEBTABLE 2>/dev/null | wc -l)"
	n=0; for d in $(lan_all); do n=$((n + 1)); done
	echo "через VPN в обычной сети: доменов $n, tiktok.com → $(nslookup -type=a tiktok.com 127.0.0.1 2>/dev/null | sed -n 's/^Address: //p' | tail -1)"
}

# par достаёт параметр $2 из ссылки vless:// $1
par() { q=${1%%#*}; echo "&${q#*\?}" | tr '&' '\n' | sed -n "s/^$2=//p" | head -1 | sed 's/%2F/\//g; s/%3D/=/g; s/%2B/+/g'; }

# fits: подходит ли ссылка $1 нашему sing-box (VLESS + Reality по TCP). Заглушки вида 0.0.0.0 сервер подписки
# отдаёт вместо серверов, когда не признал приложение
fits() {
	case "$1" in vless://*) ;; *) return 1 ;; esac
	case "$1" in *@0.0.0.0:* | *@127.* | *@localhost:*) return 1 ;; esac
	[ "$(par "$1" security)" = reality ] || return 1
	case "$(par "$1" type)" in "" | tcp | raw) ;; *) return 1 ;; esac
	case "$(par "$1" flow)" in "" | xtls-rprx-vision) ;; *) return 1 ;; esac
	case "$(par "$1" encryption)" in "" | none) ;; *) return 1 ;; esac
}

# link_name: имя сервера из ссылки (после #), без управляющих символов
link_name() {
	case "$1" in *'#'*) ;; *) echo "без имени"; return ;; esac
	printf '%b' "$(echo "${1#*#}" | sed 's/\\//g; s/%/\\x/g')" | tr -d '\000-\037\177'
	echo
}

# sub_links скачивает подписку $1 и печатает ссылки из неё по одной в строке (тело бывает в base64 и открытым текстом).
# Адрес секретный, поэтому в curl идёт через stdin, а не аргументом.
sub_links() {
	case "$1" in *[\"\\]* | *' '*) return 1 ;; esac
	b=$(printf 'url = "%s"\n' "$1" | curl -fsSL -m 30 --max-filesize 1048576 --proto '=https,http' -A router-daemon -K - 2>/dev/null) || return 1
	case "$b" in
	*://*) ;;
	*) b=$(printf '%s' "$b" | tr -d '\r\n ' | tr -- '-_' '+/' |
		ucode -e 'import { stdin } from "fs"; let s = stdin.read("all"); while (length(s) % 4) s += "="; print(b64dec(s) ?? "");') ;;
	esac
	printf '%s\n' "$b" | tr -d '\r' | grep -E '^[a-z0-9]+://' || true
}

# import берёт со stdin ссылку-подписку https://… (её дают VPN-боты) или одну vless://…, проверяет и пишет vpn.env.
# Серверов несколько - спрашивает номер. Ссылку не печатаем и не передаём аргументом (попала бы в историю и ps).
import_link() {
	echo "Вставь ссылку от VPN (https://... или vless://...) и нажми Enter:"
	read -r L || true
	L=$(printf '%s' "$L" | tr -d '\r\t ')
	case "$L" in
	vless://*) all=$L ;;
	https://* | http://*)
		all=$(sub_links "$L") || { echo "!! не скачал подписку: ссылка неверная, устарела или её сайт не открывается с роутера"; exit 1; } ;;
	happ://* | incy://*)
		echo "!! это ссылка только для приложения, адрес в ней скрыт. Попроси у бота или поддержки VPN обычную ссылку-подписку"
		echo "   (начинается с https://) или ключ vless:// для роутера"
		exit 1 ;;
	*) echo "!! нужна ссылка, которая начинается с https:// или vless://"; exit 1 ;;
	esac
	total=0; good=0; list=""
	while read -r l; do
		[ -n "$l" ] || continue
		total=$((total + 1))
		fits "$l" || continue
		good=$((good + 1)); list="$list$l
"
	done <<EOF
$all
EOF
	if [ $good = 0 ]; then
		echo "!! подходящих серверов нет (всего в ссылке: $total). Роутеру нужен VLESS + Reality по TCP."
		echo "   Если в приложении серверы есть, VPN может быть привязан к устройству (HWID) или работать по другому протоколу."
		echo "   Напиши в поддержку VPN: «нужен ключ VLESS Reality TCP для роутера»"
		exit 1
	fi
	N=1
	if [ $good -gt 1 ]; then
		echo "Подходят серверы:"
		n=0
		printf '%s' "$list" | while read -r l; do n=$((n + 1)); echo "  $n. $(link_name "$l")"; done
		echo "Напиши номер (лучше страна, где работают нейросети, не Россия) и нажми Enter:"
		read -r N || N=1
		case "$N" in "" | *[!0-9]*) echo "!! нужен номер от 1 до $good"; exit 1 ;; esac
		[ "$N" -ge 1 ] && [ "$N" -le $good ] || { echo "!! нужен номер от 1 до $good"; exit 1; }
	fi
	L=$(printf '%s' "$list" | sed -n "${N}p")
	hp=${L#vless://}; hp=${hp%%#*}; hp=${hp%%\?*}; hp=${hp%/}
	UUID=${hp%%@*}; hp=${hp#*@}; SERVER=${hp%:*}; PORT=${hp##*:}
	SERVER=${SERVER#[}; SERVER=${SERVER%]}
	PUB=$(par "$L" pbk); SID=$(par "$L" sid); SNI=$(par "$L" sni); FLOW=$(par "$L" flow)
	for v in SERVER PORT SNI PUB UUID; do
		eval "[ -n \"\$$v\" ]" || { echo "в ссылке нет $v"; exit 1; }
	done
	# vpn.env потом выполняется как скрипт, поэтому чужое сюда пускаем только из безопасных символов
	case "$SERVER$PORT$SNI$PUB$UUID$SID" in *[!A-Za-z0-9.:_=+/-]*) echo "!! в ссылке странные символы, не беру"; exit 1 ;; esac
	case "$PORT" in *[!0-9]*) echo "!! неверный порт в ссылке"; exit 1 ;; esac
	umask 077
	mkdir -p "$(dirname "$ENV")"
	keep=$(grep -E '^(NET|RADIO|EXTRA|LAN_DOMAINS|WEB_CIDR)=' "$ENV" 2>/dev/null || true)
	{
		echo "SERVER=$SERVER"; echo "PORT=$PORT"; echo "SNI=$SNI"
		echo "PUB=$PUB"; echo "UUID=$UUID"; echo "SID=$SID"; echo "FLOW=$FLOW"
		[ -n "$keep" ] && echo "$keep"
	} > "$ENV"
	chmod 600 "$ENV"
	echo "готово, сервер записан. Дальше: sh /etc/ztune/vpn.sh up"
}

case "$1" in
import) import_link ;;
up) up ;;
lists) lists ;;
sites) sites ;;
down) down ;;
status | "") status ;;
*) echo "использование: $0 import|up|down|lists|sites|status"; exit 2 ;;
esac
