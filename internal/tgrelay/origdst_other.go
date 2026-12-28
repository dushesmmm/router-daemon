//go:build !linux || 386

package tgrelay

import "net"

// originalDst вне Linux недоступен: ретранслятор работает только на роутере.
// linux/386 тоже здесь: там нет SYS_GETSOCKOPT, а собирается он только ради 32-битных тестов в CI.
func originalDst(c net.Conn) string { return "" }
