package sitefix

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"ztune/internal/netx"
	"ztune/internal/tune"
	"ztune/internal/vpnsites"
)

// Каким путём сайт открылся.
const (
	WayAsIs   = "asis"   // открывается и без нас
	WayBypass = "bypass" // помог обход
	WayVPN    = "vpn"    // помог только VPN
	WayNone   = "none"   // не открылся никак
)

// Near - домен, с которого страница берёт картинки или скрипты и который не открывается.
type Near struct {
	Domain string `json:"domain"`
	URL    string `json:"url"`
}

// Report - что нашли и что сделали.
type Report struct {
	Domain  string `json:"domain"`
	Way     string `json:"way"`
	Scope   string `json:"scope"`
	Stage   string `json:"stage,omitempty"` // на чём ломалось до починки
	Code    int    `json:"code,omitempty"`  // код ответа до починки
	Captcha bool   `json:"captcha,omitempty"`
	NoVPN   bool   `json:"no_vpn,omitempty"` // VPN не настроен, его не пробовали
	Busy    bool   `json:"busy,omitempty"`   // обход не проверяли: идёт подбор
	Near    []Near `json:"near,omitempty"`
}

// Fixer чинит сайты по одному.
type Fixer struct {
	mu     sync.Mutex
	Sites  *vpnsites.Store
	Log    func(level, format string, a ...any)
	HasVPN func() bool
	// Nets - пути, которыми к сайту ходят устройства выбранной сети (all, vpn, lan).
	Nets func(ctx context.Context, host, scope string) []Net
	// Bypass ищет стратегию, с которой try проходит (tune.Env.FindBypass).
	Bypass func(ctx context.Context, try func(context.Context, *netx.Dialer) bool) (string, error)
	Proxy  *url.URL // вход sing-box, который ведёт только в VPN
}

// Net - путь одной домашней сети.
type Net struct {
	Path
	Tunnel bool // сайт уже идёт в VPN, обход ему не поможет
}

const (
	pageTimeout = 12 * time.Second
	tryTimeout  = 8 * time.Second
	maxNear     = 12
)

