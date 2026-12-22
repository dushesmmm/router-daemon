package vpnsites

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ztune/internal/config"
)

// Сайты, которым помог обход без VPN. Каждый добавлен в хостлист той категории, чья стратегия подошла.
const bypassFile = "bypass-sites.txt"

// listOf - хостлист категории. У discord их два, свои сайты лежат в общем.
func listOf(cat string) string {
	if cat == "discord" {
		return "general"
	}
	return cat
}

func readBypass(path string) []Site {
	b, _ := os.ReadFile(path)
	out := []Site{}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && domainRe.MatchString(f[0]) {
			out = append(out, Site{f[0], f[1]})
		}
	}
	return out
}

// BypassFor - сайты хостлиста list: обновление списков собирает файлы заново и берёт их отсюда.
func BypassFor(stateDir, list string) []string {
	var out []string
	for _, x := range readBypass(filepath.Join(stateDir, bypassFile)) {
		if listOf(x.Scope) == list {
			out = append(out, x.Domain)
		}
	}
	return out
}

// Bypass - сайты на обходе, в Scope лежит категория.
func (s *Store) Bypass() []Site { return readBypass(s.bypass) }

// AddBypass включает сайту обход стратегией категории cat. nfqws2 сам перечитывает изменённый хостлист.
func (s *Store) AddBypass(domain, cat string) error {
	if !domainRe.MatchString(domain) {
		return errors.New("неверный домен")
	}
	if err := s.RemoveBypass(domain); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.editList(cat, func(l []string) []string { return append(l, domain) }); err != nil {
		return err
	}
	return config.WriteFileAtomic(s.bypass, render(append(readBypass(s.bypass), Site{domain, cat})), 0o644)
}

// RemoveBypass убирает сайт из обхода. Если его там нет, ничего не делает.
func (s *Store) RemoveBypass(domain string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := readBypass(s.bypass)
	i := slices.IndexFunc(l, func(x Site) bool { return x.Domain == domain })
	if i < 0 {
		return nil
	}
	if err := s.editList(l[i].Scope, func(l []string) []string {
		return slices.DeleteFunc(l, func(x string) bool { return x == domain })
	}); err != nil {
		return err
	}
	return config.WriteFileAtomic(s.bypass, render(slices.Delete(l, i, i+1)), 0o644)
}

func (s *Store) editList(cat string, f func([]string) []string) error {
	p := filepath.Join(s.lists, listOf(cat)+".txt")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	l := f(strings.Split(strings.TrimRight(string(b), "\n"), "\n"))
	return config.WriteFileAtomic(p, []byte(strings.Join(l, "\n")+"\n"), 0o644)
}
