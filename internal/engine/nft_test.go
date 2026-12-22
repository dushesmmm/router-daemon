package engine

import (
	"strings"
	"testing"

	"ztune/internal/config"
)

func TestRulesetTimestamps(t *testing.T) {
	c := config.Default()
	c.ListDir = t.TempDir()
	const rule = `oifname "wan" tcp dport { 80, 443, 2053, 2083, 2087, 2096, 8443 } tcp flags & (syn | ack) == syn reset tcp option timestamp`
	if r := Ruleset(c, "wan", 0); !strings.Contains(r, rule) {
		t.Fatal(r)
	}
	c.NoTCPTimestamps = false
	if r := Ruleset(c, "wan", 0); strings.Contains(r, "timestamp") {
		t.Fatal("выключенная настройка не должна трогать пакеты клиентов")
	}
}
