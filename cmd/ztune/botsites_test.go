package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"ztune/internal/notify"
	"ztune/internal/sitefix"
	"ztune/internal/vpnsites"
)

func TestSiteBot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vpn.sh"), []byte("exit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := vpnsites.New(dir, dir)
	ctx := context.Background()
	if err := st.Set(ctx, "old.com", vpnsites.LAN); err != nil {
		t.Skip("нет sh:", err)
	}
	os.WriteFile(filepath.Join(dir, "general.txt"), nil, 0o644)
	var sent []string
	rep := sitefix.Report{Domain: "example.com", Way: sitefix.WayVPN, Stage: sitefix.StageTCP, Near: []sitefix.Near{{Domain: "cdn.net", URL: "https://cdn.net/a.js"}}}
	var links []string
	s := siteBot{store: st, vpn: []string{"Дом VPN"}, lan: []string{"Дом"}, hasVPN: true, near: &sync.Map{}, log: func(string, string, ...any) {},
		send: func(t string) { sent = append(sent, t) },
		fix: func(ctx context.Context, link, scope string) (sitefix.Report, error) {
			links = append(links, link)
			if strings.Contains(link, "cdn.net") {
				return sitefix.Report{Domain: "cdn.net", Way: sitefix.WayBypass, Stage: sitefix.StageTLS}, st.AddBypass("cdn.net", "discord")
			}
			return rep, st.Set(ctx, rep.Domain, scope)
		},
		probe: func(context.Context, string) (int, error) { return 200, nil }}

	// ссылка вместе с заголовком, как из «Поделиться»: путь находится сам, соседи предлагаются кнопкой
	r := s.handle(ctx, notify.TextCmd, []string{"Node.js", "статья", "https://www.example.com/a?b=1"})
	if !strings.HasPrefix(r.Text, "example.com\nЧерез VPN: все сети") || !strings.Contains(r.Text, "cdn.net") || len(sent) != 1 || links[0] != "https://www.example.com/a?b=1" ||
		len(r.Buttons) != 6 || r.Buttons[0][0].Data != "s:near:example.com" || r.Buttons[1][0].Text != "Через VPN: только «Дом VPN»" || r.Buttons[5][0].URL == "" {
		t.Fatalf("%+v", r)
	}
	if n := s.handle(ctx, notify.ButtonCmd, []string{r.Buttons[0][0].Data}); !strings.Contains(n.Text, "cdn.net открыл через обход") || len(st.Bypass()) != 1 {
		t.Fatalf("%+v", n)
	}
	s.handle(ctx, notify.ButtonCmd, []string{"s:del:cdn.net"})
	if len(st.Bypass()) != 0 {
		t.Fatal("cdn.net остался на обходе")
	}
	r = s.handle(ctx, notify.ButtonCmd, []string{r.Buttons[1][0].Data})
	if !strings.Contains(r.Text, "Через VPN: только «Дом VPN»") || !strings.Contains(r.Text, "200") {
		t.Fatalf("%+v", r)
	}
	if l, _ := st.List(); len(l) != 2 || l[1] != (vpnsites.Site{Domain: "example.com", Scope: vpnsites.VPN}) {
		t.Fatal(l)
	}
	if r = s.handle(ctx, "site", nil); len(r.Buttons) != 2 {
		t.Fatalf("%+v", r)
	}
	s.handle(ctx, notify.ButtonCmd, []string{"s:del:example.com"})
	if l, _ := st.List(); len(l) != 1 {
		t.Fatal(l)
	}
	// мусор ничего не меняет
	for _, d := range []string{"", "s:all", "x:all:a.com", "s:all:a.com;id", "s:bad:a.com"} {
		s.handle(ctx, notify.ButtonCmd, []string{d})
	}
	if l, _ := st.List(); len(l) != 1 {
		t.Fatal(l)
	}
	if r = s.handle(ctx, notify.TextCmd, []string{"привет"}); len(r.Buttons) != 0 {
		t.Fatalf("%+v", r)
	}
}
