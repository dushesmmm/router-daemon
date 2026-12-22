package mtproto

import (
	"crypto/cipher"
	"encoding/binary"
)

// maxPacket – больше такого пакета клиент не шлёт (части файлов до 512 КБ).
const maxPacket = 2 << 20

// Splitter режет поток клиента по границам MTProto-пакетов. Telegram разбирает только первый пакет
// каждого WebSocket-кадра, остальные молча выбрасывает, поэтому в кадре должен быть ровно один.
// Содержимое не меняется: расшифровка нужна, чтобы прочитать длины.
type Splitter struct {
	dec      cipher.Stream
	abridged bool
	enc      []byte // как пришло от клиента
	plain    []byte // то же без внешнего шифра
	broken   bool   // длина не похожа на правду: дальше поток идёт как есть
}

// NewSplitter – по 64-байтному заголовку клиента. nil, если это не obfuscated2.
func NewSplitter(h []byte) *Splitter {
	if _, ok := ReadHeader(h); !ok {
		return nil
	}
	s := &Splitter{dec: ctr(h[8:40], h[40:56])}
	plain := make([]byte, 64)
	s.dec.XORKeyStream(plain, h[:64])
	s.abridged = plain[56] == TagAbridged[0]
	return s
}

// Push добавляет прочитанное и возвращает готовые кадры. Начало следующего пакета ждёт продолжения.
func (s *Splitter) Push(b []byte) [][]byte {
	if s.broken {
		return [][]byte{append([]byte(nil), b...)}
	}
	n := len(s.plain)
	s.enc = append(s.enc, b...)
	s.plain = append(s.plain, b...)
	s.dec.XORKeyStream(s.plain[n:], b)
	var out [][]byte
	for {
		l := s.next()
		if l > maxPacket {
			s.broken = true
			return append(out, s.Rest()...)
		}
		if l == 0 || l > len(s.enc) {
			return out
		}
		out = append(out, append([]byte(nil), s.enc[:l]...))
		s.enc = append(s.enc[:0], s.enc[l:]...)
		s.plain = append(s.plain[:0], s.plain[l:]...)
		if len(s.enc) == 0 && cap(s.enc) > 128<<10 {
			s.enc, s.plain = nil, nil // после отправки файла не держим мегабайт на соединение
		}
	}
}

// Rest – неполный хвост: клиент закрыл соединение посреди пакета.
func (s *Splitter) Rest() [][]byte {
	if len(s.enc) == 0 {
		return nil
	}
	r := s.enc
	s.enc, s.plain = nil, nil
	return [][]byte{r}
}

// next – длина первого пакета вместе с его заголовком, 0 – заголовок ещё не пришёл целиком.
// Старший бит длины – просьба о быстром подтверждении, к длине он не относится.
func (s *Splitter) next() int {
	p := s.plain
	if s.abridged {
		if len(p) == 0 {
			return 0
		}
		if n := int(p[0] & 0x7f); n < 0x7f {
			return 1 + n*4
		}
		if len(p) < 4 {
			return 0
		}
		return 4 + (int(p[1])|int(p[2])<<8|int(p[3])<<16)*4
	}
	if len(p) < 4 {
		return 0
	}
	return 4 + int(binary.LittleEndian.Uint32(p)&0x7fffffff)
}
