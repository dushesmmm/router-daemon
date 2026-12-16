package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAddsNewDefaultTargets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"targets":[{"name":"yt-player","category":"youtube","kind":"http","url":"https://example.com/x","light":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.TargetsFor("quic", true); len(got) == 0 {
		t.Fatal("проверки QUIC не дописались")
	}
	n := 0
	for _, x := range c.Targets {
		if x.Name == "yt-player" {
			n++
			if x.URL != "https://example.com/x" {
				t.Fatal("свою проверку перезаписали")
			}
		}
	}
	if n != 1 {
		t.Fatalf("yt-player встречается %d раз", n)
	}
}
