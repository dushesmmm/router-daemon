package sitefix

import (
	"context"
	"net"
	"net/url"
	"os/exec"
	"strings"

	"ztune/internal/netx"
	"ztune/internal/tune"
	"ztune/internal/vpnsites"
)

// Мосты обычной сети и VPN-Wi-Fi (router/vpn.sh).
const (
	lanIf = "br-lan"
	vpnIf = "br-vpn"
	tunIf = "tun-vpn"
)

// New - починка сайтов на роутере.
func New(env *tune.Env, sites *vpnsites.Store) *Fixer {
	f := &Fixer{Sites: sites, Log: env.Log, HasVPN: env.VPNConfigured, Bypass: env.FindBypass}
	f.Proxy, _ = url.Parse(env.Cfg.VPNCheckProxy)
	f.Nets = func(ctx context.Context, host, scope string) []Net {
		direct := Path{Dialer: netx.New(netx.Options{DNSServer: env.Cfg.DNSServer})}
		if !env.VPNConfigured() {
			return []Net{{Path: direct}}
		}
		var out []Net
		if scope != vpnsites.VPN {
			if tunneled(ctx, direct.Dialer, host) {
				out = append(out, Net{Path{Proxy: f.Proxy}, true})
			} else {
				out = append(out, Net{direct, false})
			}
		}
		if scope != vpnsites.LAN {
			// с адреса VPN-подсети запрос проходит через sing-box, как у телефона в этой сети
			if ip, err := netx.FirstIPv4(vpnIf); err == nil {
				out = append(out, Net{Path{Dialer: netx.New(netx.Options{BindIP: ip, DNSServer: env.Cfg.DNSServer})}, false})
			}
		}
		return out
	}
	return f
}

// tunneled - уйдёт ли сайт в VPN у устройства в обычной сети. Запросы самого роутера идут мимо этих
// правил, поэтому спрашиваем у ядра маршрут для чужого адреса, пришедшего из br-lan.
func tunneled(ctx context.Context, d *netx.Dialer, host string) bool {
	ips, err := d.LookupIPv4(ctx, host)
	if err != nil || len(ips) == 0 {
		return false
	}
	lan, err := netx.FirstIPv4(lanIf)
	if err != nil {
		return false
	}
	c := net.ParseIP(lan).To4()
	if c[3] == 77 {
		c[3]++
	} else {
		c[3] = 77
	}
	out, _ := exec.CommandContext(ctx, "ip", "route", "get", ips[0], "from", c.String(), "iif", lanIf).Output()
	return strings.Contains(string(out), "dev "+tunIf)
}
