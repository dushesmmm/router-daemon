package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"ztune/internal/notify"
	"ztune/internal/sitefix"
	"ztune/internal/vpnsites"
)

// siteBot - сайты в боте: прислал ссылку, роутер сам нашёл путь, сеть меняется кнопкой.
// Данные кнопок: «s:<что>:<домен>», где что = all|vpn|lan (пустить через VPN), del, show, near (починить соседей),
// или «s:list».
type siteBot struct {
	store    *vpnsites.Store
	probe    func(ctx context.Context, domain string) (int, error)
	log      func(level, format string, a ...any)
	fix      func(ctx context.Context, link, scope string) (sitefix.Report, error)
	send     func(string)
	near     *sync.Map
	hasVPN   bool
	vpn, lan []string // имена Wi-Fi
}

func (s *siteBot) scope(sc string) string {
	name := func(l []string, def string) string {
		if len(l) == 0 {
			return def
		}
		return "«" + strings.Join(l, "», «") + "»"
	}
	switch sc {
	case vpnsites.VPN:
		return "только " + name(s.vpn, "VPN-Wi-Fi")
	case vpnsites.LAN:
		return "только " + name(s.lan, "обычная сеть") + " и провод"
	}
	return "все сети"
}

func (s *siteBot) handle(ctx context.Context, cmd string, args []string) notify.Reply {
	if cmd == notify.ButtonCmd {
		return s.button(ctx, args[0])
	}
	if len(args) == 0 {
		return s.list()
	}
	link, d, err := findLink(args)
	if err != nil {
		return notify.Text("Не вижу тут ссылки. Пришли адрес сайта, например https://example.com, или /help.")
	}
	s.send("Проверяю " + d + ", это до двух минут.")
	return s.repair(ctx, link)
}

// repair ищет сайту путь и включает его во всех сетях.
func (s *siteBot) repair(ctx context.Context, link string) notify.Reply {
	ctx, cancel := context.WithTimeout(ctx, fixTimeout)
	defer cancel()
	rep, err := s.fix(ctx, link, vpnsites.All)
	if err != nil {
		return notify.Text("Не получилось: " + err.Error())
	}
	note := rep.Text()
	if len(rep.Near) > 0 {
		var n []string
		for _, x := range rep.Near {
			n = append(n, x.Domain)
		}
		note += "\n\nСайт берёт картинки или скрипты ещё отсюда, а эти адреса не открываются: " + strings.Join(n, ", ") + "."
		s.near.Store(rep.Domain, rep.Near)
	}
	r := s.card(rep.Domain, note)
	var top [][]notify.Button
	if data := "s:near:" + rep.Domain; len(rep.Near) > 0 && len(data) <= 64 {
		top = append(top, []notify.Button{{Text: "Починить и их", Data: data}})
	}
	if u := rep.ShareURL(); u != "" {
		r.Buttons = append(r.Buttons, []notify.Button{{Text: "Предложить в общий список (GitHub)", URL: u}})
	}
	r.Buttons = append(top, r.Buttons...)
	return r
}

// fixTimeout - на весь поиск пути: проверки по 12 секунд и до шести стратегий по 8.
const fixTimeout = 3 * time.Minute

// repairNear чинит домены, с которых сайт d берёт картинки и скрипты.
func (s *siteBot) repairNear(ctx context.Context, d string) notify.Reply {
	v, ok := s.near.LoadAndDelete(d)
	if !ok {
		return s.card(d, "Список устарел, пришли ссылку на сайт ещё раз.")
	}
	var done []string
	for _, n := range v.([]sitefix.Near) {
		c, cancel := context.WithTimeout(ctx, fixTimeout)
		rep, err := s.fix(c, n.URL, vpnsites.All)
		cancel()
		if err != nil {
			done = append(done, n.Domain+": не получилось, "+err.Error())
			continue
		}
		done = append(done, rep.Text())
	}
	return s.card(d, strings.Join(done, "\n")+"\n\nОбнови страницу сайта.")
}

// findLink ищет ссылку среди слов: «Поделиться» присылает её вместе с заголовком страницы.
func findLink(words []string) (link, domain string, err error) {
	for _, w := range words {
		if strings.Contains(w, "://") {
			domain, err = vpnsites.Domain(w)
			return w, domain, err
		}
	}
	for _, w := range words {
		if domain, err = vpnsites.Domain(w); err == nil {
			return w, domain, nil
		}
	}
	return "", "", err
}

