package netx

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// doh – DNS через HTTPS (JSON-формат: Cloudflare, Google).
// Нужен на ПК: VPN-клиенты закрывают порт 53 мимо туннеля, а 443 оставляют.
// Сам запрос идёт тем же путём, что и пробы (привязка к интерфейсу, метка).
type doh struct {
	url string
	hc  *http.Client

	mu    sync.Mutex
	cache map[string]dohEntry
}

type dohEntry struct {
	ips []string
	exp time.Time
}

func newDoH(u string, d *Dialer) *doh {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// адрес DoH-сервера должен быть IP, иначе резолвить его было бы нечем
			return d.base(0).DialContext(ctx, "tcp4", addr)
		},
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: 6 * time.Second,
		MaxIdleConns:        4,
		IdleConnTimeout:     60 * time.Second,
	}
	return &doh{url: u, hc: &http.Client{Transport: tr, Timeout: 8 * time.Second}, cache: map[string]dohEntry{}}
}

// LookupVia резолвит host через DoH-сервер u (JSON-формат, адрес сервера - IP), минуя подмены.
// Нужен, когда DNS провайдера отдаёт адреса CDN, которые режутся по IP, а другой резолвер
// получает от CDN другие узлы (Akamai отвечает по месту резолвера).
func (d *Dialer) LookupVia(ctx context.Context, u, host string) ([]string, error) {
	d.mu.Lock()
	if d.via == nil {
		d.via = map[string]*doh{}
	}
	x := d.via[u]
	if x == nil {
		x = newDoH(u, d)
		d.via[u] = x
	}
	d.mu.Unlock()
	return x.lookup(ctx, host)
}

func (x *doh) lookup(ctx context.Context, host string) ([]string, error) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	x.mu.Lock()
	if e, ok := x.cache[host]; ok && time.Now().Before(e.exp) {
		x.mu.Unlock()
		return e.ips, nil
	}
	x.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, x.url+"?name="+url.QueryEscape(host)+"&type=A", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := x.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("doh %s: %s", host, resp.Status)
	}
	var r struct {
		Status int
		Answer []struct {
			Type int    `json:"type"`
			TTL  int    `json:"TTL"`
			Data string `json:"data"`
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	var ips []string
	ttl := 300
	for _, a := range r.Answer {
		if a.Type == 1 && net.ParseIP(a.Data) != nil {
			ips = append(ips, a.Data)
			ttl = min(ttl, max(a.TTL, 30))
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%s: нет IPv4 (status %d)", host, r.Status)
	}
	x.mu.Lock()
	x.cache[host] = dohEntry{ips, time.Now().Add(time.Duration(ttl) * time.Second)}
	x.mu.Unlock()
	return ips, nil
}
