package vpnsites

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRouterSync(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, dir)
	put := func(v string) { _ = os.WriteFile(s.Path, []byte(v), 0o644) }
	var log []string
	addr := map[string][]string{"a.com": {"5.5.5.5", "198.18.0.7", "192.168.1.1"}, "www.a.com": {"6.6.6.6"}, "b.com": {"7.7.7.7"}}
	r := &Router{Sites: s, File: filepath.Join(dir, "run", "routes"),
		Resolve: func(_ context.Context, h string) []string { return addr[h] },
		Run:     func(a ...string) error { log = append(log, strings.Join(a[:2], " ")); return nil }}
	step := func(want ...string) {
		t.Helper()
		log = nil
		r.Sync(context.Background())
		slices.Sort(log)
		if !slices.Equal(log, want) {
			t.Fatalf("got %v want %v", log, want)
		}
	}
	put("a.com all\nb.com vpn\n")
	step("replace 5.5.5.5", "replace 6.6.6.6")
	addr = nil // DNS молчит: прежние адреса остаются
	step("replace 5.5.5.5", "replace 6.6.6.6")
	put("")
	step("del 5.5.5.5", "del 6.6.6.6")
	step()
}
