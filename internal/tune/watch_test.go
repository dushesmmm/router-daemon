package tune

import "testing"

func TestIsVoicePort(t *testing.T) {
	for p, want := range map[int]bool{19302: false, 19294: true, 19344: true, 50004: true, 443: false, 3478: false} {
		if isVoicePort(p) != want {
			t.Errorf("порт %d: нужно %v", p, want)
		}
	}
}
