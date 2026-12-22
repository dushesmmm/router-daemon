package sitefix

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ztune/internal/netx"
	"ztune/internal/vpnsites"
)

func TestAssets(t *testing.T) {
	base, _ := url.Parse("https://site.com/a/")
	got := Assets([]byte(`<a href="https://no-a.com/x"><script src="//cdn.one.com/a.js?x=1&amp;y=2"></script><script src=https://cdn.one.com/b.js></script>
<link href='https://css.two.com/s.css' rel='stylesheet'><link rel="canonical" href="https://no-canon.com/">
<img srcset="https://img.three.com/1.png 1x, https://img4.com/2.png 2x" src="/local.png"><img src="data:image/png;base64,AA">
<script src="https://www.googletagmanager.com/gtag.js"></script><img src="http://192.168.1.1/x"><img src="https://localhost/x">
<style>a{background:url(https://bg.five.com/f.png)}</style>`), base, 12)
	var h []string
	for _, u := range got {
		h = append(h, u.String())
	}
	want := "https://cdn.one.com/a.js?x=1&y=2 https://css.two.com/s.css https://img.three.com/1.png https://img4.com/2.png https://bg.five.com/f.png"
	if strings.Join(h, " ") != want {
		t.Errorf("%q", h)
	}
	if n := len(Assets([]byte(`<img src="https://a.com/"><img src="https://b.com/">`), base, 1)); n != 1 {
		t.Error(n)
	}
}

func TestPageURL(t *testing.T) {
	for in, want := range map[string]string{"example.com": "https://example.com/", "http://u:p@WWW.Example.com:8080/a?b#c": "https://www.example.com/a?b"} {
		if got := pageURL(in, "example.com"); got != want {
			t.Errorf("%q → %q", in, got)
		}
	}
}

func TestCheckStages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("привет"))
		case "/geo":
			w.WriteHeader(451)
		case "/bot":
			w.Header().Set("Cf-Mitigated", "challenge")
			w.WriteHeader(403)
		case "/freeze":
			w.Write([]byte("начало"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	pu, _ := url.Parse(srv.URL) // обычный http через прокси: сервер получает запрос как есть
	p := Path{Proxy: pu}
	for path, want := range map[string]Result{"/ok": {Code: 200}, "/geo": {Code: 451, Stage: StageRefused}, "/bot": {Code: 403, Captcha: true}, "/freeze": {Code: 200, Stage: StageFreeze}} {
		r := Check(context.Background(), p, "http://site.test"+path, 8*time.Second)
		if r.Code != want.Code || r.Stage != want.Stage || r.Captcha != want.Captcha {
			t.Errorf("%s: %+v", path, r)
		}
	}
	// адрес внутри дома закрыт, даже если на него указывает чужая страница
	if r := Check(context.Background(), Path{Dialer: netx.New(netx.Options{})}, srv.URL+"/ok", time.Second*3); r.OK() {
		t.Error("пустил во внутреннюю сеть")
	}
}

// Ничего не помогло - в списках ничего не остаётся.
func TestFixNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close() // CONNECT рвётся: для Check это недоступный сайт
	}))
	defer srv.Close()
	dead, _ := url.Parse(srv.URL)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "vpn.sh"), []byte("exit 0\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "general.txt"), []byte("old.com\n"), 0o644)
	st := vpnsites.New(dir, dir)
	f := &Fixer{Sites: st, Log: func(string, string, ...any) {}, HasVPN: func() bool { return false },
		Nets: func(context.Context, string, string) []Net { return []Net{{Path{Proxy: dead}, false}} },
		Bypass: func(context.Context, func(context.Context, *netx.Dialer) bool) (string, error) {
			return "", nil
		}}
	r, err := f.Fix(context.Background(), "https://blocked.com/x", vpnsites.All)
	if err != nil || r.Way != WayNone || !r.NoVPN || r.ShareURL() != "" {
		t.Fatalf("%+v %v", r, err)
	}
	if len(st.Bypass()) != 0 {
		t.Error("сайт попал в список, хотя ничего не помогло")
	}
	if _, err := f.Fix(context.Background(), "192.168.1.1", vpnsites.All); err == nil {
		t.Error("IP не должен проходить")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Fix(ctx, "a.com", vpnsites.All); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestText(t *testing.T) {
	r := Report{Domain: "a.com", Way: WayVPN, Stage: StageRefused, Code: 403}
	if !strings.Contains(r.Text(), "код 403") || !strings.Contains(r.ShareURL(), "a.com") {
		t.Error(r.Text(), r.ShareURL())
	}
}
