package mtproto

import "testing"

func TestHeaderRoundTrip(t *testing.T) {
	for _, dc := range []int{1, 2, 4, 5, -2, -4, 203} {
		h, _, _ := MakeHeader(dc)
		got, ok := ReadHeader(h)
		if !ok || got != dc {
			t.Fatalf("dc=%d: got %d ok=%v", dc, got, ok)
		}
	}
}

func TestReadHeaderRejectsGarbage(t *testing.T) {
	h := make([]byte, 64)
	copy(h, "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n")
	if _, ok := ReadHeader(h); ok {
		t.Fatal("HTTP принят за obfuscated2")
	}
}