// Fix проверяет сайт из ссылки, находит рабочий путь и включает его для сети scope.
func (f *Fixer) Fix(ctx context.Context, link, scope string) (Report, error) {
	d, err := vpnsites.Domain(link)
	if err != nil {
		return Report{}, err
	}
	if scope != vpnsites.All && scope != vpnsites.VPN && scope != vpnsites.LAN {
		return Report{}, errors.New("неизвестная сеть")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	u := pageURL(link, d)
	host := hostOf(u)
	r := Report{Domain: d, Scope: scope, Way: WayAsIs}
	page, bad := f.asIs(ctx, host, u, scope)
	if page.Stage == StageDNS && host == d { // бывает, что адрес есть только у www
		if p2, b2 := f.asIs(ctx, "www."+d, "https://www."+d+"/", scope); p2.Stage != StageDNS {
			u, host, page, bad = "https://www."+d+"/", "www."+d, p2, b2
		}
	}
	if len(bad) > 0 {
		r.Stage, r.Code = page.Stage, page.Code
		page = f.repair(ctx, &r, u, host, bad)
	}
	r.Captcha = page.Captcha
	if r.Stage == "" {
		r.Code = page.Code
	}
	if r.Way != WayNone {
		r.Near = f.near(ctx, page, scope)
	}
	return r, nil
}

// repair пробует обход, потом VPN, и включает то, что помогло.
func (f *Fixer) repair(ctx context.Context, r *Report, u, host string, bad []Net) Result {
	direct := false
	for _, n := range bad {
		direct = direct || !n.Tunnel
	}
	// обход помогает, только когда до сервера дошли, а связь рвут по имени или вешают
	if direct && (r.Stage == StageTLS || r.Stage == StageFreeze) {
		cat, err := f.Bypass(ctx, func(ctx context.Context, d *netx.Dialer) bool {
			return twice(ctx, Path{Dialer: d}, u, tryTimeout).OK()
		})
		r.Busy = errors.Is(err, tune.ErrBusy)
		if cat != "" {
			if err := f.Sites.AddBypass(r.Domain, cat); err != nil {
				f.Log("error", "сайт %s: обход подошёл, но список не записался: %v", r.Domain, err)
			} else {
				time.Sleep(time.Second) // nfqws2 перечитывает список при первом же пакете после изменения
				if page, still := f.asIs(ctx, host, u, r.Scope); len(still) == 0 {
					r.Way = WayBypass
					f.Log("info", "сайт %s открыт через обход (стратегия %s)", r.Domain, cat)
					return page
				}
				_ = f.Sites.RemoveBypass(r.Domain)
			}
		}
	}
	r.Way = WayNone
	if !f.HasVPN() {
		r.NoVPN = true
		return Result{}
	}
	page := twice(ctx, Path{Proxy: f.Proxy}, u, pageTimeout)
	if !page.OK() {
		return page
	}
	if err := f.Sites.Set(ctx, r.Domain, r.Scope); err != nil {
		f.Log("error", "сайт %s: через VPN открывается, но маршрут не настроился: %v", r.Domain, err)
		return Result{}
	}
	r.Way = WayVPN
	f.Log("info", "сайт %s пущен через VPN (%s)", r.Domain, r.Scope)
	return page
}

// asIs открывает страницу так, как её открывают устройства, и возвращает сети, где она сломана.
// Результат - первый сломанный, а если всё хорошо, любой.
func (f *Fixer) asIs(ctx context.Context, host, u, scope string) (Result, []Net) {
	nets := f.Nets(ctx, host, scope)
	res := make([]Result, len(nets))
	var wg sync.WaitGroup
	for i, n := range nets {
		wg.Add(1)
		go func() { defer wg.Done(); res[i] = twice(ctx, n.Path, u, pageTimeout) }()
	}
	wg.Wait()
	var page Result
	var bad []Net
	for i, x := range res {
		if !x.OK() {
			if len(bad) == 0 {
				page = x
			}
			bad = append(bad, nets[i])
		} else if len(bad) == 0 {
			page = x
		}
	}
	return page, bad
}

// twice открывает страницу дважды: блокировки плавают, одна удача ничего не значит.
func twice(ctx context.Context, p Path, u string, timeout time.Duration) Result {
	var a, b Result
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); a = Check(ctx, p, u, timeout) }()
	b = Check(ctx, p, u, timeout)
	wg.Wait()
	if !a.OK() {
		return a
	}
	return b
}

// near ищет недоступные домены, с которых страница берёт картинки, стили и скрипты.
func (f *Fixer) near(ctx context.Context, page Result, scope string) []Near {
	as := Assets(page.Body, page.URL, maxNear)
	broken := make([]bool, len(as))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, u := range as {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			for _, n := range f.Nets(ctx, u.Hostname(), scope) {
				c := Check(ctx, n.Path, u.String(), tryTimeout)
				if unreachable(c) { // разовый сбой не считается
					c = Check(ctx, n.Path, u.String(), tryTimeout)
				}
				broken[i] = broken[i] || unreachable(c)
			}
		}()
	}
	wg.Wait()
	var out []Near
	seen := map[string]bool{}
	for i, u := range as {
		if d, err := vpnsites.Domain(u.Hostname()); err == nil && broken[i] && !seen[d] {
			seen[d] = true
			out = append(out, Near{d, u.String()})
		}
	}
	return out
}

// unreachable - до домена не достучаться. Отказ на прямую ссылку и мёртвое имя блокировкой не считаем.
func unreachable(r Result) bool {
	return r.Stage == StageTCP || r.Stage == StageTLS || r.Stage == StageFreeze
}

// pageURL - что открывать: страница из ссылки, а если дали голый домен, корень сайта.
func pageURL(link, domain string) string {
	s := strings.TrimSpace(link)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "https://" + domain + "/"
	}
	u.Scheme, u.Host, u.User, u.Fragment = "https", strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), nil, ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Hostname()
}
