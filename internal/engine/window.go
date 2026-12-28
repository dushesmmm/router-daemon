package engine

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"

	"ztune/internal/config"
)

// Часть адресов Google провайдер режет целиком: фильтр узнаёт начало любого TLS-ответа. Если попросить
// сервер слать первые данные по 1-2 байта, он ответ не узнаёт. Это делает wssize_fixer из zapret2:
// маленькое окно в начале соединения, потом прежнее. Скорость он всё равно снижает и требует все исходящие
// пакеты соединения, поэтому включается только для адресов из WindowList (их находит tune.LearnWindow).

// WindowList – файл в ListDir: группы адресов по одной на строку.
const WindowList = "youtube-window.txt"

// Пустой список nfqws2 может понять как «любой адрес», поэтому в файле всегда есть адрес из документации.
const windowDummy = "192.0.2.1/32"

func windowPath(c config.Config) string { return filepath.Join(c.ListDir, WindowList) }

// WindowNets – группы адресов из файла.
func WindowNets(c config.Config) []string {
	b, err := os.ReadFile(windowPath(c))
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Fields(string(b)) {
		if l != windowDummy {
			out = append(out, l)
		}
	}
	return out
}

// WriteWindowNets перезаписывает файл. nfqws2 перечитывает списки сам.
func WriteWindowNets(c config.Config, nets []string) error {
	return config.WriteFileAtomic(windowPath(c), []byte(strings.Join(append([]string{windowDummy}, nets...), "\n")+"\n"), 0o644)
}

// HasWindow – умеет ли установленный zapret2 wssize_fixer.
func HasWindow(c config.Config) bool {
	p := filepath.Join(c.ZapretDir, "lua", "zapret-antidpi.lua")
	b, err := os.ReadFile(p)
	if err != nil {
		f, err := os.Open(p + ".gz")
		if err != nil {
			return false
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			return false
		}
		if b, err = io.ReadAll(z); err != nil {
			return false
		}
	}
	return bytes.Contains(b, []byte("function wssize_fixer("))
}

// windowProfile – профиль для адресов из WindowList, nil – не поддерживается.
func windowProfile(c config.Config, name string, strat []string) []string {
	if len(strat) == 0 || !HasWindow(c) {
		return nil
	}
	if _, err := os.Stat(windowPath(c)); err != nil {
		if WriteWindowNets(c, nil) != nil {
			return nil
		}
	}
	return append([]string{"--name=" + name, "--filter-tcp=443", "--ipset=" + filepath.ToSlash(windowPath(c)),
		"--out-range=a", "--lua-desync=wssize_fixer:wsize=1:scale=1", "--out-range=-d8"}, strat...)
}
