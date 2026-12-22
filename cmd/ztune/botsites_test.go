package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ztune/internal/notify"
	"ztune/internal/vpnsites"
)

func TestSiteBot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vpn.sh"), []byte("exit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := vpnsites.New(dir)
	ctx := context.Background()
	if err := st.Set(ctx, "old.com", vpnsites.LAN); err != nil {
		t.Skip("нет sh:", err)
	}
	s := siteBot{store: st, vpn: []string{"Дом VPN"}, lan: []string{"Дом"}, log: func(string, string, ...any) {},
		probe: func(context.Context, string) (int, error) { return 200, nil }}

	// ссылка вместе с заголовком, как из «Поделиться»
	r := s.handle(ctx, notify.TextCmd, []string{"Node.js", "статья", "https://www.example.com/a?b=1"})
	if !strings.HasPrefix(r.Text, "example.com\n") || len(r.Buttons) != 4 || r.Buttons[1][0].Text != "Только «Дом VPN»" {
		t.Fatalf("%+v", r)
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
	if r = s.handle(ctx, notify.TextCmd, []string{strings.Repeat("a", 60) + ".com"}); len(r.Buttons) != 0 {
		t.Fatalf("длинный домен: %+v", r)
	}
}
