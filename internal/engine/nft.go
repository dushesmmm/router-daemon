package engine

import (
	"fmt"
	"strings"

	"ztune/internal/config"
	"ztune/internal/mtproto"
)

// tsChain – цепочка, которая убирает TCP timestamps у клиентов.
const tsChain = "no_timestamps"

// nftSet превращает "80,443,3478-3481" в "{ 80, 443, 3478-3481 }".
func nftSet(ports string) string {
	parts := strings.Split(ports, ",")
	return "{ " + strings.Join(parts, ", ") + " }"
}

// Ruleset – таблица inet ztune целиком. Перезаписывается атомарно одним nft -f.
//
// Схема POSTNAT (как в документации zapret2): пакеты уходят в очередь после NAT,
// на выходе в WAN; ответы – на входе из WAN. Пакеты, которые сгенерировал сам
// nfqws2, несут DesyncMark и в очередь не попадают (иначе петля), а notrack
// уберегает их от проверок NAT.
//
// Тестовый трафик ztune несёт TestMark: его берёт только тестовая очередь,
// боевая его не видит. Чтобы ответы тестовых соединений тоже шли в тестовую
// очередь, метка переносится в ct mark.
//
// Telegram из домашней сети заворачивается на ретранслятор (если включён).
func Ruleset(c config.Config, wan string, tgRelayPort int) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	dm := fmt.Sprintf("0x%08x", c.DescMark)
	tm := fmt.Sprintf("0x%08x", c.TestMark)
	both := fmt.Sprintf("0x%08x", c.DescMark|c.TestMark)
	tcp, udp := nftSet(ProdTCPPorts), nftSet(ProdUDPPorts)

	// атомарная замена: создать (если нет), удалить, создать заново
	w("table inet ztune {}")
	w("delete table inet ztune")
	w("table inet ztune {")
	if tgRelayPort > 0 {
		w("  set tg_nets { type ipv4_addr; flags interval; elements = { %s } }", strings.Join(mtproto.Networks, ", "))
	}
	win := WindowNets(c)
	if len(win) > 0 {
		w("  set yt_window { type ipv4_addr; flags interval; elements = { %s } }", strings.Join(win, ", "))
	}
	w("  chain post {")
	w("    type filter hook postrouting priority srcnat + 1; policy accept;")
	if len(win) > 0 {
		// wssize_fixer правит окно в каждом исходящем пакете, поэтому без ограничения по числу пакетов
		w("    oifname %q meta mark & %s == 0 ip daddr @yt_window tcp dport 443 queue num %d bypass", wan, both, c.QueueProd)
		w("    oifname %q meta mark & %s == %s ip daddr @yt_window tcp dport 443 queue num %d bypass", wan, both, tm, c.QueueTest)
	}
	// боевая очередь: всё, кроме своего и тестового
	w("    oifname %q meta mark & %s == 0 tcp dport %s ct original packets 1-12 queue num %d bypass", wan, both, tcp, c.QueueProd)
	w("    oifname %q meta mark & %s == 0 udp dport %s ct original packets 1-12 queue num %d bypass", wan, both, udp, c.QueueProd)
	w("    oifname %q meta mark & %s == 0 tcp dport %s tcp flags & (fin | rst) != 0 queue num %d bypass", wan, both, tcp, c.QueueProd)
	// тестовая очередь: только тестовый трафик
	w("    oifname %q meta mark & %s == %s tcp dport 443 ct original packets 1-12 queue num %d bypass", wan, both, tm, c.QueueTest)
	w("    oifname %q meta mark & %s == %s meta l4proto udp ct original packets 1-12 queue num %d bypass", wan, both, tm, c.QueueTest)
	w("  }")
	if c.NoTCPTimestamps {
		// Срезаем timestamps из SYN клиентов: дальше соединение идёт без них, и DPI видит такие же пакеты,
		// как у проб роутера. Иначе стратегия проходит проверку, а у клиентов с timestamps сайт рвётся.
		w("  chain %s {", tsChain)
		w("    type filter hook forward priority mangle; policy accept;")
		w("    oifname %q tcp dport %s tcp flags & (syn | ack) == syn reset tcp option timestamp", wan, tcp)
		w("  }")
	}
	w("  chain out_mark {")
	w("    type route hook output priority mangle; policy accept;")
	w("    meta mark & %s != 0 ct mark set ct mark | %s", tm, tm)
	w("  }")
	w("  chain pre {")
	w("    type filter hook prerouting priority filter; policy accept;")
	w("    iifname %q ct mark & %s == 0 tcp sport %s ct reply packets 1-6 queue num %d bypass", wan, tm, tcp, c.QueueProd)
	w("    iifname %q ct mark & %s == 0 udp sport %s ct reply packets 1-6 queue num %d bypass", wan, tm, udp, c.QueueProd)
	w("    iifname %q ct mark & %s != 0 tcp sport 443 ct reply packets 1-6 queue num %d bypass", wan, tm, c.QueueTest)
	w("    iifname %q ct mark & %s != 0 meta l4proto udp ct reply packets 1-6 queue num %d bypass", wan, tm, c.QueueTest)
	w("  }")
	if len(win) > 0 {
		// на QUIC окно не действует: отказываем сразу, браузер уходит на TCP
		w("  chain yt_quic {")
		w("    type filter hook forward priority filter - 1; policy accept;")
		w("    oifname %q ip daddr @yt_window udp dport 443 reject", wan)
		w("  }")
	}
	w("  chain predefrag {")
	w("    type filter hook output priority -401; policy accept;")
	w("    meta mark & %s != 0 notrack", dm)
	w("  }")
	if tgRelayPort > 0 && len(c.LANIfaces) > 0 {
		lans := make([]string, len(c.LANIfaces))
		for i, l := range c.LANIfaces {
			lans[i] = fmt.Sprintf("%q", l)
		}
		w("  chain tg_redirect {")
		w("    type nat hook prerouting priority dstnat - 5; policy accept;")
		w("    iifname { %s } ip daddr @tg_nets tcp dport { 80, 443, 5222 } redirect to :%d", strings.Join(lans, ", "), tgRelayPort)
		w("  }")
	}
	w("}")
	return b.String()
}

// RulesetDown – удаление таблицы.
func RulesetDown() string {
	return "table inet ztune {}\ndelete table inet ztune\n"
}
