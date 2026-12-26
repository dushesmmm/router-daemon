package mtproto

import (
	"encoding/binary"
	"net/netip"
)

// dcAddrs - адреса и сети, по которым DC виден однозначно. Порядок важен: берётся первое совпадение.
var dcAddrs = []struct {
	net netip.Prefix
	dc  int
}{
	{netip.MustParsePrefix("149.154.167.91/32"), 4},
	{netip.MustParsePrefix("149.154.167.92/32"), 4},
	{netip.MustParsePrefix("149.154.167.0/24"), 2},
	{netip.MustParsePrefix("149.154.164.0/23"), 4},
	{netip.MustParsePrefix("149.154.166.0/24"), 4},
	{netip.MustParsePrefix("149.154.171.0/24"), 5},
	{netip.MustParsePrefix("149.154.175.48/28"), 1}, // .50-.59
	{netip.MustParsePrefix("149.154.175.96/27"), 3}, // .100, .117
	{netip.MustParsePrefix("91.108.56.0/22"), 5},
	{netip.MustParsePrefix("91.108.4.0/22"), 4},
	{netip.MustParsePrefix("95.161.76.0/24"), 2},
	{netip.MustParsePrefix("91.105.192.100/32"), 203},
}

// DCByAddr - номер DC по адресу "ip:port", 0 - неизвестен.
func DCByAddr(addr string) int {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return 0
	}
	for _, a := range dcAddrs {
		if a.net.Contains(ap.Addr()) {
			return a.dc
		}
	}
	return 0
}

// SetDC возвращает копию заголовка с номером DC. Ключ и IV лежат в байтах 8-55, номер в 60-61,
// поэтому шифр остального потока не меняется.
func SetDC(h []byte, dc int) []byte {
	out := append([]byte(nil), h...)
	plain := make([]byte, 64)
	ctr(h[8:40], h[40:56]).XORKeyStream(plain, h[:64])
	var want [2]byte
	binary.LittleEndian.PutUint16(want[:], uint16(int16(dc)))
	for i := range want {
		out[60+i] ^= plain[60+i] ^ want[i]
	}
	return out
}
