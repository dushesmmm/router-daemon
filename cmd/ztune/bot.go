package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ztune/internal/config"
	"ztune/internal/notify"
	"ztune/internal/sitefix"
	"ztune/internal/sysinfo"
	"ztune/internal/tgrelay"
	"ztune/internal/tune"
	"ztune/internal/vpnsites"
)

var botCommands = []notify.Command{
	{Name: "status", Help: "что работает сейчас"},
	{Name: "check", Help: "проверить всё сейчас"},
	{Name: "tune", Help: "подобрать: /tune discord (20 мин) или /tune для всех"},
	{Name: "rollback", Help: "вернуть прошлую стратегию: /rollback discord"},
	{Name: "site", Help: "твои сайты: список, а починить новый - просто пришли ссылку"},
	{Name: "vpn", Help: "проверить туннель VPN-подсети"},
	{Name: "update", Help: "обновить zapret2, блобы, списки"},
	{Name: "log", Help: "последние события"},
	{Name: "upgrade", Help: "поставить новую версию router-daemon"},
	{Name: "help", Help: "что умеет бот"},
}

type botDeps struct {
	env      *tune.Env
	c        config.Config
	relay    *tgrelay.Relay
	busy     *atomic.Bool
	busyWhat *atomic.Value
	tuneFn   func(cat string, minutes int) string
	update   func()
	upgrade  func()
	send     func(string)
	sys      sysinfo.Sampler
	sites    *vpnsites.Store
	fixer    *sitefix.Fixer
	near     sync.Map // домен → недоступные соседи для кнопки «Починить все»
}

// bg запускает долгую операцию, если ничего другого не идёт.
func (b *botDeps) bg(what string, f func()) string {
	if !b.busy.CompareAndSwap(false, true) {
		return "Уже идёт: " + b.busyWhat.Load().(string) + ". Попробуй позже."
	}
	b.busyWhat.Store(what)
	go func() {
		defer b.busy.Store(false)
		f()
	}()
	return ""
}

func (b *botDeps) handle(ctx context.Context, cmd string, args []string) notify.Reply {
	switch cmd {
	case "site", notify.TextCmd, notify.ButtonCmd:
		s := siteBot{store: b.sites, log: b.env.Log, fix: b.fixer.Fix, send: b.send, near: &b.near, hasVPN: b.env.VPNConfigured(),
			probe: func(ctx context.Context, d string) (int, error) { return vpnsites.Probe(ctx, b.c.VPNCheckProxy, d) }}
		s.vpn, s.lan = vpnsites.SSIDs()
		return s.handle(ctx, cmd, args)
	}
	return notify.Text(b.command(ctx, cmd, args))
}

