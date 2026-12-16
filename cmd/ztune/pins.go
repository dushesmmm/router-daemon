package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"ztune/internal/config"
)

const (
	hostsBegin = "# ztune-pins begin (managed by ztune pins --hosts, do not edit)"
	hostsEnd   = "# ztune-pins end"
)

func cmdPins(ctx context.Context, c config.Config, args []string) error {
	if daemonUp(c) {
		return fmt.Errorf("подмены ведёт демон (проверка при старте и каждые 6 часов); проверить сейчас: /etc/init.d/ztune restart")
	}
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	env.RefreshPins(ctx)
	if err := env.State.Save(); err != nil {
		return err
	}
	pins := env.State.Snapshot().Pins
	if len(pins) == 0 {
		fmt.Println("подмен нет: все адреса доступны")
	}
	for h, ip := range pins {
		fmt.Printf("%s → %s\n", h, ip)
	}
	for _, a := range args {
		if a == "--hosts" {
			return writeHosts(pins)
		}
	}
	return nil
}

// writeHosts обновляет свой блок в hosts; остальные строки не трогает.
func writeHosts(pins map[string]string) error {
	path := "/etc/hosts"
	if runtime.GOOS == "windows" {
		path = filepath.Join(os.Getenv("SystemRoot"), "System32", "drivers", "etc", "hosts")
	}
	if p := os.Getenv("ZTUNE_HOSTS"); p != "" { // для проверки на копии
		path = p
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	nl := "\n"
	if strings.Contains(string(b), "\r\n") || runtime.GOOS == "windows" {
		nl = "\r\n"
	}
	var out []string
	skip := false
	for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "# ztune-pins begin") {
			skip = true
			continue
		}
		if skip {
			if t == hostsEnd {
				skip = false
			}
			continue
		}
		out = append(out, l)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if len(pins) > 0 {
		hosts := make([]string, 0, len(pins))
		for h := range pins {
			hosts = append(hosts, h)
		}
		sort.Strings(hosts)
		out = append(out, "", hostsBegin)
		for _, h := range hosts {
			out = append(out, pins[h]+" "+h)
		}
		out = append(out, hostsEnd)
	}
	data := strings.Join(out, nl) + nl
	if data == string(b) {
		fmt.Println("hosts без изменений")
		return nil
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		return fmt.Errorf("hosts: %w (нужны права администратора)", err)
	}
	if runtime.GOOS == "windows" && os.Getenv("ZTUNE_HOSTS") == "" {
		_ = exec.Command("ipconfig", "/flushdns").Run()
	}
	fmt.Println("hosts обновлён")
	return nil
}
