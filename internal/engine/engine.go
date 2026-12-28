// Package engine запускает nfqws2 (роутер) или winws2 (ПК): тестовые экземпляры
// для проверки кандидатов и боевой экземпляр с активными стратегиями.
package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"ztune/internal/config"
	"ztune/internal/strategy"
)

// FlowsealBlobs – имена блобов и файлы из набора Flowseal (lua/blobs.lua).
var FlowsealBlobs = map[string]string{
	"ACTIVE_DISCORD": "ACTIVE_DISCORD_UDP.bin",
	"ACTIVE_GAME":    "ACTIVE_GAME_UDP.bin",
	"quic_google":    "quic_initial_www_google_com.bin",
	"quic_google2":   "quic_initial_www_google_com_2.bin",
	"quic_google3":   "quic_initial_www_google_com_3.bin",
	"quic_4pda":      "quic_initial_4pda_to.bin",
	"stun":           "stun.bin",
	"stun2":          "stun2.bin",
	"tls_4pda":       "tls_clienthello_4pda_to.bin",
	"tls_5ka":        "tls_clienthello_5ka_ru.bin",
	"tls_onetrust":   "tls_clienthello_max_ru.bin",
	"tls_sochi_park": "tls_clienthello_sochi_park.bin",
	"tls_google":     "tls_clienthello_www_google_com.bin",
	"tls_google2":    "tls_clienthello_www_google_com_2.bin",
	"tls_google3":    "tls_clienthello_www_google_com_3.bin",
	"tls_sferum":     "tls_clienthello_www_sferum_ru.bin",
}

// Порты, которые перехватывает боевой экземпляр.
const (
	ProdTCPPorts = "80,443,2053,2083,2087,2096,8443"
	ProdUDPPorts = "443,590-1400,3478-3481,5349,19294-19344,50000-50100"
	VoiceUDP     = "3478-3481,5349,19294-19344,50000-50100"
	// TGCallUDP – звонки Telegram: STUN и голос на этих портах (по отчётам bol-van/zapret#1668)
	TGCallUDP = "590-1400"
)

// Profiles – активные стратегии по категориям.
type Profiles struct {
	YouTube   string // TLS-стратегия для youtube
	Discord   string // TLS-стратегия для discord (и общего списка)
	Pinterest string // TLS-стратегия для pinterest
	// Extra – стратегии дополнительных категорий из ExtraTLS (свой список <категория>.txt)
	Extra map[string]string
	// фиксированные профили (пока не подбираются)
	QUIC   string
	Voice  string
	TGCall string // звонки Telegram (UDP)
}

// ExtraTLS – дополнительные категории: TCP 443, TLS, список доменов <категория>.txt.
// telegram - домены Cloudflare для ретранслятора: со стратегией Discord их нельзя держать вместе, ночной подбор
// меняет её по пробам Discord, а домены Telegram при этом могут закрыться (23.12.2026).
var ExtraTLS = []string{"telegram", "instagram", "whatsapp", "steam"}

// DefaultFixed – QUIC и голос Discord по Flowseal/рабочему конфигу 2026-11.
func DefaultFixed() Profiles {
	return Profiles{
		QUIC:   "--payload=quic_initial --lua-desync=fake:blob=quic_google:repeats=6",
		Voice:  "--payload=stun,discord_ip_discovery --lua-desync=fake:blob=ACTIVE_DISCORD:repeats=6",
		TGCall: "--payload=stun --lua-desync=fake:blob=stun:repeats=6",
	}
}

// GlobalArgs – общие аргументы nfqws2/winws2: Lua и блобы.
func GlobalArgs(c config.Config, luaDir string) []string {
	var a []string
	for _, f := range []string{"zapret-lib.lua", "zapret-antidpi.lua"} {
		a = append(a, "--lua-init=@"+filepath.ToSlash(filepath.Join(luaDir, f)))
	}
	names := make([]string, 0, len(FlowsealBlobs))
	for n := range FlowsealBlobs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := filepath.Join(c.BlobDir, FlowsealBlobs[n])
		if _, err := os.Stat(p); err == nil {
			a = append(a, "--blob="+n+":@"+filepath.ToSlash(p))
		}
	}
	return a
}

// MissingBlobs – блобы, на которые ссылается стратегия, но которых нет на диске.
func MissingBlobs(c config.Config, s strategy.Strategy) []string {
	var miss []string
	for _, b := range s.Blobs() {
		if strings.HasPrefix(b, "fake_default_") {
			continue // встроены в zapret2
		}
		f, ok := FlowsealBlobs[b]
		if !ok {
			miss = append(miss, b)
			continue
		}
		if _, err := os.Stat(filepath.Join(c.BlobDir, f)); err != nil {
			miss = append(miss, b)
		}
	}
	return miss
}

