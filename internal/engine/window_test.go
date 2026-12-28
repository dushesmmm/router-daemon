package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ztune/internal/config"
	"ztune/internal/strategy"
)

func TestWindow(t *testing.T) {
	c := config.Default()
	c.ListDir, c.ZapretDir = t.TempDir(), t.TempDir()
	p := DefaultFixed()
	p.YouTube = "--payload=tls_client_hello --lua-desync=multisplit:pos=2"
	line := func() string {
		a, err := ProdArgs(c, p)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(a, " ")
	}
	if strings.Contains(line(), "wssize_fixer") {
		t.Fatal("старый zapret2 без wssize_fixer не должен получать профиль")
	}
	_ = os.MkdirAll(filepath.Join(c.ZapretDir, "lua"), 0o755)
	_ = os.WriteFile(filepath.Join(c.ZapretDir, "lua", "zapret-antidpi.lua"), []byte("function wssize_fixer(ctx, desync)"), 0o644)
	l := line()
	if i, j := strings.Index(l, "--name=youtube-window"), strings.Index(l, "--name=youtube "); i < 0 || j < i {
		t.Fatalf("профиль окна должен стоять раньше youtube: %s", l)
	}
	if b, _ := os.ReadFile(windowPath(c)); len(b) == 0 {
		t.Fatal("список адресов не должен быть пустым")
	}
	test := func() string { return strings.Join(TestArgs(c, "lua", strategy.MustParse(p.YouTube)), " ") }
	if strings.Contains(test(), "wssize_fixer") {
		t.Fatal("без закрытых адресов тестовому движку окно не нужно")
	}
	if strings.Contains(Ruleset(c, "wan", 0), "yt_window") {
		t.Fatal("без адресов правила не нужны")
	}
	if err := WriteWindowNets(c, []string{"173.194.6.224/27"}); err != nil {
		t.Fatal(err)
	}
	// подбор должен мерить то же, что работает в бою; ProdRunning ищет --name=youtube и не должен принять тест за бой
	if a := test(); !strings.Contains(a, "wssize_fixer") || !strings.Contains(a, " --new --filter-tcp=443") || strings.Contains(a, "--name=youtube") {
		t.Fatal(a)
	}
	r := Ruleset(c, "wan", 0)
	if strings.Count(r, "@yt_window") != 3 || !strings.Contains(r, "173.194.6.224/27") || strings.Contains(r, "192.0.2.1") {
		t.Fatal(r)
	}
}
