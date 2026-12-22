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

func TestLoadOldSelfRepo(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	for in, want := range map[string]string{"": DefaultSelfRepo, "dushesmmm/router-demon": DefaultSelfRepo, "off": "off", "a/b": "a/b"} {
		if err := os.WriteFile(p, []byte(`{"self_repo":"`+in+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if c, err := Load(p); err != nil || c.SelfRepo != want {
			t.Errorf("%q: %q, %v", in, c.SelfRepo, err)
		}
	}
}
