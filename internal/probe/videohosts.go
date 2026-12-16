package probe

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Видео YouTube отдают кэш-серверы Google, часто прямо в сети провайдера
// (rrN---sn-xxxx.googlevideo.com → 212.188.x.x). DPI режет их отдельно от
// youtube.com, поэтому проба видео должна стучаться именно туда. Имена sn-*
// меняются, поэтому берём их у самого YouTube: API плеера для клиента IOS
// отдаёт ссылки на потоки с этими хостами.

var reRRHost = regexp.MustCompile(`rr[0-9]+---sn-[a-z0-9-]+\.googlevideo\.com`)

// кэш общий для всех проберов: найденные через боевой путь хосты годятся и для теста
var videoCache struct {
	sync.Mutex
	hosts []string
	at    time.Time
}

const videoCacheTTL = time.Hour

// VideoHosts – последние найденные хосты кэша видео (для отчётов и админки).
func VideoHosts() []string {
	videoCache.Lock()
	defer videoCache.Unlock()
	return append([]string(nil), videoCache.hosts...)
}

// videoHosts возвращает до 3 хостов кэша с разными sn-кластерами.
func (p *Prober) videoHosts(ctx context.Context) []string {
	videoCache.Lock()
	if len(videoCache.hosts) > 0 && time.Since(videoCache.at) < videoCacheTTL {
		h := append([]string(nil), videoCache.hosts...)
		videoCache.Unlock()
		return h
	}
	stale := append([]string(nil), videoCache.hosts...)
	videoCache.Unlock()

	clients := []struct{ name, ver string }{{"IOS", "20.10.4"}, {"ANDROID_VR", "1.62.27"}}
	for _, c := range clients {
		hosts := p.playerHosts(ctx, c.name, c.ver)
		if len(hosts) > 0 {
			videoCache.Lock()
			videoCache.hosts, videoCache.at = hosts, time.Now()
			videoCache.Unlock()
			return hosts
		}
	}
	return stale // API не ответил – лучше старые хосты, чем никаких
}

func (p *Prober) playerHosts(ctx context.Context, client, ver string) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body := fmt.Sprintf(`{"videoId":"dQw4w9WgXcQ","context":{"client":{"clientName":%q,"clientVersion":%q,"hl":"ru","gl":"RU"}}}`, client, ver)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://www.youtube.com/youtubei/v1/player?prettyPrint=false", strings.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", p.UserAgent)
	resp, err := p.client("www.youtube.com").Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil && len(b) == 0 {
		return nil
	}
	return pickHosts(reRRHost.FindAllString(string(b), -1), 3)
}

// pickHosts – до n хостов, по одному на sn-кластер, в порядке появления.
func pickHosts(all []string, n int) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range all {
		cl := h[strings.Index(h, "---")+3:]
		if seen[cl] {
			continue
		}
		seen[cl] = true
		out = append(out, h)
		if len(out) == n {
			break
		}
	}
	return out
}
