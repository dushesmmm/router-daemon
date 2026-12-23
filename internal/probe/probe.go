// Package probe проверяет, проходят ли YouTube и Discord через DPI.
//
// Главное – ловить не только обрыв на рукопожатии, но и «заморозку»: ТСПУ часто
// пропускает начало соединения и перестаёт пропускать данные после ~16–20 КБ.
// Поэтому основные пробы скачивают сотни килобайт и следят за остановкой потока.
package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"ztune/internal/netx"
)

// Kind – тип пробы.
type Kind string

const (
	KindGet          Kind = "get"           // GET URL, прочитать MinBytes
	KindPageAsset    Kind = "page-asset"    // страница URL → первые ресурсы по регулярке Asset (CDN)
	KindYTPlayer     Kind = "yt-player"     // youtube.com → jsUrl плеера → скачать base.js
	KindDiscordAsset Kind = "discord-asset" // discord.com/login → /assets/*.js → скачать
	KindGooglevideo  Kind = "googlevideo"   // redirector → rrN---sn-xxx.googlevideo.com/generate_204
	KindWS           Kind = "ws"            // WebSocket-апгрейд (gateway.discord.gg)
	KindVoice        Kind = "voice"         // UDP IP Discovery к голосовому серверу Discord
	KindMTProto      Kind = "mtproto"       // req_pq_multi к DC Telegram
	KindTGWS         Kind = "tg-ws"         // WebSocket к DC (URL - номер) через домены Cloudflare из Endpoints
	KindPinImage     Kind = "pin-image"     // страница Pinterest → картинка i.pinimg.com → скачать
	KindQUIC         Kind = "quic"          // QUIC Initial на URL:443 (хост), ждём ответ сервера
)

// Target – одна проба.
type Target struct {
	Name     string        `json:"name"`
	Category string        `json:"category"` // youtube | discord | discord-voice | telegram
	Kind     Kind          `json:"kind"`
	URL      string        `json:"url,omitempty"`
	MinBytes int64         `json:"min_bytes,omitempty"`
	Weight   float64       `json:"weight,omitempty"` // вклад в оценку категории, по умолчанию 1
	Timeout  time.Duration `json:"timeout,omitempty"`
	// для voice/mtproto: список адресов ip:port
	Endpoints []string `json:"endpoints,omitempty"`
	// Light – проба входит в лёгкий набор сторожа
	Light bool `json:"light,omitempty"`
	// Asset – для page-asset: регулярка ссылки на ресурс в странице URL (JSON-экранирование \/ снимается)
	Asset string `json:"asset,omitempty"`
}

// Result – итог одной пробы.
type Result struct {
	Target   string        `json:"target"`
	OK       bool          `json:"ok"`
	Bytes    int64         `json:"bytes"`
	Duration time.Duration `json:"duration"`
	Stage    string        `json:"stage,omitempty"` // dns|connect|tls|http|stall|short|...
	Err      string        `json:"err,omitempty"`
	Skipped  bool          `json:"skipped,omitempty"` // нечем проверять (нет адресов голоса и т.п.)
}

// Score – 0..1: 1 – успех, частичный балл за прочитанную долю.
func (r Result) Score(min int64) float64 {
	if r.OK {
		return 1
	}
	if min > 0 && r.Bytes > 0 {
		f := float64(r.Bytes) / float64(min)
		if f > 1 {
			f = 1
		}
		return 0.4 * f
	}
	return 0
}

