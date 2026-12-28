// Package tgrelay – прозрачный ретранслятор Telegram через WebSocket.
//
// Роутер заворачивает TCP из домашней сети к сетям Telegram на этот сервер.
// Клиенту ничего настраивать не надо: прямое соединение с DC начинается с
// заголовка obfuscated2, ключи которого лежат в нём же, – по нему видно номер DC.
// Поток без изменений уходит внутри WebSocket на /apiws, как у Telegram Web:
//
//  1. kws{N}.web.telegram.org на 149.154.167.220 (только DC2 и DC4);
//  2. kws{N}.<домен> через Cloudflare (домены tg-ws-proxy);
//  3. обычный TCP к DC (на случай, если всё остальное не отвечает).
//
// Всё, что не похоже на MTProto (например HTTPS к сайтам на IP Telegram),
// уходит напрямую по исходному адресу назначения.
//
// Эндпоинты, заголовки и фиксированный адрес – как в Flowseal/tg-ws-proxy (MIT)
// и xkeen-nfqws2-combine (MIT).
package tgrelay

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ztune/internal/mtproto"
	"ztune/internal/netx"
)

const (
	wsFixedAddr = "149.154.167.220"
	wsGUID      = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	opCont      = 0
	opText      = 1
	opBinary    = 2
	opClose     = 8
	opPing      = 9
	opPong      = 10
	backoff     = 5 * time.Minute // первая пауза; при повторных отказах удваивается до maxBackoff
	maxBackoff  = time.Hour
	cfBackoff   = 2 * time.Minute // столько провайдер держит адрес Cloudflare закрытым после сорванного TLS
)

// Stats – счётчики для админки.
type Stats struct {
	WS, CF, Direct, Passthrough, Failed, Active int64
	Pooled                                      int64 // из них CF-каналы, взятые из пула готовых
}

// counters – живые счётчики. Именно atomic.Int64, а не int64 с atomic.AddInt64: на 32-битных
// процессорах (mipsel, arm) обычное поле int64 может лечь по адресу не кратно 8, и это паника.
type counters struct {
	WS, CF, Direct, Passthrough, Failed, Active, Pooled atomic.Int64
}

// Relay – сервер ретранслятора.
type Relay struct {
	Listen string
	D      *netx.Dialer
	Log    func(string)

	mu      sync.Mutex
	cf      []string // домены Cloudflare
	cfRTT   map[string]time.Duration
	blocked map[string]time.Time // маршрут → до какого времени не пробовать
	fails   map[string]int       // маршрут → отказов подряд
	wsOK    atomic.Bool          // прямой WS подтверждён фоновой проверкой
	pool    *wsPool
	tlsC    tls.ClientSessionCache // возобновление TLS-сессий: повторный вход к Cloudflare на круг короче
	logged  map[string]time.Time   // вид ошибки → когда писали в журнал
	stats   counters
	recheck chan struct{} // проверить домены Cloudflare сейчас
}

// New создаёт ретранслятор.
func New(listen string, d *netx.Dialer, logf func(string)) *Relay {
	if logf == nil {
		logf = func(string) {}
	}
	return &Relay{Listen: listen, D: d, Log: logf, cfRTT: map[string]time.Duration{}, blocked: map[string]time.Time{}, fails: map[string]int{}, logged: map[string]time.Time{},
		recheck: make(chan struct{}, 1), pool: newPool(), tlsC: tls.NewLRUClientSessionCache(64)}
}

// SetCF обновляет список Cloudflare-доменов.
func (r *Relay) SetCF(domains []string) {
	r.mu.Lock()
	same := slices.Equal(r.cf, domains)
	r.cf = append([]string(nil), domains...)
	r.mu.Unlock()
	if !same {
		r.kick()
	}
}

// kick просит watchCF проверить домены, не дожидаясь срока.
func (r *Relay) kick() {
	select {
	case r.recheck <- struct{}{}:
	default:
	}
}

// Stats возвращает счётчики.
func (r *Relay) Stats() Stats {
	return Stats{
		WS: r.stats.WS.Load(), CF: r.stats.CF.Load(),
		Direct: r.stats.Direct.Load(), Passthrough: r.stats.Passthrough.Load(),
		Failed: r.stats.Failed.Load(), Active: r.stats.Active.Load(),
		Pooled: r.stats.Pooled.Load(),
	}
}

