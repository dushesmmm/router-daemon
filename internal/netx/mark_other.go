//go:build !linux

package netx

import "syscall"

// controlFunc: вне Linux меток нет, тестовый трафик выделяется портами.
func controlFunc(mark uint32) func(network, address string, c syscall.RawConn) error {
	return nil
}
