package tune

import (
	"strings"
	"testing"
)

func TestGoogleGroups(t *testing.T) {
	g := googleGroups(strings.NewReader(`ipv4 2 tcp 6 100 ESTABLISHED src=192.168.10.2 dst=173.194.6.230 sport=1 dport=443 packets=1 bytes=1 src=173.194.6.230 dst=100.1.1.1 sport=443 dport=1
ipv4 2 udp 17 100 src=192.168.10.2 dst=173.194.6.231 sport=1 dport=443 packets=1 bytes=1 src=173.194.6.231 dst=100.1.1.1 sport=443 dport=1
ipv4 2 tcp 6 100 ESTABLISHED src=192.168.10.2 dst=142.250.1.1 sport=1 dport=80 packets=1
ipv4 2 tcp 6 100 ESTABLISHED src=192.168.10.2 dst=1.1.1.1 sport=1 dport=443 packets=1
`))
	if len(g) != 1 || g["173.194.6.224/27"] != "173.194.6.230" {
		t.Fatal(g)
	}
}
