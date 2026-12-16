package engine

import (
	"fmt"
	"os/exec"
	"path/filepath"

	"ztune/internal/config"
	"ztune/internal/strategy"
)

// WinwsFilter – фильтр WinDivert: только пакеты тестера (по диапазону исходных портов).
func WinwsFilter(c config.Config) string {
	lo, hi := c.WinPortLo, c.WinPortHi
	return fmt.Sprintf("(outbound and tcp and tcp.SrcPort >= %d and tcp.SrcPort <= %d) or "+
		"(inbound and tcp and tcp.DstPort >= %d and tcp.DstPort <= %d) or "+
		"(outbound and udp and udp.SrcPort >= %d and udp.SrcPort <= %d) or "+
		"(inbound and udp and udp.DstPort >= %d and udp.DstPort <= %d)", lo, hi, lo, hi, lo, hi, lo, hi)
}

// DryRunWindows проверяет стратегию парсером winws2 (прав администратора не нужно).
func DryRunWindows(c config.Config, s strategy.Strategy) error {
	if c.WinwsPath == "" || c.WinLuaDir == "" {
		return fmt.Errorf("в конфиге не заданы winws_path и win_lua_dir")
	}
	args := append([]string{"--dry-run", "--wf-raw=" + WinwsFilter(c)}, TestArgs(c, c.WinLuaDir, s)...)
	cmd := exec.Command(c.WinwsPath, args...)
	cmd.Dir = filepath.Dir(c.WinwsPath)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, tail(string(out), 300))
	}
	return nil
}

// StartTestWindows запускает winws2 с кандидатом. Нужны права администратора (WinDivert).
// Перехватывается только трафик тестера, остальной трафик ПК не трогается.
func StartTestWindows(c config.Config, s strategy.Strategy) (Tester, error) {
	if c.WinwsPath == "" || c.WinLuaDir == "" {
		return nil, fmt.Errorf("в конфиге не заданы winws_path и win_lua_dir (папка Flowseal: bin\\winws2.exe и lua\\)")
	}
	args := []string{"--wf-raw=" + WinwsFilter(c), "--wf-priority=1000", "--wf-dup-check=0"}
	args = append(args, TestArgs(c, c.WinLuaDir, s)...)
	p, err := startProc(filepath.Dir(c.WinwsPath), c.WinwsPath, args)
	if err != nil {
		return nil, err
	}
	return p, nil
}
