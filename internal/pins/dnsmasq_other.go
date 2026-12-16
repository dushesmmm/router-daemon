//go:build !linux

package pins

// ApplyDnsmasq вне роутера ничего не делает: подмены действуют только для проб ztune.
func ApplyDnsmasq(groups []Group, want map[string]string) (bool, error) { return false, nil }
