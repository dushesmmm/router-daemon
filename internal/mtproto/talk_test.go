package mtproto

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// Сервер отвечает на answers запросов и замолкает, как канал, который заглушил провайдер.
func serve(c net.Conn, answers int) {
	h := make([]byte, 64)
	_, _ = io.ReadFull(c, h)
	rev := make([]byte, 48)
	for i := range rev {
		rev[i] = h[55-i]
	}
	dec, enc := ctr(h[8:40], h[40:56]), ctr(rev[:32], rev[32:48])
	dec.XORKeyStream(make([]byte, 64), h)
	for i := 0; ; i++ {
		p := make([]byte, 41)
		if _, err := io.ReadFull(c, p); err != nil {
			return
		}
		if i >= answers {
			continue
		}
		dec.XORKeyStream(p, p)
		r := make([]byte, 1+40)
		r[0] = 10
		binary.LittleEndian.PutUint32(r[21:], resPQ)
		copy(r[25:], p[25:41])
		enc.XORKeyStream(r, r)
		_, _ = c.Write(r)
	}
}

func TestTalk(t *testing.T) {
	for _, x := range []struct {
		answers, want int
		st            string
	}{{5, 5, "ok"}, {1, 1, "timeout"}} {
		a, b := net.Pipe()
		go serve(b, x.answers)
		if n, st := Talk(context.Background(), a, 2, 5, 200*time.Millisecond); n != x.want || st != x.st {
			t.Errorf("%+v: %d %s", x, n, st)
		}
		a.Close()
		b.Close()
	}
}
