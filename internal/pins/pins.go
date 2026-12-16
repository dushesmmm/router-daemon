// Package pins – подмена адресов для доменов, которые режутся по IP.
//
// Пример (декабрь 2026): адреса i.ytimg.com (142.251.14x.6) ТСПУ режет целиком,
// TLS не проходит даже с чужим SNI. Но любой фронтенд Google отдаёт превью
// по заголовку Host, а фронтенд www.youtube.com по IP не режется. Значит,
// достаточно раздавать для i.ytimg.com адрес www.youtube.com, а SNI уже
// пробивает обычная стратегия обхода.
package pins

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"ztune/internal/netx"
)

// Group – домены, которые можно подменить на адрес донора.
type Group struct {
	Hosts  []string // проверяемые домены
	Donors []string // домены, чьи адреса берём (тот же владелец, тот же фронтенд)
	Path   string   // что запросить у донора с Host: домен, чтобы убедиться, что он его отдаёт
	// Domain – подменять весь домен со всеми поддоменами (dnsmasq address=/Domain/ip).
	// Для CDN с тысячами имён вроде scontent-hel3-1.cdninstagram.com.
	Domain string
}

// Default – известные группы.
var Default = []Group{
	{
		Hosts:  []string{"i.ytimg.com", "i1.ytimg.com", "i2.ytimg.com", "i3.ytimg.com", "i4.ytimg.com", "i9.ytimg.com"},
		Donors: []string{"www.youtube.com", "youtubei.googleapis.com", "www.google.com"},
		Path:   "/vi/dQw4w9WgXcQ/default.jpg",
	},
	{
		// CDN Instagram режется по IP (декабрь 2026), а фронтенд www.instagram.com
		// отдаёт и static-, и scontent-ресурсы по Host
		Hosts:  []string{"scontent.cdninstagram.com", "static.cdninstagram.com"}, // первый отвечает 204 на "/"
		Donors: []string{"www.instagram.com", "i.instagram.com"},
		Path:   "/",
		Domain: "cdninstagram.com",
	},
}

// Result – итог проверки одного домена.
type Result struct {
	Host, OwnIP, Pin string
	Blocked          bool
	Err              string
}

// Check проверяет домены групп и подбирает рабочий адрес для тех, что режутся по IP.
// d – путь без обхода (на роутере боевой, без тестовой метки; на ПК мимо VPN).
// prev – прежние подмены: если прежний адрес ещё работает, он остаётся (меньше дёрганий dnsmasq).
func Check(ctx context.Context, d *netx.Dialer, groups []Group, prev map[string]string) (map[string]string, []Result) {
	pins := map[string]string{}
	var res []Result
	for _, g := range groups {
		var donorIP string
		for _, h := range g.Hosts {
			if ip := prev[h]; ip != "" && donorIP == "" {
				if reachable(ctx, d, ip, "www.google.com", "/generate_204") && serves(ctx, d, ip, h, g.Path) {
					donorIP = ip
				}
				break
			}
		}
		for _, h := range g.Hosts {
			r := Result{Host: h}
			ips, err := lookupRaw(ctx, d, h)
			if err != nil || len(ips) == 0 {
				r.Err = "нет адреса"
				if prev[h] != "" { // нет сети – прежнюю подмену не снимаем
					pins[h] = prev[h]
				}
				res = append(res, r)
				continue
			}
			// DNS отдаёт по несколько адресов, и провайдер режет только часть из них.
			// Клиент возьмёт любой, поэтому подмена нужна, если не проходит хоть один.
			r.OwnIP = ips[0]
			if bad := unreachable(ctx, d, ips); bad == "" {
				res = append(res, r)
				continue
			} else {
				r.OwnIP = bad
			}
			r.Blocked = true
			if donorIP == "" {
				donorIP = findDonor(ctx, d, g, h)
			}
			if donorIP == "" {
				r.Err = "рабочего адреса не нашёл"
			} else {
				r.Pin = donorIP
				pins[h] = donorIP
			}
			res = append(res, r)
		}
		// Блокировка по IP плавает: сейчас адрес ответил, через минуту нет. Домены
		// группы живут в одних пулах адресов, поэтому если режется хоть один или
		// подмена уже стояла, подменяем всю группу, пока донор отдаёт контент.
		sticky := false
		for _, h := range g.Hosts {
			if pins[h] != "" || prev[h] != "" {
				sticky = true
			}
		}
		if sticky && donorIP == "" {
			donorIP = findDonor(ctx, d, g, g.Hosts[0])
		}
		if g.Domain != "" && prev[g.Domain] != "" {
			sticky = true
		}
		if sticky && donorIP == "" {
			donorIP = findDonor(ctx, d, g, g.Hosts[0])
		}
		if sticky && donorIP != "" {
			for _, h := range g.Hosts {
				if pins[h] == "" {
					pins[h] = donorIP
				}
			}
			if g.Domain != "" {
				pins[g.Domain] = donorIP
			}
		}
	}
	return pins, res
}

