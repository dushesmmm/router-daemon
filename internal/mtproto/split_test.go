package mtproto

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// header – заголовок клиента с нужным транспортом.
func header(tag [4]byte) ([]byte, func([]byte) []byte) {
	h := make([]byte, 64)
	for i := range h {
		h[i] = byte(i*7 + 1)
	}
	st := ctr(h[8:40], h[40:56])
	ks := make([]byte, 64)
	st.XORKeyStream(ks, ks)
	for i := 0; i < 4; i++ {
		h[56+i] = tag[i] ^ ks[56+i]
	}
	h[60], h[61] = 2^ks[60], ks[61]
	return h, func(b []byte) []byte { o := make([]byte, len(b)); st.XORKeyStream(o, b); return o }
}

func packet(tag [4]byte, n int, quick bool) []byte {
	body := bytes.Repeat([]byte{0xab}, n)
	var h []byte
	if tag == TagAbridged {
		if w := n / 4; w < 0x7f {
			h = []byte{byte(w)}
		} else {
			h = []byte{0x7f, byte(w), byte(w >> 8), byte(w >> 16)}
		}
		if quick {
			h[0] |= 0x80
		}
	} else {
		l := uint32(n)
		if quick {
			l |= 1 << 31
		}
		h = binary.LittleEndian.AppendUint32(nil, l)
	}
	return append(h, body...)
}

func TestSplitter(t *testing.T) {
	for _, tag := range [][4]byte{TagAbridged, TagIntermediate, TagPadded} {
		for _, chunk := range []int{1, 3, 1000, 64 << 10, 1 << 20} {
			h, enc := header(tag)
			s := NewSplitter(h)
			if s == nil {
				t.Fatal("заголовок не распознан")
			}
			var stream []byte
			var want []int
			for i, n := range []int{40, 40, 504, 508, 512 << 10, 88} {
				p := packet(tag, n, i%2 == 1)
				want = append(want, len(p))
				stream = append(stream, p...)
			}
			stream = enc(stream)
			var got []byte
			var lens []int
			for i := 0; i < len(stream); i += chunk {
				for _, f := range s.Push(stream[i:min(i+chunk, len(stream))]) {
					got = append(got, f...)
					lens = append(lens, len(f))
				}
			}
			if !bytes.Equal(got, stream) {
				t.Fatalf("%x по %d: поток изменился", tag, chunk)
			}
			if len(lens) != len(want) {
				t.Fatalf("%x по %d: кадров %d, пакетов %d", tag, chunk, len(lens), len(want))
			}
			for i := range want {
				if lens[i] != want[i] {
					t.Fatalf("%x по %d: кадр %d длиной %d, пакет %d", tag, chunk, i, lens[i], want[i])
				}
			}
			if s.Rest() != nil {
				t.Fatal("остался хвост")
			}
		}
	}
}

func TestSplitterBadLength(t *testing.T) {
	h, enc := header(TagIntermediate)
	s := NewSplitter(h)
	data := enc(bytes.Repeat([]byte{0x7f}, 100))
	var got []byte
	for _, part := range [][]byte{data[:2], data[2:50], data[50:]} {
		for _, f := range s.Push(part) {
			got = append(got, f...)
		}
	}
	if !bytes.Equal(got, data) {
		t.Fatal("при странной длине поток должен идти как есть")
	}
}
