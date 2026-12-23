// Package mtproto – минимум MTProto для роутера: заголовок obfuscated2 и проба рукопожатия.
//
// Клиент Telegram, который ходит в DC напрямую (без прокси-секрета), начинает
// каждое TCP-соединение с 64-байтного заголовка obfuscated2. Ключи AES-256-CTR
// берутся из самого заголовка, поэтому роутер может прочитать номер DC без
// настройки клиента (байты 60–61, знак минус – медиа-DC).
package mtproto

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

var (
	TagAbridged     = [4]byte{0xef, 0xef, 0xef, 0xef}
	TagIntermediate = [4]byte{0xee, 0xee, 0xee, 0xee}
	TagPadded       = [4]byte{0xdd, 0xdd, 0xdd, 0xdd}
)

// DataCenters – адреса боевых DC (IPv4), как зашиты в официальных клиентах.
var DataCenters = map[int]string{
	1: "149.154.175.53",
	2: "149.154.167.51",
	3: "149.154.175.100",
	4: "149.154.167.91",
	5: "91.108.56.130",
	// DC203 – CDN, как в tg-ws-proxy
	203: "91.105.192.100",
}

// Networks – сети Telegram, соединения к которым роутер заворачивает на ретранслятор.
var Networks = []string{
	"91.105.192.0/23", "91.108.4.0/22", "91.108.8.0/21", "91.108.16.0/21",
	"91.108.56.0/22", "95.161.64.0/20", "149.154.160.0/20", "185.76.151.0/24",
}

func ctr(key, iv []byte) cipher.Stream {
	b, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // ключ всегда 32 байта
	}
	return cipher.NewCTR(b, iv)
}

// ReadHeader расшифровывает заголовок клиента. Возвращает номер DC со знаком
// (минус – медиа) и true, если это obfuscated2 прямого соединения.
func ReadHeader(h []byte) (dc int, ok bool) {
	if len(h) < 64 {
		return 0, false
	}
	plain := make([]byte, 64)
	ctr(h[8:40], h[40:56]).XORKeyStream(plain, h[:64])
	var tag [4]byte
	copy(tag[:], plain[56:60])
	if tag != TagAbridged && tag != TagIntermediate && tag != TagPadded {
		return 0, false
	}
	return int(int16(binary.LittleEndian.Uint16(plain[60:62]))), true
}

var forbiddenStarts = [][]byte{
	[]byte("HEAD"), []byte("POST"), []byte("GET "), []byte("OPTI"), []byte("PUT "),
	{0xdd, 0xdd, 0xdd, 0xdd}, {0xee, 0xee, 0xee, 0xee}, {0x16, 0x03, 0x01, 0x02},
}

// MakeHeader строит клиентский заголовок для DC и возвращает его вместе с шифратором и дешифратором.
func MakeHeader(dc int) (header []byte, enc, dec cipher.Stream) {
	init := make([]byte, 64)
	for {
		_, _ = rand.Read(init)
		if init[0] == 0xef || init[4]|init[5]|init[6]|init[7] == 0 {
			continue
		}
		bad := false
		for _, f := range forbiddenStarts {
			if string(init[:4]) == string(f) {
				bad = true
			}
		}
		if !bad {
			break
		}
	}
	copy(init[56:60], TagAbridged[:])
	binary.LittleEndian.PutUint16(init[60:62], uint16(int16(dc)))
	enc = ctr(init[8:40], init[40:56])
	rev := make([]byte, 48)
	for i := 0; i < 48; i++ {
		rev[i] = init[55-i]
	}
	dec = ctr(rev[:32], rev[32:48])
	encrypted := make([]byte, 64)
	enc.XORKeyStream(encrypted, init)
	header = append(append([]byte{}, init[:56]...), encrypted[56:64]...)
	return header, enc, dec
}

const (
	reqPQMulti = 0xbe7e8ef1
	resPQ      = 0x05162463
)

// Handshake делает req_pq_multi → resPQ по abridged-транспорту на уже открытом соединении.
// "ok" – DC ответил правильно, иначе код причины.
func Handshake(ctx context.Context, conn net.Conn, dc int) string {
	wait := 6 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		wait = time.Until(dl)
	}
	_, st := Talk(ctx, conn, dc, 1, wait)
	return st
}

// Talk повторяет req_pq_multi → resPQ n раз в одном соединении, на каждый ответ ждёт не дольше wait.
// Возвращает число верных ответов и "ok" или код причины. Один ответ ещё не значит, что канал живой:
// провайдер может заглушить его после первых пакетов.
func Talk(ctx context.Context, conn net.Conn, dc, n int, wait time.Duration) (int, string) {
	header, enc, dec := MakeHeader(dc)
	for i := 0; i < n; i++ {
		dl := time.Now().Add(wait)
		if d, ok := ctx.Deadline(); ok && d.Before(dl) {
			dl = d
		}
		_ = conn.SetDeadline(dl)
		if st := ask(conn, header, enc, dec); st != "ok" {
			return i, st
		}
		header = nil // только в начале соединения
	}
	return n, "ok"
}

func ask(conn net.Conn, header []byte, enc, dec cipher.Stream) string {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	body := make([]byte, 4+16)
	binary.LittleEndian.PutUint32(body, reqPQMulti)
	copy(body[4:], nonce)
	msg := make([]byte, 8+8+4)
	now := time.Now()
	binary.LittleEndian.PutUint64(msg[8:], uint64(now.Unix()<<32|int64(now.Nanosecond())&^3))
	binary.LittleEndian.PutUint32(msg[16:], uint32(len(body)))
	msg = append(msg, body...)
	pkt := append([]byte{byte(len(msg) / 4)}, msg...)
	encPkt := make([]byte, len(pkt))
	enc.XORKeyStream(encPkt, pkt)
	// одной записью, как настоящие клиенты: DPI видит заголовок и данные вместе
	if _, err := conn.Write(append(header, encPkt...)); err != nil {
		return "write"
	}
	read := func(n int) ([]byte, error) {
		b := make([]byte, n)
		if _, err := io.ReadFull(conn, b); err != nil {
			return nil, err
		}
		dec.XORKeyStream(b, b)
		return b, nil
	}
	first, err := read(1)
	if err != nil {
		return errCode(err)
	}
	length := int(first[0]) * 4
	if first[0] == 0x7f {
		l3, err := read(3)
		if err != nil {
			return errCode(err)
		}
		length = int(uint32(l3[0])|uint32(l3[1])<<8|uint32(l3[2])<<16) * 4
	}
	if length == 4 {
		return "server-error"
	}
	if length < 40 || length > 4096 {
		return "bad-length"
	}
	reply, err := read(length)
	if err != nil {
		return errCode(err)
	}
	if binary.LittleEndian.Uint32(reply[20:24]) != resPQ {
		return "bad-reply"
	}
	if string(reply[24:40]) != string(nonce) {
		return "bad-nonce"
	}
	return "ok"
}

func errCode(err error) string {
	var ne net.Error
	switch {
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "closed"
	}
	if s := err.Error(); len(s) > 0 && (contains(s, "reset")) {
		return "reset"
	}
	return "network-error"
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
