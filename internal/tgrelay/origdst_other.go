//go:build !linux

package tgrelay

import "net"

// originalDst вне Linux недоступен: ретранслятор работает только на роутере.
func originalDst(c net.Conn) string { return "" }
