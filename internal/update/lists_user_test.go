package update

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ztune/internal/config"
)

type noNet struct{}

func (noNet) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("сети нет")
}

// Обновление списков не трогает свои домены и переносит их в general.txt.
func TestListsKeepUserFile(t *testing.T) {
	c := config.Default()
	c.StateDir, c.ListDir = t.TempDir(), t.TempDir()
	p := filepath.Join(c.ListDir, "general-user.txt")
	const own = "# мои\nexample.org\n"
	if err := os.WriteFile(p, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	cl := &Client{HTTP: &http.Client{Transport: noNet{}}}
	for range 2 {
		if _, err := cl.Lists(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != own {
		t.Fatalf("general-user.txt переписан: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(c.ListDir, "general.txt")); !strings.Contains(string(b), "example.org\n") {
		t.Fatalf("своего домена нет в general.txt: %q", b)
	}
}
