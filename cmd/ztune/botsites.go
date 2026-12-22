package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ztune/internal/notify"
	"ztune/internal/vpnsites"
)

// siteBot - свои сайты через VPN в боте: прислал ссылку, выбрал кнопкой Wi-Fi.
// Данные кнопок: «s:<что>:<домен>», где что = all|vpn|lan|del|show, или «s:list».
type siteBot struct {
	store    *vpnsites.Store
	probe    func(ctx context.Context, domain string) (int, error)
	log      func(level, format string, a ...any)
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
	d, err := findDomain(args)
	if err != nil {
		return notify.Text("Не вижу тут ссылки. Пришли адрес сайта, например https://example.com, или /help.")
	}
	return s.card(d, "")
}

// findDomain ищет ссылку среди слов: «Поделиться» присылает её вместе с заголовком страницы.
func findDomain(words []string) (string, error) {
	for _, w := range words {
		if strings.Contains(w, "://") {
			return vpnsites.Domain(w)
		}
	}
	var err error
	for _, w := range words {
		var d string
		if d, err = vpnsites.Domain(w); err == nil {
			return d, nil
		}
	}
	return "", err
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
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	switch what {
	case "show":
		return s.card(d, "")
	case "del":
		if err := s.store.Remove(ctx, d); err != nil {
			return s.card(d, "Не убрал: "+err.Error())
		}
		s.log("info", "сайт %s больше не идёт через VPN (бот)", d)
		return s.card(d, d+" убран из списка.")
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
	text := d + "\nСвоего правила нет. Где пускать через VPN?"
	if now != "" {
		text = d + "\nЧерез VPN: " + s.scope(now) + "."
	}
	if note != "" {
		text += "\n\n" + note
	}
	var rows [][]notify.Button
	for _, sc := range []string{vpnsites.All, vpnsites.VPN, vpnsites.LAN} {
		if sc != now {
			rows = append(rows, []notify.Button{{Text: upperFirst(s.scope(sc)), Data: "s:" + sc + ":" + d}})
		}
	}
	if now != "" {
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
	if len(l) == 0 {
		return notify.Text("Своих сайтов пока нет. Пришли ссылку на сайт, который не открывается.")
	}
	r := notify.Reply{Text: "Твои сайты через VPN. Нажми, чтобы поменять сеть или убрать. Новый - просто пришли ссылку."}
	for _, x := range l {
		data := "s:show:" + x.Domain
		if len(data) > 64 || len(r.Buttons) == 90 { // ограничения Telegram, остальное видно в админке
			continue
		}
		r.Buttons = append(r.Buttons, []notify.Button{{Text: x.Domain + " - " + s.scope(x.Scope), Data: data}})
	}
	return r
}

func upperFirst(s string) string {
	r := []rune(s)
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}