func (b *botDeps) command(ctx context.Context, cmd string, args []string) string {
	cats := b.c.Categories
	arg := ""
	if len(args) > 0 {
		arg = strings.ToLower(args[0])
	}
	switch cmd {
	case "start", "help":
		var sb strings.Builder
		sb.WriteString("Я router-daemon. Пишу, когда обход переключился или упал, когда лёг VPN, и утром присылаю итог ночного подбора.\n\n")
		for _, c := range botCommands {
			fmt.Fprintf(&sb, "/%s - %s\n", c.Name, c.Help)
		}
		sb.WriteString("\nНе открывается сайт? Пришли ссылку на него, сам найду, как открыть.\n")
		sb.WriteString("\nСервисы: " + strings.Join(cats, ", "))
		return sb.String()
	case "status":
		return b.status()
	case "check":
		if msg := b.bg("проверка из бота", func() {
			b.env.Watch(ctx)
			b.send(b.status())
		}); msg != "" {
			return msg
		}
		return "Проверяю, минуту."
	case "tune":
		if arg != "" && !slices.Contains(cats, arg) {
			return "Не знаю такой сервис. Есть: " + strings.Join(cats, ", ")
		}
		what, min := "ночной подбор по всем", 0
		if arg != "" {
			what, min = "подбор "+arg, 20
		}
		if msg := b.bg(what+" из бота", func() {
			rep := b.tuneFn(arg, min)
			b.send("Подбор закончен.\n" + rep)
		}); msg != "" {
			return msg
		}
		if arg == "" {
			return fmt.Sprintf("Запустил подбор по всем, это до %s. Сеть в это время работает как обычно.", dur(b.c.TuneBudget.Duration))
		}
		return "Подбираю " + arg + ", до 20 минут. Сеть в это время работает как обычно."
	case "rollback":
		if !slices.Contains(cats, arg) {
			return "Напиши, что откатить: /rollback " + strings.Join(cats, "|")
		}
		if !b.busy.CompareAndSwap(false, true) {
			return "Уже идёт: " + b.busyWhat.Load().(string) + ". Попробуй позже."
		}
		b.busyWhat.Store("откат из бота")
		defer b.busy.Store(false)
		c, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		if err := b.env.Rollback(c, arg); err != nil {
			return "Не откатил: " + err.Error()
		}
		return arg + ": вернул прошлую стратегию."
	case "vpn":
		if !b.env.VPNConfigured() {
			return "VPN-подсеть не настроена."
		}
		c, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		h := b.env.CheckVPN(c)
		_ = b.env.State.Save()
		if h.OK {
			return fmt.Sprintf("VPN работает: выход %s (%s), ответ за %s.", h.IP, h.Colo, h.RTT)
		}
		return "VPN не отвечает: " + h.Detail
	case "update":
		if msg := b.bg("обновление из бота", func() {
			b.update()
			b.send("Обновление закончено. Что поменялось, видно в /log.")
		}); msg != "" {
			return msg
		}
		return "Обновляю, пару минут."
	case "upgrade":
		u := b.env.State.Snapshot().Upgrade
		if !u.Available {
			if u.Latest != "" {
				return "Новых версий нет, у тебя " + version + ", последняя " + u.Latest + "."
			}
			return "Новых версий нет, у тебя " + version + "."
		}
		if msg := b.bg("обновление ztune из бота", func() {
			b.upgrade() // при успехе процесс перезапускается и пишет «запущен, версия …»
			b.send("Не обновился, причина в /log.")
		}); msg != "" {
			return msg
		}
		return "Ставлю " + u.Latest + ". Через полминуты придёт «router-daemon запущен» с новой версией."
	case "log":
		ev := b.env.State.Snapshot().Events
		if len(ev) > 15 {
			ev = ev[len(ev)-15:]
		}
		if len(ev) == 0 {
			return "Журнал пуст."
		}
		var sb strings.Builder
		for _, e := range ev {
			mark := ""
			if e.Level != "info" {
				mark = "[" + e.Level + "] "
			}
			fmt.Fprintf(&sb, "%s %s%s\n", e.Time.Format("02.01 15:04"), mark, e.Msg)
		}
		return sb.String()
	}
	return "Не знаю такой команды. /help"
}

func (b *botDeps) status() string {
	d := b.env.State.Snapshot()
	var sb strings.Builder
	row := func(name string, h tune.Health, ok bool, extra string) {
		mark := "нет данных"
		if ok {
			if h.OK {
				mark = "работает"
			} else {
				mark = "НЕ проходит"
			}
		}
		fmt.Fprintf(&sb, "%s: %s%s\n", name, mark, extra)
	}
	for _, c := range b.c.Categories {
		h, ok := d.Health[c]
		extra := ""
		if d.Fallback[c] {
			extra = ", запасной путь"
		}
		if ok && !h.OK && h.Detail != "" {
			extra += " (" + short(h.Detail, 80) + ")"
		}
		row(c, h, ok, extra)
	}
	if h, ok := d.Health["discord-voice"]; ok {
		row("голос discord", h, ok, "")
	}
	if d.VPN.Enabled {
		if d.VPN.OK {
			fmt.Fprintf(&sb, "VPN: работает, выход %s\n", d.VPN.IP)
		} else {
			fmt.Fprintf(&sb, "VPN: НЕ отвечает\n")
		}
	}
	if b.relay != nil {
		s := b.relay.Stats()
		fmt.Fprintf(&sb, "Telegram: соединений %d\n", s.Active)
	}
	if si := b.sys.Read(); si.MemTotal > 0 {
		fmt.Fprintf(&sb, "Роутер: CPU %.0f%%, ОЗУ %d из %d МБ\n", si.CPU, si.MemUsed>>20, si.MemTotal>>20)
	}
	if b.busy.Load() {
		fmt.Fprintf(&sb, "Сейчас идёт: %s\n", b.busyWhat.Load())
	}
	if !d.LastTune.IsZero() {
		fmt.Fprintf(&sb, "Последний подбор: %s", d.LastTune.Format("02.01 15:04"))
	}
	return sb.String()
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func dur(d time.Duration) string {
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h > 0 && m > 0:
		return fmt.Sprintf("%d ч %d мин", h, m)
	case h > 0:
		return fmt.Sprintf("%d ч", h)
	}
	return fmt.Sprintf("%d мин", m)
}
