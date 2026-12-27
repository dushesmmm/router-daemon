package notify

import (
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Первый адрес принимает TCP и молчит, второй закрыт, третий отвечает: бот должен сразу уйти на третий.
func TestDirectSkipsBlocked(t *testing.T) {
	mute, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer mute.Close()
	closed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	var host, sni string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, sni = r.Host, r.TLS.ServerName
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	good := srv.Listener.Addr().String()

	call := func(eps ...endpoint) error {
		tg := &Telegram{Token: "t", Chat: "7", clients: []*http.Client{directClient(&net.Dialer{}, eps, roots)}}
		return tg.call(context.Background(), "getMe", url.Values{}, nil)
	}
	start := time.Now()
	if err := call(endpoint{mute.Addr().String(), "example.com"}, endpoint{closed.Addr().String(), "example.com"}, endpoint{good, "example.com"}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > dialTimeout/2 {
		t.Fatal("ждал закрытый адрес:", d)
	}
	if host != apiHost || sni != "example.com" {
		t.Fatal(host, sni)
	}
	if err := call(endpoint{good, "evil.test"}); err == nil {
		t.Fatal("чужой сертификат должен отвергаться")
	}
}

type rt func(*http.Request) (*http.Response, error)

func (f rt) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCallPaths(t *testing.T) {
	old := shortCall
	shortCall = 50 * time.Millisecond
	defer func() { shortCall = old }()
	hung, ok := 0, 0
	answer := `{"ok":true,"result":true}`
	tg := &Telegram{clients: []*http.Client{
		{Transport: rt(func(r *http.Request) (*http.Response, error) {
			hung++
			<-r.Context().Done()
			return nil, r.Context().Err()
		})},
		{Transport: rt(func(*http.Request) (*http.Response, error) {
			ok++
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer))}, nil
		})},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for range 2 { // прокси завис: уходим на второй путь и дальше начинаем с него
		if err := tg.call(ctx, "sendMessage", url.Values{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if hung != 1 || ok != 2 {
		t.Fatal(hung, ok)
	}
	// отказ самого Telegram - не повод идти другим путём
	answer = `{"ok":false,"description":"Bad Request: chat not found"}`
	if err := tg.call(ctx, "sendMessage", url.Values{}, nil); err == nil || !strings.Contains(err.Error(), "chat not found") || hung != 1 {
		t.Fatal(err, hung)
	}
	// long polling завис до конца ctx: следующий вызов начинает с другого пути
	tg.good.Store(0)
	pc, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if err := tg.call(pc, "getUpdates", url.Values{}, nil); err == nil || tg.good.Load() != 1 {
		t.Fatal(err, tg.good.Load())
	}
}