// DefaultTargets – набор проб по умолчанию.
func DefaultTargets() []Target {
	return []Target{
		{Name: "yt-player", Category: "youtube", Kind: KindYTPlayer, URL: "https://www.youtube.com/", MinBytes: 400 << 10, Weight: 2, Light: true},
		{Name: "yt-img", Category: "youtube", Kind: KindGet, URL: "https://i.ytimg.com/vi/dQw4w9WgXcQ/maxresdefault.jpg", MinBytes: 48 << 10},
		{Name: "yt-video", Category: "youtube", Kind: KindGooglevideo, Weight: 2, Light: true},
		{Name: "dc-asset", Category: "discord", Kind: KindDiscordAsset, URL: "https://discord.com/login", MinBytes: 200 << 10, Weight: 2, Light: true},
		{Name: "dc-api", Category: "discord", Kind: KindGet, URL: "https://discord.com/api/v9/gateway", MinBytes: 0},
		{Name: "dc-gw", Category: "discord", Kind: KindWS, URL: "wss://gateway.discord.gg/?v=10&encoding=json", Light: true},
		{Name: "dc-cdn", Category: "discord", Kind: KindGet, URL: "https://cdn.discordapp.com/embed/avatars/0.png", MinBytes: 0},
		// Telegram через Cloudflare; домены подставляет config.TargetsFor
		{Name: "tg-dc2", Category: "telegram", Kind: KindTGWS, URL: "2", Light: true, Timeout: 25 * time.Second},
		{Name: "tg-dc4", Category: "telegram", Kind: KindTGWS, URL: "4", Light: true, Timeout: 25 * time.Second},
		{Name: "dc-voice", Category: "discord-voice", Kind: KindVoice, Light: true},
		// из России www.pinterest.com отвечает 302 на ru.pinterest.com, поэтому главное – ru.
		// pin-www проверяет только, что рукопожатие с www проходит (редирект засчитывается).
		{Name: "pin-page", Category: "pinterest", Kind: KindGet, URL: "https://ru.pinterest.com/ideas/", MinBytes: 300 << 10, Weight: 2, Light: true},
		{Name: "pin-www", Category: "pinterest", Kind: KindGet, URL: "https://www.pinterest.com/", MinBytes: 0},
		{Name: "pin-img", Category: "pinterest", Kind: KindPinImage, URL: "https://ru.pinterest.com/ideas/", MinBytes: 20 << 10, Light: true},
		// QUIC YouTube: только наблюдение сторожа, в оценку TCP-стратегий не входит
		{Name: "yt-quic", Category: "quic", Kind: KindQUIC, URL: "www.youtube.com", Light: true, Timeout: 10 * time.Second},
		{Name: "gv-quic", Category: "quic", Kind: KindQUIC, URL: "redirector.googlevideo.com", Light: true, Timeout: 10 * time.Second},
		{Name: "ig-www", Category: "instagram", Kind: KindGet, URL: "https://www.instagram.com/", MinBytes: 100 << 10, Light: true},
		{Name: "ig-cdn", Category: "instagram", Kind: KindPageAsset, URL: "https://www.instagram.com/", Weight: 2, Light: true,
			Asset: `https:(?:\\?/){2}[a-z0-9.-]+\.(?:cdninstagram\.com|fbcdn\.net)(?:\\?/)[A-Za-z0-9_./\\%?=&;-]+`},
		{Name: "wa-www", Category: "whatsapp", Kind: KindGet, URL: "https://www.whatsapp.com/", Light: true},
		{Name: "wa-cdn", Category: "whatsapp", Kind: KindPageAsset, URL: "https://www.whatsapp.com/", Weight: 2, Light: true,
			Asset: `https:(?:\\?/){2}(?:static|scontent)[a-z0-9.-]*\.whatsapp\.net(?:\\?/)[A-Za-z0-9_./\\%?=&;-]+`},
		{Name: "wa-web", Category: "whatsapp", Kind: KindGet, URL: "https://web.whatsapp.com/"},
		// мастерская Steam: страница сообщества открывается и так, режутся картинки и файлы на steamusercontent
		{Name: "st-ugc", Category: "steam", Kind: KindPageAsset, URL: "https://steamcommunity.com/app/570/workshop/", MinBytes: 32 << 10, Weight: 2, Light: true,
			Asset: `https:(?:\\?/){2}images\.steamusercontent\.com(?:\\?/)ugc(?:[A-Za-z0-9_.%?=&;-]|\\?/)*(?:[A-Za-z0-9]|\\?/)`},
	}
}

// Prober выполняет пробы через заданный Dialer.
type Prober struct {
	D          *netx.Dialer
	StallAfter time.Duration // нет данных дольше – «заморозка»
	UserAgent  string
}

