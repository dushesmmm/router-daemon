package tgrelay

import "testing"

// На 32-битных процессорах (mipsel, arm) счётчики роняли демон: 64-битное атомарное чтение
// по адресу, не кратному 8. Ловится только 32-битным прогоном: GOARCH=386 go test ./...
func TestStatsAligned32(t *testing.T) {
	if s := New("", nil, nil).Stats(); s != (Stats{}) {
		t.Fatalf("у нового ретранслятора счётчики не нулевые: %+v", s)
	}
}
