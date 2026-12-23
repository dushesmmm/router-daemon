// Package vpnsites - свои сайты через VPN: список из админки, который router/vpn.sh
// превращает в правила sing-box и записи dnsmasq.
package vpnsites

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"ztune/internal/config"
)

// Где сайт идёт через VPN.
const (
	All = "all" // во всех сетях
	VPN = "vpn" // только в VPN-Wi-Fi
	LAN = "lan" // только в обычной сети
)

// Site - одна строка списка.
type Site struct {
	Domain string `json:"domain"`
	Scope  string `json:"scope"`
}

// Store - файл vpn-sites.txt («домен сеть» в строке) и скрипт, который его применяет.
type Store struct {
	Path   string
	Script string
	bypass string // bypass-sites.txt («домен категория»)
	lists  string // каталог хостлистов nfqws2
	mu     sync.Mutex
	kick   chan struct{}
}

// Changed - сигнал, что список сайтов поменялся.
func (s *Store) Changed() <-chan struct{} { return s.kick }

// New - список в каталоге состояния ztune.
func New(stateDir, listDir string) *Store {
	return &Store{Path: filepath.Join(stateDir, "vpn-sites.txt"), Script: filepath.Join(stateDir, "vpn.sh"),
		bypass: filepath.Join(stateDir, bypassFile), lists: listDir, kick: make(chan struct{}, 1)}
}

// домен из двух и более частей; зона не из одних цифр, поэтому IP сюда не проходит
var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])$`)

// Domain достаёт домен из ссылки или голого имени. Поддомены захватываются сами, поэтому www. убирается.
func Domain(link string) (string, error) {
	s := strings.TrimSpace(link)
	if s == "" {
		return "", errors.New("вставь ссылку или домен")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", errors.New("не похоже на ссылку")
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if net.ParseIP(h) != nil {
		return "", errors.New("нужен домен, по IP сайт не добавить")
	}
	if t := strings.TrimPrefix(h, "www."); strings.Contains(t, ".") {
		h = t
	}
	if len(h) > 253 || !domainRe.MatchString(h) {
		return "", fmt.Errorf("не похоже на домен: %q", h)
	}
	return h, nil
}

// List - текущий список. Битые строки пропускаются.
func (s *Store) List() ([]Site, error) {
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return []Site{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Site{}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && domainRe.MatchString(f[0]) && validScope(f[1]) {
			out = append(out, Site{f[0], f[1]})
		}
	}
	return out, nil
}

func validScope(s string) bool { return s == All || s == VPN || s == LAN }

// Set добавляет сайт или меняет ему сеть.
func (s *Store) Set(ctx context.Context, domain, scope string) error {
	if !domainRe.MatchString(domain) || !validScope(scope) {
		return errors.New("неверный домен или сеть")
	}
	if err := s.RemoveBypass(domain); err != nil { // правило у сайта одно
		return err
	}
	return s.change(ctx, func(l []Site) []Site {
		for i := range l {
			if l[i].Domain == domain {
				l[i].Scope = scope
				return l
			}
		}
		return append(l, Site{domain, scope})
	})
}

// Remove убирает сайт.
func (s *Store) Remove(ctx context.Context, domain string) error {
	return s.change(ctx, func(l []Site) []Site {
		var out []Site
		for _, x := range l {
			if x.Domain != domain {
				out = append(out, x)
			}
		}
		return out
	})
}

// change пишет список и применяет его; если скрипт не справился, возвращает прежний список.
func (s *Store) change(ctx context.Context, f func([]Site) []Site) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, err := s.List()
	if err != nil {
		return err
	}
	old := render(prev)
	if err := config.WriteFileAtomic(s.Path, render(f(append([]Site{}, prev...))), 0o644); err != nil {
		return err
	}
	if err := s.apply(ctx); err != nil {
		_ = config.WriteFileAtomic(s.Path, old, 0o644)
		_ = s.apply(ctx)
		return err
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return nil
}

func render(l []Site) []byte {
	var b strings.Builder
	for _, x := range l {
		b.WriteString(x.Domain + " " + x.Scope + "\n")
	}
	return []byte(b.String())
}

func (s *Store) apply(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "sh", s.Script, "sites").CombinedOutput()
	if err == nil {
		return nil
	}
	t := strings.TrimSpace(string(out))
	if strings.Contains(t, "использование:") {
		return errors.New("на роутере старый vpn.sh, нужен deploy (git pull и router/deploy.ps1)")
	}
	return fmt.Errorf("vpn.sh sites: %v: %s", err, t)
}

// Probe открывает сайт через VPN и возвращает код ответа.
func Probe(ctx context.Context, proxy, domain string) (int, error) {
	pu, err := url.Parse(proxy)
	if err != nil {
		return 0, err
	}
	cl := &http.Client{Timeout: 12 * time.Second,
		Transport:     &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+domain+"/", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36")
	resp, err := cl.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// SSIDs - имена Wi-Fi в VPN-подсети и в обычной сети, чтобы в админке были понятные названия.
func SSIDs() (vpn, lan []string) {
	out, _ := exec.Command("uci", "-q", "show", "wireless").Output()
	return parseSSIDs(string(out))
}

func parseSSIDs(s string) (vpn, lan []string) {
	ssid, network := map[string]string{}, map[string]string{}
	var order []string
	for _, l := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		p := strings.Split(k, ".")
		if !ok || len(p) != 3 {
			continue
		}
		v = strings.ReplaceAll(strings.Trim(v, "'"), `'\''`, "'")
		switch p[2] {
		case "ssid":
			ssid[p[1]] = v
			order = append(order, p[1])
		case "network":
			network[p[1]] = v
		}
	}
	for _, sec := range order {
		switch network[sec] {
		case "vpnlan":
			vpn = append(vpn, ssid[sec])
		case "lan":
			lan = append(lan, ssid[sec])
		}
	}
	return vpn, lan
}