// NewProber создаёт Prober.
func NewProber(d *netx.Dialer) *Prober {
	return &Prober{D: d, StallAfter: 4 * time.Second,
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"}
}

// Run выполняет одну пробу.
func (p *Prober) Run(ctx context.Context, t Target) Result {
	timeout := t.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	var r Result
	switch t.Kind {
	case KindGet:
		r = p.get(ctx, t.URL, t.MinBytes)
	case KindYTPlayer:
		r = p.ytPlayer(ctx, t)
	case KindDiscordAsset:
		r = p.discordAsset(ctx, t)
	case KindGooglevideo:
		r = p.googlevideo(ctx)
	case KindWS:
		r = p.ws(ctx, t.URL)
	case KindVoice:
		r = p.voice(ctx, t.Endpoints)
	case KindMTProto:
		r = p.mtproto(ctx, t.Endpoints)
	case KindTGWS:
		r = p.tgws(ctx, t.URL, t.Endpoints)
	case KindPinImage:
		r = p.pinImage(ctx, t)
	case KindPageAsset:
		r = p.pageAsset(ctx, t)
	case KindQUIC:
		r = p.quic(ctx, t.URL)
	default:
		r = Result{Stage: "config", Err: "неизвестный тип пробы " + string(t.Kind)}
	}
	r.Target = t.Name
	r.Duration = time.Since(start)
	return r
}

func (p *Prober) client(host string) *http.Client {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return p.D.DialTCP(ctx, addr)
		},
		TLSClientConfig:       &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"}},
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func (p *Prober) get(ctx context.Context, url string, min int64) Result {
	body, r := p.fetch(ctx, url, min, false)
	_ = body
	return r
}

// fetch скачивает url. keep=true – вернуть тело (до 2 МБ) для разбора.
func (p *Prober) fetch(ctx context.Context, url string, min int64, keep bool) ([]byte, Result) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, Result{Stage: "config", Err: err.Error()}
	}
	req.Header.Set("User-Agent", p.UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en;q=0.8")
	// сайты Meta (WhatsApp, Instagram) без этих заголовков отвечают 400
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Site", "none")
	resp, err := p.client(req.URL.Hostname()).Do(req)
	if err != nil {
		return nil, Result{Stage: classify(err), Err: short(err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode != 404 {
		// 4xx/5xx от самого сервера – DPI пропустил, но проба бесполезна
		return nil, Result{Stage: "http", Err: resp.Status}
	}
	var buf []byte
	n, rerr := p.readWithStall(ctx, resp.Body, min, func(b []byte) {
		if keep && len(buf) < 2<<20 {
			buf = append(buf, b...)
		}
	})
	r := Result{Bytes: n}
	switch {
	case rerr == nil || errors.Is(rerr, io.EOF):
		// дочитали до конца или до min
		if min > 0 && n < min && resp.ContentLength > 0 && n < resp.ContentLength {
			r.Stage, r.Err = "short", fmt.Sprintf("оборвалось на %d из %d", n, resp.ContentLength)
		} else {
			r.OK = true
		}
	case errors.Is(rerr, errStall):
		r.Stage, r.Err = "stall", fmt.Sprintf("поток встал на %d байтах", n)
	default:
		r.Stage, r.Err = classify(rerr), short(rerr)
	}
	return buf, r
}

var errStall = errors.New("stall")

// readWithStall читает тело, пока не наберёт min (min==0 – до конца, но не больше 4 МБ)
// и обрывает, если данных нет дольше StallAfter.
func (p *Prober) readWithStall(ctx context.Context, body io.Reader, min int64, sink func([]byte)) (int64, error) {
	type chunk struct {
		n   int
		err error
	}
	limit := min
	if limit <= 0 {
		limit = 4 << 20
	}
	var total int64
	buf := make([]byte, 32<<10)
	ch := make(chan chunk, 1)
	for total < limit {
		go func() {
			n, err := body.Read(buf)
			ch <- chunk{n, err}
		}()
		select {
		case c := <-ch:
			if c.n > 0 {
				sink(buf[:c.n])
				total += int64(c.n)
			}
			if c.err != nil {
				if errors.Is(c.err, io.EOF) {
					return total, nil
				}
				return total, c.err
			}
		case <-time.After(p.StallAfter):
			return total, errStall
		case <-ctx.Done():
			if total > 0 {
				return total, errStall
			}
			return total, ctx.Err()
		}
	}
	return total, nil
}

var (
	reJSURL     = regexp.MustCompile(`"jsUrl":"(/s/player/[^"]+?base\.js)"`)
	reDCAsset   = regexp.MustCompile(`/assets/[A-Za-z0-9._-]+\.js`)
	reSNMapping = regexp.MustCompile(`=>\s*(sn-[a-z0-9-]+)`)
	// ссылки бывают и обычные, и экранированные в JSON (https:\/\/i.pinimg.com\/...)
	rePinImage = regexp.MustCompile(`https:(?:\\?/){2}i\.pinimg\.com(?:\\?/)(?:736x|564x|474x|236x)(?:\\?/)[0-9a-f/\\]+\.(?:jpg|png|webp)`)
)

func (p *Prober) ytPlayer(ctx context.Context, t Target) Result {
	html, r := p.fetch(ctx, t.URL, 0, true)
	if !r.OK {
		return r
	}
	m := reJSURL.FindSubmatch(html)
	if m == nil {
		// страница пришла целиком – это уже неплохо, но большой файл проверить не смогли
		r.OK = r.Bytes >= 100<<10
		if !r.OK {
			r.Stage, r.Err = "parse", "нет jsUrl в странице"
		}
		return r
	}
	return p.get(ctx, "https://www.youtube.com"+string(m[1]), t.MinBytes)
}

func (p *Prober) discordAsset(ctx context.Context, t Target) Result {
	html, r := p.fetch(ctx, t.URL, 0, true)
	if !r.OK {
		return r
	}
	assets := reDCAsset.FindAll(html, -1)
	if len(assets) == 0 {
		r.Stage, r.Err, r.OK = "parse", "нет /assets/*.js на странице", false
		return r
	}
	// последний скрипт обычно самый крупный (основной бандл)
	best := Result{Stage: "none"}
	for i := len(assets) - 1; i >= 0 && i >= len(assets)-3; i-- {
		rr := p.get(ctx, "https://discord.com"+string(assets[i]), t.MinBytes)
		if rr.OK && rr.Bytes >= t.MinBytes {
			return rr
		}
		if rr.Bytes > best.Bytes || best.Stage == "none" {
			best = rr
		}
	}
	if best.OK && best.Bytes < t.MinBytes {
		// файлы просто маленькие – засчитываем, данные шли без остановки
		return best
	}
	return best
}

func (p *Prober) pinImage(ctx context.Context, t Target) Result {
	html, r := p.fetch(ctx, t.URL, 0, true)
	if !r.OK {
		return r
	}
	imgs := rePinImage.FindAll(html, 5)
	if len(imgs) == 0 {
		r.Stage, r.Err, r.OK = "parse", "нет картинок i.pinimg.com на странице", false
		return r
	}
	var last Result
	for _, u := range imgs[:min(len(imgs), 3)] {
		last = p.get(ctx, strings.ReplaceAll(string(u), `\/`, "/"), t.MinBytes)
		if last.OK {
			return last
		}
	}
	return last
}

var assetRe sync.Map // регулярка → *regexp.Regexp

// pageAsset – страница и до 3 ресурсов с неё (картинки, скрипты с CDN). CDN часто
// режется отдельно от самого сайта, и без этой пробы сайт «работает», а картинок нет.
func (p *Prober) pageAsset(ctx context.Context, t Target) Result {
	v, ok := assetRe.Load(t.Asset)
	if !ok {
		re, err := regexp.Compile(t.Asset)
		if err != nil {
			return Result{Stage: "config", Err: "asset: " + err.Error()}
		}
		v, _ = assetRe.LoadOrStore(t.Asset, re)
	}
	re := v.(*regexp.Regexp)
	html, r := p.fetch(ctx, t.URL, 0, true)
	if !r.OK {
		return r
	}
	found := re.FindAll(html, 10)
	if len(found) == 0 {
		r.Stage, r.Err, r.OK = "parse", "на странице нет ресурсов по шаблону", false
		return r
	}
	var last Result
	for _, u := range found[:min(len(found), 3)] {
		url := strings.NewReplacer(`\/`, "/", `\u0026`, "&", "&amp;", "&").Replace(string(u))
		last = p.get(ctx, url, t.MinBytes)
		if last.OK {
			return last
		}
	}
	return last
}

func (p *Prober) googlevideo(ctx context.Context) Result {
	body, r := p.fetch(ctx, "https://redirector.googlevideo.com/report_mapping?di=no", 0, true)
	if !r.OK {
		return r
	}
	// главное – кэш-серверы, с которых реально идёт видео (см. videohosts.go)
	hosts := p.videoHosts(ctx)
	if len(hosts) == 0 {
		if m := reSNMapping.FindSubmatch(body); m != nil {
			hosts = []string{"rr1---" + string(m[1]) + ".googlevideo.com"}
		}
	}
	if len(hosts) == 0 {
		// хостов узнать не удалось: редиректор на googlevideo.com ответил – хоть это
		return r
	}
	for _, h := range hosts[:min(len(hosts), 2)] {
		rr := p.get(ctx, "https://"+h+"/generate_204", 0)
		if !rr.OK {
			rr.Err = h + ": " + rr.Err
			return rr
		}
	}
	return r
}

func classify(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "dns"), strings.Contains(s, "no such host"):
		return "dns"
	case strings.Contains(s, "tls"), strings.Contains(s, "handshake"), strings.Contains(s, "certificate"):
		return "tls"
	case strings.Contains(s, "reset"):
		return "reset"
	case strings.Contains(s, "timeout"), strings.Contains(s, "deadline"):
		return "timeout"
	case strings.Contains(s, "refused"), strings.Contains(s, "connect"):
		return "connect"
	}
	return "net"
}

func short(err error) string {
	s := err.Error()
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}
