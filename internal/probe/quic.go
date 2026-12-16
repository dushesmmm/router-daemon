package probe

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

// quicSaltV1 – initial_salt QUIC v1 (RFC 9001, 5.2).
var quicSaltV1 = []byte{0x38, 0x76, 0x2c, 0xf7, 0xf5, 0x59, 0x34, 0xb3, 0x4d, 0x17, 0x9a, 0xe6, 0xa4, 0xc8, 0x0c, 0xad, 0xcc, 0xbb, 0x7f, 0x0a}

// quicClientKeys – ключ, IV и ключ защиты заголовка для клиентских Initial-пакетов.
func quicClientKeys(dcid []byte) (key, iv, hp []byte, err error) {
	initial, err := hkdf.Extract(sha256.New, dcid, quicSaltV1)
	if err != nil {
		return nil, nil, nil, err
	}
	secret, err := hkdfLabel(initial, "client in", 32)
	if err != nil {
		return nil, nil, nil, err
	}
	if key, err = hkdfLabel(secret, "quic key", 16); err != nil {
		return
	}
	if iv, err = hkdfLabel(secret, "quic iv", 12); err != nil {
		return
	}
	hp, err = hkdfLabel(secret, "quic hp", 16)
	return
}

// hkdfLabel – HKDF-Expand-Label из TLS 1.3 с пустым контекстом.
func hkdfLabel(secret []byte, label string, n int) ([]byte, error) {
	full := "tls13 " + label
	info := make([]byte, 0, 4+len(full))
	info = binary.BigEndian.AppendUint16(info, uint16(n))
	info = append(info, byte(len(full)))
	info = append(info, full...)
	info = append(info, 0)
	return hkdf.Expand(sha256.New, secret, string(info), n)
}

func appendVarint(b []byte, v uint64) []byte {
	switch {
	case v < 1<<6:
		return append(b, byte(v))
	case v < 1<<14:
		return binary.BigEndian.AppendUint16(b, uint16(v)|0x4000)
	case v < 1<<30:
		return binary.BigEndian.AppendUint32(b, uint32(v)|0x80000000)
	}
	return binary.BigEndian.AppendUint64(b, v|0xc0<<56)
}

// quicClientHello – ClientHello для QUIC от crypto/tls (с ALPN h3 и транспортными параметрами).
func quicClientHello(ctx context.Context, host string, scid []byte) ([]byte, error) {
	// только X25519: с гибридным ML-KEM ClientHello не влезает в один пакет 1200-1500 байт
	q := tls.QUICClient(&tls.QUICConfig{TLSConfig: &tls.Config{ServerName: host, NextProtos: []string{"h3"},
		MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519}}})
	defer q.Close()
	// initial_source_connection_id обязателен для клиента; остальное – чтобы сервер не обиделся
	var tp []byte
	param := func(id uint64, val []byte) {
		tp = appendVarint(tp, id)
		tp = appendVarint(tp, uint64(len(val)))
		tp = append(tp, val...)
	}
	param(0x0f, scid)                     // initial_source_connection_id
	param(0x04, appendVarint(nil, 1<<20)) // initial_max_data
	param(0x05, appendVarint(nil, 1<<18)) // initial_max_stream_data_bidi_local
	param(0x08, appendVarint(nil, 16))    // initial_max_streams_bidi
	param(0x01, appendVarint(nil, 30000)) // max_idle_timeout, мс
	q.SetTransportParameters(tp)
	if err := q.Start(ctx); err != nil {
		return nil, err
	}
	for {
		ev := q.NextEvent()
		switch ev.Kind {
		case tls.QUICNoEvent:
			return nil, errors.New("crypto/tls не выдал ClientHello")
		case tls.QUICWriteData:
			if ev.Level == tls.QUICEncryptionLevelInitial {
				return append([]byte(nil), ev.Data...), nil
			}
		}
	}
}

// quicInitial собирает клиентский Initial-пакет (≥1200 байт) с ClientHello в CRYPTO.
func quicInitial(dcid, scid, hello []byte) ([]byte, error) {
	key, iv, hpKey, err := quicClientKeys(dcid)
	if err != nil {
		return nil, err
	}
	const pnLen = 4
	payload := appendVarint([]byte{0x06, 0x00}, uint64(len(hello))) // CRYPTO, offset 0
	payload = append(payload, hello...)
	hdr := []byte{0xc0 | (pnLen - 1), 0, 0, 0, 1}
	hdr = append(hdr, byte(len(dcid)))
	hdr = append(hdr, dcid...)
	hdr = append(hdr, byte(len(scid)))
	hdr = append(hdr, scid...)
	hdr = append(hdr, 0) // токена нет
	// добить PADDING до 1200 байт датаграммы; поле Length – всегда 2 байта
	if need := 1200 - (len(hdr) + 2 + pnLen + len(payload) + 16); need > 0 {
		payload = append(payload, make([]byte, need)...)
	}
	hdr = binary.BigEndian.AppendUint16(hdr, uint16(pnLen+len(payload)+16)|0x4000)
	pnOff := len(hdr)
	hdr = append(hdr, 0, 0, 0, 0) // номер пакета 0

	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	// номер пакета 0, поэтому nonce = iv
	pkt := aead.Seal(append([]byte(nil), hdr...), iv, payload, hdr)

	hp, err := aes.NewCipher(hpKey)
	if err != nil {
		return nil, err
	}
	mask := make([]byte, 16)
	hp.Encrypt(mask, pkt[pnOff+4:pnOff+4+16])
	pkt[0] ^= mask[0] & 0x0f
	for i := 0; i < pnLen; i++ {
		pkt[pnOff+i] ^= mask[1+i]
	}
	return pkt, nil
}

// quic шлёт настоящий QUIC Initial на host:443 и ждёт любой ответ с длинным заголовком
// (Initial, Retry или Version Negotiation). Это проверяет, что UDP 443 до сервера проходит
// и DPI не глушит QUIC; HTTP/3 целиком не поднимается.
func (p *Prober) quic(ctx context.Context, host string) Result {
	ips, err := p.D.LookupIPv4(ctx, host)
	if err != nil || len(ips) == 0 {
		return Result{Stage: "dns", Err: short(err)}
	}
	c, err := p.D.DialUDP(ctx, net.JoinHostPort(ips[0], "443"))
	if err != nil {
		return Result{Stage: "connect", Err: short(err)}
	}
	defer c.Close()
	dcid, scid := make([]byte, 8), make([]byte, 8)
	_, _ = rand.Read(dcid)
	_, _ = rand.Read(scid)
	hello, err := quicClientHello(ctx, host, scid)
	if err != nil {
		return Result{Stage: "tls", Err: short(err)}
	}
	pkt, err := quicInitial(dcid, scid, hello)
	if err != nil {
		return Result{Stage: "tls", Err: short(err)}
	}
	buf := make([]byte, 2048)
	for i := 0; i < 3; i++ {
		if _, err := c.Write(pkt); err != nil {
			return Result{Stage: "connect", Err: short(err)}
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := c.Read(buf)
		if err == nil && n > 0 && buf[0]&0x80 != 0 {
			return Result{OK: true, Bytes: int64(n)}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return Result{Stage: "timeout", Err: fmt.Sprintf("%s (%s) не ответил на QUIC Initial", host, ips[0])}
}