// Serve принимает соединения до отмены ctx.
func (r *Relay) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp4", r.Listen)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); ln.Close() }()
	r.Log("telegram-ws: слушаю " + r.Listen)
	// Прямой WS у провайдера обычно закрыт. Если пробовать его на каждом
	// соединении, все соединения Telegram в этот момент ждут таймаут 8–10 с.
	// Поэтому доступность проверяется только в фоне, а соединения клиентов
	// идут на прямой WS, лишь когда проверка его подтвердила.
	go r.watchWS(ctx)
	go r.watchCF(ctx)
	go r.janitor(ctx)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go r.handle(ctx, c)
	}
}

// logRare пишет ошибку вида kind не чаще раза в минуту.
func (r *Relay) logRare(kind, msg string) {
	r.mu.Lock()
	if time.Since(r.logged[kind]) < time.Minute {
		r.mu.Unlock()
		return
	}
	r.logged[kind] = time.Now()
	r.mu.Unlock()
	r.Log(msg)
}

func (r *Relay) isBlocked(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Before(r.blocked[key])
}

// block откладывает маршрут. Если он отказывает раз за разом (как прямой WS,
// который провайдер режет по IP), пауза растёт, чтобы каждое новое соединение
// не ждало таймаут.
func (r *Relay) block(key string) {
	r.mu.Lock()
	r.fails[key]++
	d := backoff
	for i := 1; i < r.fails[key] && d < maxBackoff; i++ {
		d *= 2
	}
	if d > maxBackoff {
		d = maxBackoff
	}
	if strings.HasPrefix(key, "cf:") {
		d = cfBackoff
	}
	r.blocked[key] = time.Now().Add(d)
	r.mu.Unlock()
}

// watchWS раз в 10 минут проверяет прямой WS (DC2) и включает или выключает его для клиентов.
func (r *Relay) watchWS(ctx context.Context) {
	for {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		ws, err := r.openWS(cctx, wsFixedAddr, wsHosts(2, false))
		cancel()
		ok := err == nil
		if ok {
			ws.c.Close()
		}
		if was := r.wsOK.Swap(ok); was != ok {
			if ok {
				r.Log("telegram-ws: прямой WS доступен")
			} else {
				r.Log("telegram-ws: прямой WS закрыт, работаю через Cloudflare")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Minute):
		}
	}
}

// RetryCF снимает паузы с доменов Cloudflare: стратегия сменилась, прежние отказы ничего не значат.
func (r *Relay) RetryCF() {
	defer r.kick()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.cf {
		silent.Delete(d)
	}
	for k := range r.blocked {
		if strings.HasPrefix(k, "cf:") {
			delete(r.blocked, k)
			delete(r.fails, k)
		}
	}
}

func (r *Relay) unblock(key string) {
	r.mu.Lock()
	delete(r.fails, key)
	delete(r.blocked, key)
	r.mu.Unlock()
}

