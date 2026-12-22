// Package sitefix - «сайт не открывается»: роутер сам смотрит, на чём сломалось, и ищет путь:
// как есть, обход, VPN. Заодно находит соседние домены, без которых страница открывается наполовину.
package sitefix

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"ztune/internal/netx"
)

// На чём сломалось.
const (
	StageDNS     = "dns"     // адрес не нашёлся
	StageTCP     = "tcp"     // адрес не отвечает
	StageTLS     = "tls"     // связь рвётся на имени сайта
	StageFreeze  = "freeze"  // ответ начался и встал
	StageRefused = "refused" // сервер ответил отказом (403, 451, 5xx)
)

const (
	userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
	readLimit = 256 << 10 // DPI любит вешать после 16-20 КБ, больше читать незачем
	stall     = 4 * time.Second
)

// Result - чем кончилась загрузка страницы.
type Result struct {
	Stage   string // "" - открылась
	Code    int
	Captcha bool // сайт отвечает, но просит доказать, что ты не робот
	Body    []byte
	URL     *url.URL // куда привели перенаправления
}

// OK - страница открылась.
func (r Result) OK() bool { return r.Stage == "" }

// Path - как идти к сайту: своим Dialer или через прокси.
type Path struct {
	Dialer *netx.Dialer
	Proxy  *url.URL
}

var errPrivate = errors.New("адрес внутри домашней сети")

// dial не пускает во внутреннюю сеть: адреса картинок берутся из чужой страницы.
func (p Path) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	c, err := p.Dialer.DialTCP(ctx, addr)
	if err != nil {
		return nil, err
	}
	if a, ok := c.RemoteAddr().(*net.TCPAddr); ok && internalIP(a.IP) {
		c.Close()
		return nil, errPrivate
	}
	return c, nil
}

func internalIP(ip net.IP) bool {
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

// Check загружает страницу одним путём.
func Check(ctx context.Context, p Path, u string, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var stage atomic.Value
	stage.Store(StageTCP)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn:           func(string) { stage.Store(StageTCP) },
		TLSHandshakeStart: func() { stage.Store(StageTLS) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err == nil {
				stage.Store(StageFreeze)
			}
		},
	})
	tr := &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: timeout, ForceAttemptHTTP2: true}
	if p.Proxy != nil {
		tr.Proxy = http.ProxyURL(p.Proxy)
	} else {
		tr.DialContext = p.dial
	}
	cl := &http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Result{Stage: StageDNS}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en;q=0.8")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Site", "none")
	resp, err := cl.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "dns: ") {
			return Result{Stage: StageDNS}
		}
		return Result{Stage: stage.Load().(string)}
	}
	defer resp.Body.Close()
	r := Result{Code: resp.StatusCode, URL: resp.Request.URL}
	var ok bool
	r.Body, ok = read(ctx, resp.Body)
	if !ok {
		r.Stage = StageFreeze
		return r
	}
	switch c := r.Code; {
	case c == 429 || (c == 403 || c == 503) && challenge(resp.Header, r.Body):
		r.Captcha = true
	case c == 403 || c == 451 || c >= 500:
		r.Stage = StageRefused
	}
	return r
}

// read читает до readLimit. false - данные встали или оборвались.
func read(ctx context.Context, body io.ReadCloser) ([]byte, bool) {
	var hung atomic.Bool
	t := time.AfterFunc(stall, func() { hung.Store(true); body.Close() })
	defer t.Stop()
	var b []byte
	buf := make([]byte, 16<<10)
	for len(b) < readLimit {
		n, err := body.Read(buf)
		b = append(b, buf[:n]...)
		if errors.Is(err, io.EOF) {
			return b, true
		}
		if err != nil || hung.Load() || ctx.Err() != nil {
			return b, false
		}
		t.Reset(stall)
	}
	return b, true
}

func challenge(h http.Header, body []byte) bool {
	if h.Get("Cf-Mitigated") == "challenge" {
		return true
	}
	b := bytes.ToLower(body)
	for _, s := range []string{"captcha", "just a moment", "cf-chl", "ddos-guard", "не робот", "not a robot"} {
		if bytes.Contains(b, []byte(s)) {
			return true
		}
	}
	return false
}

var (
	reTag  = regexp.MustCompile(`(?is)<(script|img|link|iframe|source|video|audio)\b[^>]*>`)
	reAttr = regexp.MustCompile(`(?is)\b(src|href|srcset|rel|data-src|poster)\s*=\s*("[^"]*"|'[^']*'|[^\s>"']+)`)
	reCSS  = regexp.MustCompile(`(?i)url\(\s*["']?((?:https?:)?//[^"')\s]+)`)
	reRel  = regexp.MustCompile(`(?i)stylesheet|preload|preconnect|prefetch|icon`)
	// счётчики и реклама: без них страница выглядит так же
	reTracker = regexp.MustCompile(`(^|\.)(google-analytics\.com|googletagmanager\.com|doubleclick\.net|googlesyndication\.com|googleadservices\.com|mc\.yandex\.(ru|com)|an\.yandex\.ru|top-fwz1\.mail\.ru|connect\.facebook\.net|hotjar\.com|clarity\.ms|scorecardresearch\.com|sentry\.io|segment\.com|criteo\.(com|net)|adfox\.ru|bat\.bing\.com|tns-counter\.ru)$`)
)

// Assets достаёт из страницы чужие домены со скриптами, стилями и картинками: по одной ссылке на домен,
// не больше max. Обычные ссылки <a> не нужны.
func Assets(page []byte, base *url.URL, max int) []*url.URL {
	if base == nil {
		return nil
	}
	seen := map[string]bool{strings.ToLower(base.Hostname()): true}
	var out []*url.URL
	add := func(ref string) {
		u, err := base.Parse(strings.TrimSpace(html.UnescapeString(ref)))
		if err != nil || len(out) >= max || u.Scheme != "https" && u.Scheme != "http" {
			return
		}
		h := strings.ToLower(u.Hostname())
		if seen[h] || !strings.Contains(h, ".") || net.ParseIP(h) != nil || reTracker.MatchString(h) {
			return
		}
		seen[h] = true
		u.Scheme, u.Host, u.User, u.Fragment = "https", h, nil, ""
		out = append(out, u)
	}
	for _, t := range reTag.FindAllSubmatch(page, -1) {
		at := map[string]string{}
		for _, a := range reAttr.FindAllSubmatch(t[0], -1) {
			at[strings.ToLower(string(a[1]))] = strings.Trim(string(a[2]), `"'`)
		}
		if strings.EqualFold(string(t[1]), "link") {
			if reRel.MatchString(at["rel"]) {
				add(at["href"])
			}
			continue
		}
		for _, k := range []string{"src", "data-src", "poster"} {
			if at[k] != "" {
				add(at[k])
			}
		}
		for _, s := range strings.Split(at["srcset"], ",") {
			if f := strings.Fields(s); len(f) > 0 {
				add(f[0])
			}
		}
	}
	for _, m := range reCSS.FindAllSubmatch(page, -1) {
		add(string(m[1]))
	}
	return out
}