// unreachable проверяет адреса параллельно и возвращает первый недоступный ("" – все рабочие).
func unreachable(ctx context.Context, d *netx.Dialer, ips []string) string {
	ips = ips[:min(len(ips), 8)]
	ok := make([]bool, len(ips))
	var wg sync.WaitGroup
	for i, ip := range ips {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok[i] = reachable(ctx, d, ip, "www.google.com", "/generate_204")
		}()
	}
	wg.Wait()
	for i, ip := range ips {
		if !ok[i] {
			return ip
		}
	}
	return ""
}

// lookupRaw – адреса без учёта уже стоящих подмен.
func lookupRaw(ctx context.Context, d *netx.Dialer, host string) ([]string, error) {
	if netx.PinFor(host) != "" {
		saved := netx.Pins()
		netx.SetPins(nil)
		defer netx.SetPins(saved)
	}
	return d.LookupIPv4(ctx, host)
}

func findDonor(ctx context.Context, d *netx.Dialer, g Group, host string) string {
	if g.Domain != "" {
		host = g.Hosts[0] // для домена целиком проверяем по первому хосту группы
	}
	for _, dn := range g.Donors {
		ips, err := lookupRaw(ctx, d, dn)
		if err != nil {
			continue
		}
		for _, ip := range ips[:min(len(ips), 3)] {
			// донор доступен и отдаёт нужный домен (SNI нейтральный, Host – наш)
			if reachable(ctx, d, ip, "www.google.com", "/generate_204") && serves(ctx, d, ip, host, g.Path) {
				return ip
			}
		}
	}
	return ""
}

// request – HTTPS-запрос к ip с заданным SNI www.google.com и Host. Возвращает код ответа (0 – не дошли).
func request(ctx context.Context, d *netx.Dialer, ip, host, path string) int {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	raw, err := d.DialTCP(ctx, net.JoinHostPort(ip, "443"))
	if err != nil {
		return 0
	}
	defer raw.Close()
	dl, _ := ctx.Deadline()
	_ = raw.SetDeadline(dl)
	// сертификат не проверяем: SNI чужой нарочно, нам важно только, дойдут ли байты
	tc := tls.Client(raw, &tls.Config{ServerName: "www.google.com", InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
	if err := tc.HandshakeContext(ctx); err != nil {
		return 0
	}
	fmt.Fprintf(tc, "GET %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: Mozilla/5.0\r\nConnection: close\r\n\r\n", path, host)
	line, err := bufio.NewReader(tc).ReadString('\n')
	if err != nil {
		return 0
	}
	f := strings.Fields(line)
	if len(f) < 2 {
		return 0
	}
	var code int
	fmt.Sscanf(f[1], "%d", &code)
	return code
}

func reachable(ctx context.Context, d *netx.Dialer, ip, host, path string) bool {
	return request(ctx, d, ip, host, path) != 0
}

func serves(ctx context.Context, d *netx.Dialer, ip, host, path string) bool {
	c := request(ctx, d, ip, host, path)
	return c >= 200 && c < 400
}