func (r *Relay) handle(ctx context.Context, client net.Conn) {
	defer client.Close()
	r.stats.Active.Add(1)
	defer r.stats.Active.Add(-1)
	orig := originalDst(client) // "ip:port" или ""
	_ = client.SetReadDeadline(time.Now().Add(30 * time.Second))
	header := make([]byte, 64)
	n, err := io.ReadFull(client, header)
	if err != nil && n == 0 {
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	header = header[:n]
	rawDC, ok := mtproto.ReadHeader(header)
	if !ok || n < 64 {
		r.passthrough(ctx, client, orig, header)
		return
	}
	dc, media := rawDC, false
	if dc < 0 {
		dc, media = -dc, true
	}
	if _, known := mtproto.DataCenters[dc]; !known {
		// Telegram для Android без прокси оставляет на месте номера случайные байты: DC виден только по адресу
		dc, media = mtproto.DCByAddr(orig), false
		if dc == 0 {
			r.logRare("dc", "telegram-ws: не знаю DC для "+orig+", иду напрямую")
			r.passthrough(ctx, client, orig, header)
			return
		}
		header = mtproto.SetDC(header, dc)
	}
	label := fmt.Sprintf("DC%d", dc)
	if media {
		label += "m"
	}
	// 1. прямой WebSocket (DC2/DC4)
	if dc == 2 || dc == 4 {
		if r.wsOK.Load() {
			if ws, err := r.openWS(ctx, wsFixedAddr, wsHosts(dc, media)); err == nil {
				r.stats.WS.Add(1)
				r.pipeWS(client, ws, header, false)
				return
			} else {
				r.wsOK.Store(false)
				r.logRare("ws", label+": прямой WS не открылся: "+err.Error())
			}
		}
	}
	// 2. Cloudflare: сначала готовый канал из пула, потом новый
	if ws := r.pool.take(dc); ws != nil {
		r.refill(ctx, dc)
		if err := ws.writeFrame(opBinary, header); err == nil {
			r.stats.CF.Add(1)
			r.stats.Pooled.Add(1)
			r.pipeWS(client, ws, header, true)
			return
		}
		ws.c.Close()
	}
	ws, _, err := r.openCF(ctx, dc)
	if err == nil {
		r.refill(ctx, dc)
		r.stats.CF.Add(1)
		r.pipeWS(client, ws, header, false)
		return
	}
	r.logRare("cf", label+": Cloudflare не открылся: "+err.Error())
	// 3. прямой TCP
	addr := orig
	if addr == "" {
		addr = net.JoinHostPort(mtproto.DataCenters[dc], "443")
	}
	if r.isBlocked("tcp:" + addr) {
		r.stats.Failed.Add(1)
		return
	}
	up, err := r.D.DialTCP(ctx, addr)
	if err != nil {
		r.block("tcp:" + addr)
		r.stats.Failed.Add(1)
		r.logRare("all", label+": все пути недоступны: "+err.Error())
		return
	}
	defer up.Close()
	r.stats.Direct.Add(1)
	if _, err := up.Write(header); err != nil {
		return
	}
	pipe(client, up)
}

// passthrough – не MTProto: просто соединить с исходным адресом.
func (r *Relay) passthrough(ctx context.Context, client net.Conn, orig string, first []byte) {
	if orig == "" {
		return
	}
	up, err := r.D.DialTCP(ctx, orig)
	if err != nil {
		r.logRare("pass", "telegram-ws: напрямую к "+orig+" не вышло: "+err.Error())
		return
	}
	defer up.Close()
	r.stats.Passthrough.Add(1)
	if len(first) > 0 {
		if _, err := up.Write(first); err != nil {
			return
		}
	}
	pipe(client, up)
}

func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	// второе направление даём доработать недолго
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func wsHosts(dc int, media bool) []string {
	h := fmt.Sprintf("kws%d.web.telegram.org", dc)
	if media {
		return []string{fmt.Sprintf("kws%d-1.web.telegram.org", dc), h}
	}
	return []string{h}
}

// errTCP - не дошли до адреса; стратегия обхода на это не влияет.
var errTCP = errors.New("tcp")

// IsTCP - соединение не открылось ещё до TLS.
func IsTCP(err error) bool { return errors.Is(err, errTCP) }

// wsConn – клиентская сторона WebSocket поверх TLS.
type wsConn struct {
	c   net.Conn
	br  *bufio.Reader
	dom string // домен Cloudflare, "" - прямой WS
	wm  sync.Mutex
}

// openWS: TCP к addr, TLS с SNI host, апгрейд на /apiws. Пробует хосты по очереди.
func (r *Relay) openWS(ctx context.Context, addr string, hosts []string) (*wsConn, error) {
	var last error
	for _, h := range hosts {
		ws, err := r.upgrade(ctx, addr, h)
		if err == nil {
			return ws, nil
		}
		last = err
	}
	return nil, last
}

func (r *Relay) upgrade(ctx context.Context, addr, host string) (*wsConn, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := r.D.DialTCP(ctx, net.JoinHostPort(addr, "443"))
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %w", host, errTCP, err)
	}
	dl, _ := ctx.Deadline()
	_ = raw.SetDeadline(dl)
	// X25519 без постквантовой части – ClientHello помещается в один пакет, как у tg-ws-proxy
	tc := tls.Client(raw, &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"},
		CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}, ClientSessionCache: r.tlsC})
	if err := tc.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, fmt.Errorf("%s: tls: %w", host, err)
	}
	kb := make([]byte, 16)
	_, _ = rand.Read(kb)
	key := base64.StdEncoding.EncodeToString(kb)
	req := "GET /apiws HTTP/1.1\r\nHost: " + host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: binary\r\n\r\n"
	if _, err := tc.Write([]byte(req)); err != nil {
		tc.Close()
		return nil, err
	}
	br := bufio.NewReader(tc)
	status, err := br.ReadString('\n')
	if err != nil {
		tc.Close()
		return nil, fmt.Errorf("%s: upgrade: %w", host, err)
	}
	accept := ""
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			tc.Close()
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "sec-websocket-accept") {
			accept = strings.TrimSpace(v)
		}
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	if !strings.Contains(status, " 101 ") || accept != base64.StdEncoding.EncodeToString(sum[:]) {
		tc.Close()
		return nil, fmt.Errorf("%s: %s", host, strings.TrimSpace(status))
	}
	_ = raw.SetDeadline(time.Time{})
	return &wsConn{c: tc, br: br}, nil
}

