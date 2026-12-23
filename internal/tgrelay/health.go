package tgrelay

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"ztune/internal/mtproto"
	"ztune/internal/netx"
)

// Домен Cloudflare может принимать WebSocket и при этом не доводить данные до Telegram: сломан сам домен или
// соединение заглушил провайдер. Ни код 101, ни первый ответ этого не показывают: 23.12.2026 со стратегией
// seqovl=681 канал глох после одного ответа. Поэтому домены проверяются разговором из checkTalk запросов.

const (
	checkEvery = 10 * time.Minute
	checkPar   = 4 // проверок сразу: пачка соединений к Cloudflare сама вызывает блокировку
	silentFor  = 30 * time.Minute
	replyWait  = 4 * time.Second // молчание дольше - канал заглох
	checkTalk  = 12
)

// silent: домен → когда не довёл данные до Telegram.
var silent sync.Map

// Silent - домен недавно открывался, но молчал.
func Silent(domain string) bool {
	v, ok := silent.Load(domain)
	return ok && time.Since(v.(time.Time)) < silentFor
}

// wsStream - WebSocket как обычное соединение для mtproto.Handshake.
type wsStream struct {
	net.Conn
	ws    *wsConn
	rest  []byte
	begun bool // заголовок ушёл
}

// Write: заголовок obfuscated2 и пакет уходят разными кадрами, как в pipeWS.
func (s *wsStream) Write(p []byte) (int, error) {
	n := len(p)
	if !s.begun && n > 64 {
		if err := s.ws.writeFrame(opBinary, p[:64]); err != nil {
			return 0, err
		}
		p = p[64:]
	}
	s.begun = true
	return n, s.ws.writeFrame(opBinary, p)
}

func (s *wsStream) Read(p []byte) (int, error) {
	for len(s.rest) == 0 {
		op, b, err := s.ws.readFrame()
		if err != nil {
			return 0, err
		}
		switch op {
		case opBinary, opCont, opText:
			s.rest = b
		case opClose:
			return 0, net.ErrClosed
		}
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

// CheckDomain проверяет путь к DC через домен тем же соединением, каким ходят клиенты.
// open - WebSocket открылся; err == nil - Telegram ответил.
func CheckDomain(ctx context.Context, d *netx.Dialer, domain string, dc int) (open bool, err error) {
	return New("", d, nil).check(ctx, domain, dc)
}

func (r *Relay) check(ctx context.Context, domain string, dc int) (bool, error) {
	host := fmt.Sprintf("kws%d.%s", dc, domain)
	ws, err := r.upgrade(ctx, host, host)
	if err != nil {
		return false, err
	}
	defer ws.c.Close()
	if n, st := mtproto.Talk(ctx, &wsStream{Conn: ws.c, ws: ws}, dc, checkTalk, replyWait); st != "ok" {
		return true, fmt.Errorf("%s: канал заглох, ответов %d из %d (%s)", host, n, checkTalk, st)
	}
	return true, nil
}

// watchCF проверяет домены по кругу; recheck просит сделать это сразу.
func (r *Relay) watchCF(ctx context.Context) {
	last := -1
	for {
		r.mu.Lock()
		doms := append([]string(nil), r.cf...)
		r.mu.Unlock()
		var wg sync.WaitGroup
		var mu sync.Mutex
		sem := make(chan struct{}, checkPar)
		good, mute := 0, 0
		for _, d := range doms {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				open, err := r.check(ctx, d, 2)
				if ctx.Err() != nil {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					good++
					silent.Delete(d)
					r.unblock("cf:" + d)
				case open:
					mute++
					silent.Store(d, time.Now())
				}
			}()
		}
		wg.Wait()
		if ctx.Err() == nil && len(doms) > 0 && good != last {
			last = good
			r.Log(fmt.Sprintf("telegram-ws: отвечает доменов Cloudflare %d из %d (открываются, но молчат: %d)", good, len(doms), mute))
		}
		select {
		case <-ctx.Done():
			return
		case <-r.recheck:
		case <-time.After(checkEvery):
		}
	}
}
