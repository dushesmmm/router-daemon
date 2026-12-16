package probe

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"

	"ztune/internal/mtproto"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// ws проверяет честный WebSocket-апгрейд (101 + верный Sec-WebSocket-Accept).
func (p *Prober) ws(ctx context.Context, raw string) Result {
	u, err := url.Parse(raw)
	if err != nil {
		return Result{Stage: "config", Err: err.Error()}
	}
	host := u.Hostname()
	conn, err := p.D.DialTCP(ctx, host+":443")
	if err != nil {
		return Result{Stage: classify(err), Err: short(err)}
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	tc := tls.Client(conn, &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"}})
	if err := tc.HandshakeContext(ctx); err != nil {
		return Result{Stage: "tls", Err: short(err)}
	}
	keyb := make([]byte, 16)
	_, _ = rand.Read(keyb)
	key := base64.StdEncoding.EncodeToString(keyb)
	path := u.RequestURI()
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nUser-Agent: %s\r\n\r\n", path, host, key, p.UserAgent)
	if _, err := tc.Write([]byte(req)); err != nil {
		return Result{Stage: "net", Err: short(err)}
	}
	br := bufio.NewReader(tc)
	status, err := br.ReadString('\n')
	if err != nil {
		return Result{Stage: classify(err), Err: short(err)}
	}
	accept := ""
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return Result{Stage: classify(err), Err: short(err)}
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Accept") {
			accept = strings.TrimSpace(v)
		}
	}
	h := sha1.Sum([]byte(key + wsGUID))
	want := base64.StdEncoding.EncodeToString(h[:])
	if !strings.HasPrefix(status, "HTTP/1.1 101") || accept != want {
		return Result{Stage: "http", Err: strings.TrimSpace(status)}
	}
	// gateway сразу шлёт HELLO – прочитаем хоть что-то, это доказывает, что данные идут
	_ = tc.SetReadDeadline(time.Now().Add(4 * time.Second))
	b := make([]byte, 512)
	n, _ := br.Read(b)
	return Result{OK: true, Bytes: int64(n)}
}

// voice шлёт Discord IP Discovery (74 байта) на голосовые серверы и ждёт ответ с нашим SSRC.
// Адреса серверов роутер узнаёт из conntrack, когда кто-то в сети сидит в голосовом канале.
func (p *Prober) voice(ctx context.Context, endpoints []string) Result {
	if len(endpoints) == 0 {
		return Result{Skipped: true, Stage: "no-endpoints", Err: "адресов голосовых серверов пока нет – зайди в войс, роутер их запомнит"}
	}
	var last Result
	for _, ep := range endpoints[:min(len(endpoints), 3)] {
		last = p.voiceOne(ctx, ep)
		if last.OK {
			return last
		}
	}
	return last
}

func (p *Prober) voiceOne(ctx context.Context, ep string) Result {
	c, err := p.D.DialUDP(ctx, ep)
	if err != nil {
		return Result{Stage: "connect", Err: short(err)}
	}
	defer c.Close()
	ssrcb := make([]byte, 4)
	_, _ = rand.Read(ssrcb)
	ssrc := binary.BigEndian.Uint32(ssrcb)
	req := make([]byte, 74)
	binary.BigEndian.PutUint16(req[0:], 1)  // type: request
	binary.BigEndian.PutUint16(req[2:], 70) // length
	binary.BigEndian.PutUint32(req[4:], ssrc)
	for i := 0; i < 3; i++ {
		_, _ = c.Write(req)
		_ = c.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
		buf := make([]byte, 2048)
		n, err := c.Read(buf)
		if err == nil && n >= 8 &&
			binary.BigEndian.Uint16(buf[0:]) == 2 && binary.BigEndian.Uint16(buf[2:]) == 70 &&
			binary.BigEndian.Uint32(buf[4:]) == ssrc {
			return Result{OK: true, Bytes: int64(n)}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return Result{Stage: "timeout", Err: "голосовой сервер " + ep + " не ответил на IP Discovery"}
}

// mtproto проверяет, отвечает ли DC Telegram на req_pq_multi.
func (p *Prober) mtproto(ctx context.Context, endpoints []string) Result {
	if len(endpoints) == 0 {
		endpoints = []string{"2:149.154.167.51:443", "4:149.154.167.91:443"}
	}
	var last Result
	for _, ep := range endpoints {
		parts := strings.SplitN(ep, ":", 2)
		var dc int
		if _, err := fmt.Sscanf(parts[0], "%d", &dc); err != nil || len(parts) != 2 {
			return Result{Stage: "config", Err: "endpoint должен быть DC:IP:PORT"}
		}
		conn, err := p.D.DialTCP(ctx, parts[1])
		if err != nil {
			last = Result{Stage: classify(err), Err: short(err)}
			continue
		}
		st := mtproto.Handshake(ctx, conn, dc)
		conn.Close()
		if st == "ok" {
			return Result{OK: true}
		}
		last = Result{Stage: "mtproto", Err: st}
	}
	return last
}
