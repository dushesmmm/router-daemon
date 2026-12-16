package update

import (
	"testing"
	"time"
)

// Эталон – вывод _dd() из tg-ws-proxy (proxy/config.py).
func TestDecodeCF(t *testing.T) {
	cases := map[string]string{
		"virkgj.com":         "pclead.co.uk",
		"dmohrsgmohcrwb.com": "pyatdesyatodin.co.uk",
		"zaftuzsftqdq.com":   "nothingthere.co.uk",
		"example.org":        "example.org",
	}
	for in, want := range cases {
		if got := DecodeCF(in); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
}

func TestCheckSHA(t *testing.T) {
	data := []byte("hello")
	sums := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824  a.tar.gz\n"
	if err := checkSHA(data, "a.tar.gz", sums); err != nil {
		t.Fatal(err)
	}
	if err := checkSHA([]byte("x"), "a.tar.gz", sums); err == nil {
		t.Fatal("не заметил подмену")
	}
}

func TestNewer(t *testing.T) {
	pub := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	cases := []struct {
		tag, ver string
		want     bool
	}{
		{"v1.0.1", "v1.0.0", true},
		{"v1.0.0", "v1.0.0", false},
		{"v1.0.0", "v1.2.0", false},
		{"v2.0.0", "v1.9.9", true},
		{"v1.0.0", "2026.12.16-2046", true},  // своя сборка старше релиза
		{"v1.0.0", "2026.12.17-1100", false}, // своя сборка новее
		{"v1.0.0", "dev", false},
		{"latest", "v1.0.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.tag, pub, c.ver); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.tag, c.ver, got, c.want)
		}
	}
}
