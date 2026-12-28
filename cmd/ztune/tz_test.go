package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPosixZone(t *testing.T) {
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ tz, winter, summer string }{
		{"MSK-3", "15:00 MSK", "15:00 MSK"},
		{"<+05>-5", "17:00 +05", "17:00 +05"},
		{"GMT0", "12:00 GMT", "12:00 GMT"},
		{"CET-1CEST,M3.5.0,M10.5.0/3", "13:00 CET", "14:00 CEST"},
		{"чепуха", "12:00 UTC", "12:00 UTC"},
	} {
		loc := posixZone(c.tz)
		if loc == nil {
			t.Fatalf("%s: не разобрал", c.tz)
		}
		if g := winter.In(loc).Format("15:04 MST"); g != c.winter {
			t.Errorf("%s зимой: %s, нужно %s", c.tz, g, c.winter)
		}
		if g := summer.In(loc).Format("15:04 MST"); g != c.summer {
			t.Errorf("%s летом: %s, нужно %s", c.tz, g, c.summer)
		}
	}
	if posixZone("") != nil {
		t.Error("пустая строка должна оставлять время как есть")
	}
}

// Ночной подбор "04:00" должен идти в 4 утра по часам роутера, а не по UTC.
func TestRouterTZTuneAt(t *testing.T) {
	old, tz, had := time.Local, "", false
	tz, had = os.LookupEnv("TZ")
	os.Unsetenv("TZ")
	defer func() {
		time.Local = old
		if had {
			os.Setenv("TZ", tz)
		}
	}()
	f := filepath.Join(t.TempDir(), "TZ")
	if err := os.WriteFile(f, []byte("MSK-3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	useRouterTZ(f, filepath.Join(t.TempDir(), "нет"))
	now := time.Date(2026, 12, 28, 0, 30, 0, 0, time.UTC).Local() // 03:30 в Москве
	if g := nextAt("04:00", now).UTC().Format("02 15:04"); g != "28 01:00" {
		t.Fatalf("подбор в %s UTC, нужно 28 01:00", g)
	}
}
