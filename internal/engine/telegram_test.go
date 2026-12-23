package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ztune/internal/config"
)

func TestTelegramProfile(t *testing.T) {
	c := config.Default()
	c.ListDir, c.ZapretDir = t.TempDir(), t.TempDir()
	p := DefaultFixed()
	p.Discord = "--payload=tls_client_hello --lua-desync=multisplit:pos=2"
	p.Extra = map[string]string{"telegram": "--payload=tls_client_hello --lua-desync=multisplit:pos=1"}
	line := func() string {
		a, err := ProdArgs(c, p)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(a, " ")
	}
	if strings.Contains(line(), "--name=telegram") {
		t.Fatal("без файла списка nfqws2 не запустится")
	}
	_ = os.WriteFile(filepath.Join(c.ListDir, config.TelegramList), []byte("a.co.uk\n"), 0o644)
	l := line()
	if i, j := strings.Index(l, "--name=telegram"), strings.Index(l, "--name=discord"); i < 0 || j < i || strings.Count(l, "--name=telegram") != 1 {
		t.Fatal(l)
	}
}
