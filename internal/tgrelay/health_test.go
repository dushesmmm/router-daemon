package tgrelay

import (
	"bufio"
	"net"
	"testing"
	"time"
)

func TestSilentLast(t *testing.T) {
	r := New("", nil, nil)
	r.SetCF([]string{"mute.test", "slow.test", "new.test", "fast.test"})
	r.cfRTT["mute.test"], r.cfRTT["slow.test"], r.cfRTT["fast.test"] = 1, 3, 2
	silent.Store("mute.test", time.Now())
	defer silent.Delete("mute.test")
	got := r.order()
	for i, w := range []string{"fast.test", "slow.test", "new.test", "mute.test"} {
		if got[i] != w {
			t.Fatal(got)
		}
	}
	silent.Store("old.test", time.Now().Add(-silentFor))
	if Silent("old.test") {
		t.Fatal("старая отметка должна забываться")
	}
}

// Заголовок и пакет должны уйти разными кадрами: из кадра Telegram берёт только первый пакет.
func TestStreamFrames(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	s := &wsStream{Conn: a, ws: &wsConn{c: a, br: bufio.NewReader(a)}}
	go s.Write(make([]byte, 100))
	srv := &wsConn{c: b, br: bufio.NewReader(b)}
	for _, want := range []int{64, 36} {
		if _, p, err := srv.readFrame(); err != nil || len(p) != want {
			t.Fatal(len(p), err)
		}
	}
	go srv.writeFrame(opBinary, []byte("abc"))
	buf := make([]byte, 2)
	if n, err := s.Read(buf); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, _ := s.Read(buf); n != 1 || buf[0] != 'c' {
		t.Fatal(n, buf)
	}
}
