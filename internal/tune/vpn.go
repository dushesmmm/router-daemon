package tune

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// VPNHealth – что сторож знает о туннеле VPN-подсети.
type VPNHealth struct {
	Enabled    bool      `json:"enabled"`
	OK         bool      `json:"ok"`
	IP         string    `json:"ip,omitempty"` // выходной IP по последней удачной проверке
	Colo       string    `json:"colo,omitempty"`
	Checked    time.Time `json:"checked"`
	Since      time.Time `json:"since"` // с какого момента текущее состояние
	RTT        string    `json:"rtt,omitempty"`
	FailsInRow int       `json:"fails_in_row"`
	Detail     string    `json:"detail,omitempty"`
}

// VPNConfigured – включена ли VPN-подсеть на этом роутере (есть vpn.env).
func (e *Env) VPNConfigured() bool {
	if e.Cfg.VPNEnv == "" || e.Cfg.VPNCheckProxy == "" {
		return false
	}
	_, err := os.Stat(e.Cfg.VPNEnv)
	return err == nil
}

// CheckVPN проверяет туннель: HTTPS к 1.1.1.1 через вход sing-box, который ведёт только в VPN.
// Ответ cdn-cgi/trace заодно даёт выходной IP. Уведомляет при смене состояния
// (падение – после двух провалов подряд) и при смене выходного IP.
func (e *Env) CheckVPN(ctx context.Context) VPNHealth {
	if !e.VPNConfigured() {
		e.State.mu.Lock()
		e.State.VPN = VPNHealth{}
		e.State.mu.Unlock()
		return VPNHealth{}
	}
	ip, colo, rtt, err := traceVia(ctx, e.Cfg.VPNCheckProxy)

	e.State.mu.Lock()
	prev := e.State.VPN
	h := prev
	h.Enabled, h.Checked = true, time.Now()
	var msg string
	switch {
	case err == nil:
		h.OK, h.FailsInRow, h.Detail, h.RTT, h.Colo = true, 0, "", rtt.Round(time.Millisecond).String(), colo
		if !prev.OK {
			h.Since = time.Now()
			if !prev.Checked.IsZero() {
				msg = fmt.Sprintf("VPN снова работает (выход %s)", ip)
			}
		} else if prev.IP != "" && prev.IP != ip {
			msg = fmt.Sprintf("VPN: сменился выходной IP %s → %s", prev.IP, ip)
		}
		h.IP = ip
	case errors.Is(err, syscall.ECONNREFUSED):
		// старый конфиг sing-box без входа для проверки: это не падение VPN
		h.OK, h.Detail = prev.OK, "нет входа для проверки 127.0.0.1:2081, обнови конфиг: sh /etc/ztune/vpn.sh lists"
	default:
		h.FailsInRow++
		h.Detail = firstLine(err.Error())
		if h.FailsInRow >= 2 && prev.OK {
			h.OK, h.Since = false, time.Now()
			msg = "VPN не отвечает: заблокированное на VPN-Wi-Fi не открывается. " + h.Detail
		}
	}
	e.State.VPN = h
	e.State.mu.Unlock()
	if !errors.Is(err, syscall.ECONNREFUSED) {
		if err := webVia(ctx, h.OK); err != nil {
			e.Log("warn", "сайты Cloudflare и Vercel: путь не переключился: %v", err)
		}
	}
	if msg != "" {
		level := "info"
		if !h.OK {
			level = "warn"
		}
		e.Log(level, "%s", msg)
		e.notify("%s", msg)
	}
	return h
}

// webSelector - переключатель sing-box (outbound «web» в router/vpn.sh): через что идут сайты
// Cloudflare и Vercel.
const webSelector = "http://127.0.0.1:9095/proxies/web"

// webVia пускает сайты Cloudflare и Vercel через VPN, а если он лёг, напрямую: часть из них
// открывается и так. Старый конфиг sing-box без переключателя - не ошибка.
func webVia(ctx context.Context, vpnOK bool) error {
	via := "direct"
	if vpnOK {
		via = "vpn"
	}
	cl := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, webSelector, strings.NewReader(`{"name":"`+via+`"}`))
	if err != nil {
		return err
	}
	resp, err := cl.Do(req)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// traceVia делает GET https://1.1.1.1/cdn-cgi/trace через прокси и достаёт ip= и colo=.
func traceVia(ctx context.Context, proxy string) (ip, colo string, rtt time.Duration, err error) {
	pu, err := url.Parse(proxy)
	if err != nil {
		return "", "", 0, err
	}
	cl := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: true}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://1.1.1.1/cdn-cgi/trace", nil)
	start := time.Now()
	resp, err := cl.Do(req)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if err != nil {
		return "", "", 0, err
	}
	rtt = time.Since(start)
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "ip="); ok {
			ip = strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(l, "colo="); ok {
			colo = strings.TrimSpace(v)
		}
	}
	if ip == "" {
		return "", "", rtt, fmt.Errorf("ответ без ip= (HTTP %d)", resp.StatusCode)
	}
	return ip, colo, rtt, nil
}
