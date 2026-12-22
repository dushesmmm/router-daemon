package main

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"ztune/internal/config"
	"ztune/internal/engine"
	"ztune/internal/netx"
	"ztune/internal/notify"
	"ztune/internal/probe"
	"ztune/internal/strategy"
	"ztune/internal/tune"
)

// tgBot – Telegram-бот из конфига (nil, если не настроен); демон принимает через него команды.
var tgBot *notify.Telegram

// buildEnv собирает окружение подборщика под платформу.
// Роутер (Linux): тестовый nfqws2 + метка, боевой движок через procd.
// ПК (Windows): тестовый winws2 + диапазон портов и привязка к физическому интерфейсу, боевого нет.
func buildEnv(c config.Config, st *tune.State) (*tune.Env, error) {
	env := &tune.Env{Cfg: c, State: st}
	netx.SetPins(st.Snapshot().Pins) // подмены с прошлого запуска, пока не проверили заново
	proxy := ""
	if (&tune.Env{Cfg: c}).VPNConfigured() {
		proxy = c.VPNCheckProxy // напрямую api.telegram.org у многих провайдеров режется
	}
	if tg := notify.New(c.NotifyToken, c.NotifyChat, proxy); tg != nil {
		tgBot = tg
		env.Notify = func(s string) {
			go func() {
				if err := tg.Send(s); err != nil {
					fmt.Printf("%s [warn] бот: сообщение не ушло: %v\n", time.Now().Format("2006-01-02 15:04:05"), err)
				}
			}()
		}
	}
	if runtime.GOOS == "windows" {
		bind := ""
		if c.WinBindIface != "" {
			ip, err := netx.FirstIPv4(c.WinBindIface)
			if err != nil {
				return nil, fmt.Errorf("win_bind_iface: %w", err)
			}
			bind = ip
		}
		dns := c.DNSServer
		if dns == "" {
			// Happ и подобные закрывают порт 53 мимо туннеля, поэтому DNS по HTTPS
			dns = "https://1.1.1.1/dns-query"
		}
		env.Test = probe.NewProber(netx.New(netx.Options{BindIP: bind, PortLo: c.WinPortLo, PortHi: c.WinPortHi, DNSServer: dns}))
		env.StartTest = func(s strategy.Strategy) (engine.Tester, error) { return engine.StartTestWindows(c, s) }
		return env, nil
	}
	if c.NoTCPTimestamps {
		// собственные соединения роутера (пробы) идут без timestamps, как у Windows-клиента;
		// у транзитного трафика LAN timestamps срезают правила nftables (engine.Ruleset)
		strategy.NoTimestamps = true
		if err := os.WriteFile("/proc/sys/net/ipv4/tcp_timestamps", []byte("0"), 0o644); err != nil {
			env.Log("warn", "не выключил tcp_timestamps: %v", err)
		}
	}
	env.Test = probe.NewProber(netx.New(netx.Options{Mark: c.TestMark, DNSServer: c.DNSServer}))
	env.Prod = probe.NewProber(netx.New(netx.Options{DNSServer: c.DNSServer}))
	env.StartTest = func(s strategy.Strategy) (engine.Tester, error) { return engine.StartTestLinux(c, s) }
	env.ApplyProd = func(p engine.Profiles) (func() error, error) {
		args, err := engine.ProdArgs(c, p)
		if err != nil {
			return nil, err
		}
		if err := engine.DryRun(c, args); err != nil {
			return nil, err
		}
		prev, err := engine.WriteProd(c, args)
		if err != nil {
			return nil, err
		}
		if err := engine.RestartProd(); err != nil {
			_ = engine.RestoreProd(c, prev)
			_ = engine.RestartProd()
			return nil, err
		}
		return func() error {
			if err := engine.RestoreProd(c, prev); err != nil {
				return err
			}
			return engine.RestartProd()
		}, nil
	}
	return env, nil
}
