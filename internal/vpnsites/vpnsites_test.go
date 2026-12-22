package vpnsites

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDomain(t *testing.T) {
	good := map[string]string{
		"https://www.Example.com/a/b?x=1#y": "example.com",
		"example.com":                       "example.com",
		" docs.example.co.uk:8443/path ":    "docs.example.co.uk",
		"http://user:pw@site.io/":           "site.io",
		"xn--e1afmkfd.xn--p1ai":             "xn--e1afmkfd.xn--p1ai",
		"www.com":                           "www.com",
	}
	for in, want := range good {
		if got, err := Domain(in); err != nil || got != want {
			t.Errorf("Domain(%q) = %q, %v; нужно %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "localhost", "https://1.2.3.4/", "https://[::1]/", "a.com;reboot", "$(id).com", "a b.com", "-a.com", "a..com", "пример.рф", "a.com\nb.com"} {
		if got, err := Domain(in); err == nil {
			t.Errorf("Domain(%q) = %q, нужна ошибка", in, got)
		}
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	ctx := context.Background()
	script := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "vpn.sh"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script("exit 0\n")
	if err := s.Set(ctx, "a.com", All); err != nil {
		t.Skip("нет sh:", err)
	}
	if err := s.Set(ctx, "b.com", LAN); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(ctx, "a.com", VPN); err != nil {
		t.Fatal(err)
	}
	want := []Site{{"a.com", VPN}, {"b.com", LAN}}
	if got, _ := s.List(); !slices.Equal(got, want) {
		t.Fatalf("список %v, нужно %v", got, want)
	}
	// скрипт упал - список прежний
	script("exit 1\n")
	if err := s.Set(ctx, "c.com", All); err == nil {
		t.Fatal("нужна ошибка")
	}
	if got, _ := s.List(); !slices.Equal(got, want) {
		t.Fatalf("после отката %v, нужно %v", got, want)
	}
	script("exit 0\n")
	if err := s.Remove(ctx, "a.com"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(); !slices.Equal(got, want[1:]) {
		t.Fatalf("после удаления %v", got)
	}
}

func TestParseSSIDs(t *testing.T) {
	vpn, lan := parseSSIDs("wireless.default_radio0=wifi-iface\nwireless.default_radio0.network='vpnlan'\nwireless.default_radio0.ssid='ком'\nwireless.default_radio1.ssid='ком 5г'\nwireless.default_radio1.network='lan'\n")
	if !slices.Equal(vpn, []string{"ком"}) || !slices.Equal(lan, []string{"ком 5г"}) {
		t.Fatal(vpn, lan)
	}
}
