package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"time"

	"ztune/internal/config"
	"ztune/internal/netx"
	"ztune/internal/tune"
)

// cmdTrace показывает, на каком шаге уходит время при запросе через боевой путь:
// DNS, TCP, TLS, первый байт ответа, конец тела.
func cmdTrace(ctx context.Context, c config.Config, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("ztune trace <url> [повторов]")
	}
	n := 1
	if len(args) > 1 {
		fmt.Sscan(args[1], &n)
	}
	st, err := tune.LoadState(c)
	if err != nil {
		return err
	}
	netx.SetPins(st.Snapshot().Pins)
	d := netx.New(netx.Options{DNSServer: c.DNSServer})
	for i := 0; i < n; i++ {
		traceOnce(ctx, d, args[0])
	}
	return nil
}

func traceOnce(ctx context.Context, d *netx.Dialer, url string) {
	start := time.Now()
	ms := func() string { return fmt.Sprintf("%6dms", time.Since(start).Milliseconds()) }
	var lines []string
	add := func(s string) { lines = append(lines, ms()+" "+s) }
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			add("dial " + addr)
			c, err := d.DialTCP(ctx, addr)
			if err == nil {
				add("tcp ok " + c.RemoteAddr().String())
			}
			return c, err
		},
		TLSClientConfig:     &tls.Config{NextProtos: []string{"http/1.1"}},
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	trace := &httptrace.ClientTrace{
		TLSHandshakeStart: func() { add("tls start") },
		TLSHandshakeDone: func(s tls.ConnectionState, err error) {
			if err != nil {
				add("tls error: " + err.Error())
				return
			}
			add(fmt.Sprintf("tls ok %s", tls.VersionName(s.Version)))
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { add("request sent") },
		GotFirstResponseByte: func() { add("first byte") },
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, url, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0 Safari/537.36")
	resp, err := (&http.Client{Transport: tr, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		add("error: " + err.Error())
	} else {
		nb, rerr := io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		s := fmt.Sprintf("body %d bytes, %s", nb, resp.Status)
		if rerr != nil {
			s += ", " + rerr.Error()
		}
		add(s)
	}
	for _, l := range lines {
		fmt.Println(l)
	}
	fmt.Println()
}
