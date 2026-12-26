package mtproto

import (
	"bytes"
	"testing"
)

func TestDCByAddr(t *testing.T) {
	for dc, ip := range DataCenters {
		if got := DCByAddr(ip + ":443"); got != dc {
			t.Errorf("%s: DC%d, нужен DC%d", ip, got, dc)
		}
	}
	for addr, dc := range map[string]int{
		// зашиты в Telegram для Android
		"149.154.175.50:443": 1, "95.161.76.100:443": 2, "149.154.171.5:443": 5,
		"149.154.167.41:5222": 2, "149.154.175.117:443": 3,
		"149.154.175.200:443": 0, "8.8.8.8:443": 0, "": 0,
	} {
		if got := DCByAddr(addr); got != dc {
			t.Errorf("%q: DC%d, нужен DC%d", addr, got, dc)
		}
	}
}

func TestSetDC(t *testing.T) {
	h, enc, _ := MakeHeader(0x5a3c)
	orig := append([]byte(nil), h...)
	got := SetDC(h, 2)
	if dc, ok := ReadHeader(got); !ok || dc != 2 {
		t.Fatal(dc, ok)
	}
	if !bytes.Equal(h, orig) || !bytes.Equal(got[:60], h[:60]) || !bytes.Equal(got[62:], h[62:]) {
		t.Fatal("изменилось что-то кроме номера DC")
	}
	// пакет, зашифрованный клиентом, по новому заголовку разбирается так же
	pkt := append([]byte{10}, make([]byte, 40)...)
	enc.XORKeyStream(pkt, pkt)
	if f := NewSplitter(got).Push(pkt); len(f) != 1 || !bytes.Equal(f[0], pkt) {
		t.Fatal(len(f))
	}
}