func (s *siteBot) button(ctx context.Context, data string) notify.Reply {
	if data == "s:list" {
		return s.list()
	}
	p := strings.SplitN(data, ":", 3)
	if len(p) != 3 || p[0] != "s" {
		return notify.Text("Кнопка устарела. Пришли ссылку ещё раз.")
	}
	what, d := p[1], p[2]
	if what == "near" {
		return s.repairNear(ctx, d)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	switch what {
	case "show":
		return s.card(d, "")
	case "del":
		if err := s.store.Remove(ctx, d); err != nil {
			return s.card(d, "Не убрал: "+err.Error())
		}
		if err := s.store.RemoveBypass(d); err != nil {
			return s.card(d, "Не убрал из обхода: "+err.Error())
		}
		s.log("info", "сайт %s убран из списка (бот)", d)
		return s.card(d, d+" убран из списка.")
	}
	if !s.hasVPN {
		return s.card(d, "VPN на роутере не настроен.")
	}
	if err := s.store.Set(ctx, d, what); err != nil {
		return s.card(d, "Не получилось: "+err.Error())
	}
	s.log("info", "через VPN добавлен сайт %s (%s, бот)", d, what)
	note := "Готово, "
	if code, err := s.probe(ctx, d); err != nil {
		note += "маршрут настроен, но сам сайт через VPN не ответил: " + err.Error()
	} else {
		note += fmt.Sprintf("сайт через VPN отвечает (код %d). Если он был открыт, обнови страницу, иногда нужно подождать минуту.", code)
	}
	return s.card(d, note)
}

// card - сайт, где он сейчас идёт через VPN, и кнопки.
func (s *siteBot) card(d, note string) notify.Reply {
	if len("s:show:"+d) > 64 {
		return notify.Text("Слишком длинный адрес для кнопок, добавь его в админке: раздел «VPN».")
	}
	l, err := s.store.List()
	if err != nil {
		return notify.Text("Не прочитал список: " + err.Error())
	}
	now := ""
	for _, x := range l {
		if x.Domain == d {
			now = x.Scope
		}
	}
	bypass := slices.ContainsFunc(s.store.Bypass(), func(x vpnsites.Site) bool { return x.Domain == d })
	text := d + "\nСвоего правила нет."
	switch {
	case now != "":
		text = d + "\nЧерез VPN: " + s.scope(now) + "."
	case bypass:
		text = d + "\nЧерез обход, без VPN, во всех сетях."
	}
	if note != "" {
		text += "\n\n" + note
	}
	var rows [][]notify.Button
	for _, sc := range []string{vpnsites.All, vpnsites.VPN, vpnsites.LAN} {
		if sc != now && s.hasVPN {
			rows = append(rows, []notify.Button{{Text: "Через VPN: " + s.scope(sc), Data: "s:" + sc + ":" + d}})
		}
	}
	if now != "" || bypass {
		rows = append(rows, []notify.Button{{Text: "Убрать", Data: "s:del:" + d}})
	}
	rows = append(rows, []notify.Button{{Text: "Все мои сайты", Data: "s:list"}})
	return notify.Reply{Text: text, Buttons: rows}
}

func (s *siteBot) list() notify.Reply {
	l, err := s.store.List()
	if err != nil {
		return notify.Text("Не прочитал список: " + err.Error())
	}
	by := s.store.Bypass()
	if len(l)+len(by) == 0 {
		return notify.Text("Своих сайтов пока нет. Пришли ссылку на сайт, который не открывается.")
	}
	r := notify.Reply{Text: "Твои сайты. Нажми, чтобы поменять сеть или убрать. Новый - просто пришли ссылку."}
	for i, x := range append(l, by...) {
		how := "обход"
		if i < len(l) {
			how = "VPN, " + s.scope(x.Scope)
		}
		data := "s:show:" + x.Domain
		if len(data) > 64 || len(r.Buttons) == 90 { // ограничения Telegram, остальное видно в админке
			continue
		}
		r.Buttons = append(r.Buttons, []notify.Button{{Text: x.Domain + " - " + how, Data: data}})
	}
	return r
}