// order - домены Cloudflare в порядке проб: быстрые, ещё не пробованные, в конце те, что молчат.
func (r *Relay) order() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	doms := append([]string(nil), r.cf...)
	mute := map[string]bool{}
	for _, d := range doms {
		mute[d] = Silent(d)
	}
	sort.SliceStable(doms, func(i, j int) bool {
		if mi, mj := mute[doms[i]], mute[doms[j]]; mi != mj {
			return mj
		}
		a, aok := r.cfRTT[doms[i]]
		b, bok := r.cfRTT[doms[j]]
		if aok != bok {
			return aok
		}
		return a < b
	})
	return doms
}

// openCF пробует Cloudflare-домены: сначала самые быстрые по прошлым замерам.
func (r *Relay) openCF(ctx context.Context, dc int) (*wsConn, string, error) {
	doms := r.order()
	if len(doms) == 0 {
		return nil, "", errors.New("нет CF-доменов")
	}
	var last error
	tried := 0
	for _, d := range doms {
		if tried >= 4 || ctx.Err() != nil {
			break
		}
		if r.isBlocked("cf:" + d) {
			continue
		}
		tried++
		host := fmt.Sprintf("kws%d.%s", dc, d)
		start := time.Now()
		ws, err := r.upgrade(ctx, host, host)
		if err != nil {
			r.block("cf:" + d)
			last = err
			continue
		}
		r.mu.Lock()
		r.cfRTT[d] = time.Since(start)
		r.mu.Unlock()
		ws.dom = d
		return ws, d, nil
	}
	if last == nil {
		last = errors.New("все CF-домены на паузе")
	}
	return nil, "", last
}

func (w *wsConn) writeFrame(op byte, payload []byte) error {
	w.wm.Lock()
	defer w.wm.Unlock()
	hdr := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	hdr = append(hdr, mask...)
	buf := make([]byte, len(hdr)+n)
	copy(buf, hdr)
	for i := 0; i < n; i++ {
		buf[len(hdr)+i] = payload[i] ^ mask[i&3]
	}
	_, err := w.c.Write(buf)
	return err
}

// readFrame возвращает опкод и полезную нагрузку (сервер не маскирует).
func (w *wsConn) readFrame() (byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(w.br, h[:]); err != nil {
		return 0, nil, err
	}
	op := h[0] & 0x0f
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(w.br, b[:]); err != nil {
			return 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(w.br, b[:]); err != nil {
			return 0, nil, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > 16<<20 {
		return 0, nil, errors.New("слишком большой WS-фрейм")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(w.br, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(w.br, p); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range p {
			p[i] ^= mask[i&3]
		}
	}
	return op, p, nil
}

// pipeWS гоняет поток клиента внутри WebSocket в обе стороны: один MTProto-пакет – один кадр.
// sent – заголовок уже ушёл.
func (r *Relay) pipeWS(client net.Conn, ws *wsConn, header []byte, sent bool) {
	defer ws.c.Close()
	if !sent {
		if err := ws.writeFrame(opBinary, header); err != nil {
			return
		}
	}
	start := time.Now()
	var asked, answered atomic.Bool
	done := make(chan struct{}, 2)
	go func() { // клиент → WS
		defer func() { done <- struct{}{} }()
		split := mtproto.NewSplitter(header)
		send := func(frames [][]byte) bool {
			for _, f := range frames {
				if ws.writeFrame(opBinary, f) != nil {
					return false
				}
			}
			return true
		}
		buf := make([]byte, 64<<10)
		for {
			n, err := client.Read(buf)
			if n > 0 {
				asked.Store(true)
			}
			if n > 0 && !send(split.Push(buf[:n])) {
				return
			}
			if err != nil {
				send(split.Rest())
				_ = ws.writeFrame(opClose, []byte{0x03, 0xe8})
				return
			}
		}
	}()
	go func() { // WS → клиент
		for {
			op, p, err := ws.readFrame()
			if err != nil {
				break
			}
			switch op {
			case opBinary, opCont, opText:
				answered.Store(true)
				if _, err := client.Write(p); err != nil {
					done <- struct{}{}
					return
				}
			case opPing:
				_ = ws.writeFrame(opPong, p)
			case opClose:
				done <- struct{}{}
				return
			}
		}
		done <- struct{}{}
	}()
	<-done
	// клиент спрашивал, ждал и ушёл без единого байта: домен не доводит данные до Telegram
	if ws.dom != "" && asked.Load() && !answered.Load() && time.Since(start) > replyWait {
		silent.Store(ws.dom, time.Now())
	}
}
