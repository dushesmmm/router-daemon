package vpnsites

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"ztune/internal/config"
)

// Сайт «через VPN» в обычной сети уходит в туннель, потому что dnsmasq отдаёт вместо его адреса служебный
// (198.18.x.x). Браузер со своим DNS или со старым адресом в памяти идёт на настоящий адрес, мимо туннеля.
// Поэтому настоящие адреса сайтов тоже заворачиваются: по маршруту на адрес в таблице webTable, а что именно
// вести в VPN, sing-box решает по имени сайта (соседи на том же адресе идут напрямую).

const (
	webTable  = "121" // WEBTABLE в router/vpn.sh, действует только для трафика из lan
	tunDev    = "tun-vpn"
	addrTTL   = 24 * time.Hour // адреса CDN меняются, браузер может держать прежний
	maxPerDom = 16
)

// Router держит маршруты на адреса сайтов.
type Router struct {
	Sites *Store
	File  string // какие маршруты поставили мы (в ОЗУ: после перезагрузки их и так нет)
	// Resolve - адреса домена у DNS, которыми пользуются браузеры, мимо dnsmasq.
	Resolve func(ctx context.Context, host string) []string
	Run     func(args ...string) error // ip route ...

	mu   sync.Mutex
	seen map[string]map[string]time.Time // домен → адрес → когда видели
}

// IPRoute - Run для роутера.
func IPRoute(args ...string) error {
	return exec.Command("ip", append([]string{"route"}, args...)...).Run()
}

// Sync приводит маршруты в соответствие со списком сайтов. sing-box при перезапуске
// теряет маршруты вместе с tun, поэтому они ставятся заново при каждом вызове.
func (r *Router) Sync(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sites, err := r.Sites.List()
	if err != nil {
		return
	}
	if r.seen == nil {
		r.seen = map[string]map[string]time.Time{}
	}
	now := time.Now()
	keep := map[string]bool{}
	want := map[string]bool{}
	for _, s := range sites {
		if s.Scope == VPN {
			continue // в VPN-Wi-Fi в туннель и так идёт всё
		}
		keep[s.Domain] = true
		m := r.seen[s.Domain]
		if m == nil {
			m = map[string]time.Time{}
			r.seen[s.Domain] = m
		}
		for _, h := range []string{s.Domain, "www." + s.Domain} {
			for _, ip := range r.Resolve(ctx, h) {
				if _, old := m[ip]; public(ip) && (old || len(m) < maxPerDom) {
					m[ip] = now
				}
			}
		}
		for ip, at := range m {
			if now.Sub(at) > addrTTL {
				delete(m, ip)
				continue
			}
			want[ip] = true
		}
	}
	for d := range r.seen {
		if !keep[d] {
			delete(r.seen, d)
		}
	}
	b, _ := os.ReadFile(r.File)
	have := strings.Fields(string(b))
	for _, ip := range have {
		if !want[ip] {
			_ = r.Run("del", ip, "dev", tunDev, "table", webTable)
		}
	}
	var set []string
	for ip := range want {
		if r.Run("replace", ip, "dev", tunDev, "table", webTable) == nil { // нет tun - VPN выключен
			set = append(set, ip)
		}
	}
	slices.Sort(set)
	if !slices.Equal(set, have) {
		_ = config.WriteFileAtomic(r.File, []byte(strings.Join(set, "\n")+"\n"), 0o644)
	}
}

// public - обычный адрес в интернете: заглушки провайдера и служебные адреса dnsmasq заворачивать нельзя.
func public(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("198.18.0.0/15").Contains(a)
}
