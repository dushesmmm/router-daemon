package tune

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"ztune/internal/engine"
	"ztune/internal/netx"
	"ztune/internal/probe"
)

// Поиск адресов Google, закрытых целиком (см. engine/window.go). Смотрим, к каким адресам ходят устройства
// дома, и пробуем их боевым обходом. Не отвечает - включаем приём с окном и пробуем ещё раз:
// помогло - оставляем, нет - убираем.

const (
	windowKeep  = 7 * 24 * time.Hour // потом адрес выпадает и, если всё ещё закрыт, найдётся заново
	windowAgain = time.Hour          // проверенную группу раньше не трогаем
	windowMax   = 256
	windowBatch = 12 // групп за один заход
	windowTries = 8  // фильтр режет не каждое соединение, на закрытом адресе проходит и половина
	windowFails = 2  // здоровый адрес не срывается вообще (замер: 96 из 96)
	windowSNI   = "redirector.googlevideo.com"
)

// Сети Google, где живут YouTube и видео. Кэши в сетях провайдеров сюда не входят, их так не режут.
var googleNets = parseNets("64.233.160.0/19", "66.102.0.0/20", "72.14.192.0/18", "74.125.0.0/16", "108.177.0.0/17",
	"142.250.0.0/15", "172.217.0.0/16", "172.253.0.0/16", "173.194.0.0/16", "192.178.0.0/15", "209.85.128.0/17",
	"216.58.192.0/19", "216.239.32.0/19")

func parseNets(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// googleGroups - из таблицы соединений: группа из 32 адресов → адрес, к которому ходили по 443.
func googleGroups(r io.Reader) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, " dport=443 ") {
			continue
		}
		_, rest, ok := strings.Cut(line, " dst=")
		if !ok {
			continue
		}
		s, _, _ := strings.Cut(rest, " ")
		ip, err := netip.ParseAddr(s)
		if err != nil || !slices.ContainsFunc(googleNets, func(n netip.Prefix) bool { return n.Contains(ip) }) {
			continue
		}
		g, _ := ip.Prefix(27)
		if _, ok := out[g.String()]; !ok {
			out[g.String()] = s
		}
	}
	return out
}

// tlsCut - рукопожатия к адресу срываются. dead - адрес не отвечает даже по TCP, окно тут ни при чём.
func tlsCut(ctx context.Context, d *netx.Dialer, ip string) (cut, dead bool) {
	fails := 0
	for range windowTries {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		c, err := d.DialTCP(cctx, net.JoinHostPort(ip, "443"))
		if err != nil {
			cancel()
			return false, true
		}
		// сертификат не важен: адрес может обслуживать другой сервис Google, смотрим только, прошёл ли ответ
		if tls.Client(c, &tls.Config{ServerName: windowSNI, InsecureSkipVerify: true}).HandshakeContext(cctx) != nil {
			fails++
		}
		c.Close()
		cancel()
		if fails == windowFails {
			return true, false
		}
	}
	return false, false
}

// LearnWindow - один заход. Вызывается часто, поэтому без новых адресов ничего не делает.
func (e *Env) LearnWindow(ctx context.Context) {
	if !e.busy.TryLock() {
		return
	}
	defer e.busy.Unlock()
	e.learnWindow(ctx, false)
}

// videoGroups - группы адресов, с которых видео отдают нашей пробе. Сеть тут любая, не только googleNets.
func (e *Env) videoGroups(ctx context.Context) map[string]string {
	out := map[string]string{}
	for _, h := range probe.VideoHosts() {
		ips, _ := e.Prod.D.LookupIPv4(ctx, h)
		for _, s := range ips {
			if ip, err := netip.ParseAddr(s); err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() {
				g, _ := ip.Prefix(27)
				out[g.String()] = s
			}
		}
	}
	return out
}

// learnWindow вызывается под busy. force - YouTube упал: проверить и адреса видео, и те, что недавно были здоровы.
// true - включены новые группы.
func (e *Env) learnWindow(ctx context.Context, force bool) bool {
	if e.Prod == nil || !engine.HasWindow(e.Cfg) {
		return false
	}
	f, err := os.Open("/proc/net/nf_conntrack")
	if err != nil {
		return false
	}
	groups := googleGroups(f)
	f.Close()
	var video map[string]string
	if force {
		video = e.videoGroups(ctx)
	}

	now := time.Now()
	e.State.mu.Lock()
	if e.State.Window == nil {
		e.State.Window = map[string]time.Time{}
	}
	expired := false
	for g, t := range e.State.Window {
		if now.Sub(t) > windowKeep {
			delete(e.State.Window, g)
			expired = true
		}
	}
	full := len(e.State.Window) >= windowMax
	todo := map[string]string{}
	if e.windowSeen == nil {
		e.windowSeen = map[string]time.Time{}
	}
	for _, m := range []map[string]string{video, groups} { // видео первым: места в заходе может не хватить
		for g, ip := range m {
			if _, on := e.State.Window[g]; on || full || !force && now.Sub(e.windowSeen[g]) < windowAgain || len(todo) >= windowBatch {
				continue
			}
			todo[g] = ip
		}
	}
	e.State.mu.Unlock()

	if len(todo) == 0 && !expired || !engine.ProdRunning() {
		return false
	}
	check := func(m map[string]string, bad func(cut, dead bool) bool) map[string]string {
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		out := map[string]string{}
		for g, ip := range m {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if bad(tlsCut(ctx, e.Prod.D, ip)) {
					mu.Lock()
					out[g] = ip
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return out
	}
	closed := check(todo, func(cut, _ bool) bool { return cut })
	if ctx.Err() != nil {
		return false
	}
	for g := range todo {
		e.windowSeen[g] = now
	}
	if len(closed) == 0 && !expired {
		return false
	}
	set := func(m map[string]string, on bool) bool {
		e.State.mu.Lock()
		for g := range m {
			if on {
				e.State.Window[g] = now
			} else {
				delete(e.State.Window, g)
			}
		}
		nets := make([]string, 0, len(e.State.Window))
		for g := range e.State.Window {
			nets = append(nets, g)
		}
		e.State.mu.Unlock()
		slices.Sort(nets)
		if err := engine.WriteWindowNets(e.Cfg, nets); err != nil {
			e.Log("error", "список адресов YouTube не записался: %v", err)
			return false
		}
		if err := engine.FwUp(e.Cfg); err != nil {
			e.Log("error", "правила для адресов YouTube не встали: %v", err)
			return false
		}
		return true
	}
	if !set(closed, true) {
		set(closed, false)
		return false
	}
	if len(closed) == 0 {
		return false
	}
	time.Sleep(1500 * time.Millisecond) // nfqws2 перечитывает список по времени изменения файла
	useless := check(closed, func(cut, dead bool) bool { return cut || dead })
	if len(useless) > 0 {
		set(useless, false)
	}
	n := len(closed) - len(useless)
	if n > 0 {
		e.Log("info", "YouTube: закрытых групп адресов Google найдено %d, открыл через малое окно", n)
	}
	_ = e.State.Save()
	return n > 0
}
