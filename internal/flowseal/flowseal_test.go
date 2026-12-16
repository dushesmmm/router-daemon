package flowseal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ztune/internal/strategy"
)

func load(t *testing.T, name string) map[string][]Seed {
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return ParseBat(name, string(b))
}

func TestParseALT3(t *testing.T) {
	got := load(t, "general (ALT3).bat")
	yt := got["youtube"]
	if len(yt) != 1 {
		t.Fatalf("youtube: %d стратегий, ждал 1: %+v", len(yt), yt)
	}
	want := "--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tls_mod=rnd,dupsid,sni=www.google.com:tcp_ts=-600000:ip_id=zero --lua-desync=hostfakesplit:host=www.google.com:tcp_ts=-600000:ip_id=zero"
	if yt[0].Line != want {
		t.Fatalf("youtube:\n%s\nждал\n%s", yt[0].Line, want)
	}
	// Domain TLS: шаг http_req (tls_sferum) должен отпасть
	for _, s := range got["discord"] {
		if strings.Contains(s.Line, "http_req") || strings.Contains(s.Line, "tls_sferum") {
			t.Fatalf("http-часть попала в стратегию: %s", s.Line)
		}
	}
	if len(got["discord"]) != 2 || len(got["instagram"]) != 1 {
		t.Fatalf("discord %d (ждал 2), instagram %d (ждал 1)", len(got["discord"]), len(got["instagram"]))
	}
}

func TestInlineBlob(t *testing.T) {
	got := load(t, "general (FAKE TLS AUTO).bat")
	yt := got["youtube"]
	if len(yt) == 0 {
		t.Fatal("нет youtube")
	}
	if strings.Contains(yt[0].Line, "zero4") || !strings.Contains(yt[0].Line, "blob=0x00000000") {
		t.Fatalf("zero4 не заменён на hex: %s", yt[0].Line)
	}
	s := strategy.MustParse(yt[0].Line)
	if len(s.Blobs()) != 1 || s.Blobs()[0] != "fake_default_tls" {
		t.Fatalf("блобы: %v", s.Blobs())
	}
}

func TestMerge(t *testing.T) {
	a := load(t, "general (ALT3).bat")
	m := Merge(map[string]map[string][]Seed{"b.bat": a, "a.bat": a})
	if len(m["youtube"]) != 1 {
		t.Fatalf("повторы не схлопнулись: %d", len(m["youtube"]))
	}
}