// ProdArgs собирает боевую командную строку nfqws2 из активных профилей.
func ProdArgs(c config.Config, p Profiles) ([]string, error) {
	lua := filepath.Join(c.ZapretDir, "lua")
	args := []string{fmt.Sprintf("--qnum=%d", c.QueueProd), fmt.Sprintf("--fwmark=0x%x", c.DescMark)}
	args = append(args, GlobalArgs(c, lua)...)
	list := func(name string) string { return "--hostlist=" + filepath.ToSlash(filepath.Join(c.ListDir, name)) }
	var profiles [][]string
	add := func(filters []string, strat string) error {
		if strat == "" {
			return nil
		}
		s, err := strategy.Parse(strat)
		if err != nil {
			return err
		}
		profiles = append(profiles, append(filters, s.Args()...))
		return nil
	}
	// адреса, закрытые целиком: раньше youtube, иначе их заберёт он
	if p.YouTube != "" {
		s, err := strategy.Parse(p.YouTube)
		if err != nil {
			return nil, fmt.Errorf("youtube: %w", err)
		}
		if w := windowProfile(c, "youtube-window", s.Args()); w != nil {
			profiles = append(profiles, w)
		}
	}
	if err := add([]string{"--name=youtube", "--filter-tcp=443", "--filter-l7=tls", list("youtube.txt")}, p.YouTube); err != nil {
		return nil, fmt.Errorf("youtube: %w", err)
	}
	extra := func(cat string) error {
		if err := add([]string{"--name=" + cat, "--filter-tcp=443", "--filter-l7=tls", list(cat + ".txt")}, p.Extra[cat]); err != nil {
			return fmt.Errorf("%s: %w", cat, err)
		}
		return nil
	}
	// раньше discord: в general.txt от прежних версий лежат те же домены. Без файла списка nfqws2 не запустится
	if _, err := os.Stat(filepath.Join(c.ListDir, config.TelegramList)); err == nil {
		if err := extra("telegram"); err != nil {
			return nil, err
		}
	}
	if err := add([]string{"--name=discord", "--filter-tcp=443,2053,2083,2087,2096,8443", "--filter-l7=tls", list("discord.txt"), list("general.txt")}, p.Discord); err != nil {
		return nil, fmt.Errorf("discord: %w", err)
	}
	if err := add([]string{"--name=pinterest", "--filter-tcp=443", "--filter-l7=tls", list("pinterest.txt")}, p.Pinterest); err != nil {
		return nil, fmt.Errorf("pinterest: %w", err)
	}
	for _, cat := range ExtraTLS {
		if cat == "telegram" {
			continue
		}
		if err := extra(cat); err != nil {
			return nil, err
		}
	}
	if err := add([]string{"--name=quic", "--filter-udp=443", "--filter-l7=quic", list("youtube.txt"), list("discord.txt"), list("pinterest.txt")}, p.QUIC); err != nil {
		return nil, fmt.Errorf("quic: %w", err)
	}
	if err := add([]string{"--name=voice", "--filter-udp=" + VoiceUDP, "--filter-l7=stun,discord"}, p.Voice); err != nil {
		return nil, fmt.Errorf("voice: %w", err)
	}
	if err := add([]string{"--name=tgcall", "--filter-udp=" + TGCallUDP, "--filter-l7=stun"}, p.TGCall); err != nil {
		return nil, fmt.Errorf("tgcall: %w", err)
	}
	for i, pr := range profiles {
		if i > 0 {
			args = append(args, "--new")
		}
		args = append(args, pr...)
	}
	return args, nil
}

// TestArgs – аргументы тестового экземпляра для одной TLS-стратегии (без хостлистов).
func TestArgs(c config.Config, luaDir string, s strategy.Strategy) []string {
	args := GlobalArgs(c, luaDir)
	// закрытые адреса Google кандидат проходит с тем же окном, что и в бою. Без этого подбор YouTube бракует все
	// стратегии подряд, когда видео отдаётся с такого адреса. Имя не youtube*: по нему ProdRunning узнаёт боевой
	if len(WindowNets(c)) > 0 {
		if w := windowProfile(c, "test-window", s.Args()); w != nil {
			args = append(append(args, w...), "--new")
		}
	}
	args = append(args, "--filter-tcp=443", "--filter-l7=tls")
	return append(args, s.Args()...)
}

// Tester – запущенный тестовый экземпляр.
type Tester interface {
	Stop()
	// Alive – процесс ещё жив (сразу умирает при ошибке в аргументах).
	Alive() bool
	// Log – вывод процесса (для диагностики невалидных стратегий).
	Log() string
}

// tail – последние n байт строки.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
