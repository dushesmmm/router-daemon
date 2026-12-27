package notify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// Адрес api.telegram.org из DNS у многих провайдеров закрыт, а соседние фронтенды Telegram открыты. Любой из них
// отдаёт Bot API по заголовку Host, даже если в TLS стоит имя WebSocket-сервера. С этим именем на 149.154.167.220
// ходит и ретранслятор (tgrelay, «прямой WS»), а стратегия категории telegram его уже обходит.
// Через домены Cloudflare бота пускать нельзя: TLS там кончается у владельца домена, и он увидел бы токен.

const (
	apiHost     = "api.telegram.org"
	frontSNI    = "kws2.web.telegram.org"
	dialTimeout = 8 * time.Second
)

// endpoint - куда соединяться и какое имя показать в TLS. Сертификат проверяется на это же имя.
type endpoint struct{ addr, sni string }

var directEndpoints = []endpoint{
	{apiHost + ":443", apiHost}, // адрес из DNS
	{"149.154.167.220:443", frontSNI},
	{"149.154.166.110:443", frontSNI},
	{"149.154.167.99:443", frontSNI},
}

// directClient ходит в Bot API без прокси через первый ответивший адрес из eps. roots == nil - системные корни.
func directClient(d *net.Dialer, eps []endpoint, roots *x509.CertPool) *http.Client {
	return &http.Client{Transport: &http.Transport{
		IdleConnTimeout: 60 * time.Second,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return raceTLS(ctx, d, eps, roots)
		},
	}}
}

// raceTLS соединяется со всеми адресами сразу и отдаёт первое соединение, прошедшее TLS: закрытый адрес
// может и не пускать по TCP, и молчать уже после него.
func raceTLS(ctx context.Context, d *net.Dialer, eps []endpoint, roots *x509.CertPool) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, len(eps))
	for _, e := range eps {
		go func() {
			td := &tls.Dialer{NetDialer: d, Config: &tls.Config{ServerName: e.sni, RootCAs: roots, NextProtos: []string{"http/1.1"},
				// без постквантовой части ClientHello помещается в один пакет, как в tgrelay
				CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}}}
			c, err := td.DialContext(ctx, "tcp4", e.addr)
			if err != nil {
				err = fmt.Errorf("%s: %w", e.addr, err)
			}
			ch <- result{c, err}
		}()
	}
	var errs []string
	for i := range eps {
		r := <-ch
		if r.err != nil {
			errs = append(errs, r.err.Error())
			continue
		}
		go func() { // остальные, если успели открыться, не нужны
			for range len(eps) - i - 1 {
				if x := <-ch; x.c != nil {
					x.c.Close()
				}
			}
		}()
		return r.c, nil
	}
	return nil, errors.New("все адреса Telegram закрыты, боту нужен VPN: " + strings.Join(errs, "; "))
}
