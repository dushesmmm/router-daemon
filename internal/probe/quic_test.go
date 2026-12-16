package probe

import (
	"context"
	"encoding/hex"
	"testing"
)

// RFC 9001, приложение A.1: ключи клиента для DCID 0x8394c8f03e515708.
func TestQUICKeysRFC9001(t *testing.T) {
	dcid, _ := hex.DecodeString("8394c8f03e515708")
	key, iv, hp, err := quicClientKeys(dcid)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][]byte{
		"1f369613dd76d5467730efcbe3b1a22d": key,
		"fa044b2f42a3fd3b46fb255c":         iv,
		"9f50449e04a0e810283a1e9933adedd2": hp,
	} {
		if hex.EncodeToString(got) != name {
			t.Fatalf("ждал %s, вышло %x", name, got)
		}
	}
}

func TestQUICInitialSize(t *testing.T) {
	dcid, scid := make([]byte, 8), make([]byte, 8)
	hello, err := quicClientHello(context.Background(), "www.youtube.com", scid)
	if err != nil {
		t.Fatal(err)
	}
	if hello[0] != 1 {
		t.Fatalf("не ClientHello: %x", hello[0])
	}
	pkt, err := quicInitial(dcid, scid, hello)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkt) < 1200 || len(pkt) > 1500 {
		t.Fatalf("размер Initial %d", len(pkt))
	}
	if pkt[0]&0xf0 != 0xc0 {
		t.Fatalf("не длинный заголовок Initial: %x", pkt[0])
	}
}
