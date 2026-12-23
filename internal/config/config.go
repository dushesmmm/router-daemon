// Package config – настройки ztune (/etc/ztune/config.json на роутере).
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"ztune/internal/probe"
)

// Duration – time.Duration, которая в JSON пишется строкой "90s", "2m".
type Duration struct{ time.Duration }

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// Config – всё, что можно настроить.
type Config struct {
	// Пути
	StateDir  string `json:"state_dir"`  // рейтинг и активные стратегии (флеш)
	RunDir    string `json:"run_dir"`    // временное (tmpfs)
	ZapretDir string `json:"zapret_dir"` // nfqws2 и lua из релиза zapret2
	BlobDir   string `json:"blob_dir"`   // блобы Flowseal
	ListDir   string `json:"list_dir"`   // хостлисты

	// Сеть
	WANIface  string   `json:"wan_iface"`  // "" – по маршруту по умолчанию
	LANIfaces []string `json:"lan_ifaces"` // откуда принимать трафик для обхода (br-lan)
	QueueProd int      `json:"queue_prod"` // номер NFQUEUE боевого nfqws2
	QueueTest int      `json:"queue_test"` // номер NFQUEUE тестового nfqws2
	TestMark  uint32   `json:"test_mark"`  // fwmark тестового трафика
	DescMark  uint32   `json:"desync_mark"`
	DNSServer string   `json:"dns_server"` // "" – системный

	// Режим ПК (Windows) для обкатки
	WinBindIface string `json:"win_bind_iface"` // имя физического интерфейса, мимо VPN-TUN
	WinPortLo    int    `json:"win_port_lo"`
	WinPortHi    int    `json:"win_port_hi"`
	WinwsPath    string `json:"winws_path"` // winws2.exe
	WinLuaDir    string `json:"win_lua_dir"`

	// Подбор
	TuneAt        string   `json:"tune_at"`        // "04:00" – ночной подбор (локальное время)
	TuneBudget    Duration `json:"tune_budget"`    // предел времени на ночь
	Candidates    int      `json:"candidates"`     // новых кандидатов на категорию за ночь
	Rounds        int      `json:"rounds"`         // прогонов на кандидата в первом туре
	ConfirmRounds int      `json:"confirm_rounds"` // прогонов для подтверждения лучших
	BoardSize     int      `json:"board_size"`     // сколько держать в рейтинге
	Categories    []string `json:"categories"`
	// NoTCPTimestamps – подбирать так, чтобы работало у клиентов без TCP timestamps (Windows):
	// роутер выключает timestamps у своих соединений (пробы идут как от такого клиента),
	// а tcp_ts перестаёт считаться обманкой. У клиентов timestamps срезаются из SYN (engine.Ruleset),
	// чтобы DPI видел у них то же, что у проб. Только роутер.
	NoTCPTimestamps bool           `json:"no_tcp_timestamps"` // что подбирать: youtube, discord
	Targets         []probe.Target `json:"targets"`

	// Сторож
	WatchEvery    Duration `json:"watch_every"`
	FailsToSwitch int      `json:"fails_to_switch"`

	// Обновления
	UpdateEvery  Duration `json:"update_every"`
	Zapret2Repo  string   `json:"zapret2_repo"`
	FlowsealRepo string   `json:"flowseal_repo"`
	SelfRepo     string   `json:"self_repo"` // "owner/name", откуда брать новые версии ztune; "off" – не проверять
	GitHubProxy  string   `json:"github_proxy"`

	// Telegram через WebSocket
	TGRelay       bool   `json:"tg_relay"`
	TGRelayListen string `json:"tg_relay_listen"`
	TGRelayMark   uint32 `json:"tg_relay_mark"`

	// Админка
	AdminListen string `json:"admin_listen"` // "0.0.0.0:8099"
	AdminToken  string `json:"admin_token"`  // "" – без пароля (только из LAN)

	// Уведомления в Telegram-бота
	NotifyToken string `json:"notify_token"`
	NotifyChat  string `json:"notify_chat"`

	// Сторож VPN-подсети (router/vpn.sh): проверка через локальный вход sing-box, который
	// весь свой трафик отправляет в туннель. Работает, только если есть VPNEnv.
	VPNEnv        string   `json:"vpn_env"`         // "/etc/ztune/vpn.env"
	VPNCheckProxy string   `json:"vpn_check_proxy"` // "socks5://127.0.0.1:2081"
	VPNCheckEvery Duration `json:"vpn_check_every"` // 5m

	// Хуки на случай, когда ни одна стратегия не работает (например, пустить сервис через VPN)
	FallbackOnHook  string `json:"fallback_on_hook"`
	FallbackOffHook string `json:"fallback_off_hook"`
}

// Default – настройки по умолчанию для роутера (или ПК, если запущено на Windows).
func Default() Config {
	c := Config{
		SelfRepo:  DefaultSelfRepo,
		StateDir:  "/etc/ztune",
		RunDir:    "/tmp/ztune",
		ZapretDir: "/opt/zapret2",
		BlobDir:   "/etc/ztune/blobs",
		ListDir:   "/etc/ztune/lists",
		LANIfaces: []string{"br-lan"},
		QueueProd: 200,
		QueueTest: 201,
		TestMark:  0x10000000,
		DescMark:  0x40000000,

		WinPortLo: 30100,
		WinPortHi: 30999,

		TuneAt:          "04:00",
		TuneBudget:      Duration{75 * time.Minute},
		Candidates:      36,
		NoTCPTimestamps: true,
		Rounds:          1,
		ConfirmRounds:   3,
		BoardSize:       30,
		Categories:      []string{"youtube", "discord", "pinterest", "instagram", "whatsapp", "steam"},
		Targets:         probe.DefaultTargets(),

		WatchEvery:    Duration{2 * time.Minute},
		FailsToSwitch: 2,

		UpdateEvery: Duration{24 * time.Hour},

		VPNEnv:        "/etc/ztune/vpn.env",
		VPNCheckProxy: "socks5://127.0.0.1:2081",
		VPNCheckEvery: Duration{5 * time.Minute},
		Zapret2Repo:   "bol-van/zapret2",
		FlowsealRepo:  "Flowseal/zapret-discord-youtube",

		TGRelay:       true,
		TGRelayListen: "0.0.0.0:18443",
		TGRelayMark:   0x20000000,

		AdminListen: "0.0.0.0:8099",
	}
	if runtime.GOOS == "windows" {
		base := filepath.Join(os.Getenv("LOCALAPPDATA"), "ztune")
		c.StateDir = base
		c.RunDir = filepath.Join(base, "run")
		c.BlobDir = filepath.Join(base, "blobs")
		c.ListDir = filepath.Join(base, "lists")
		c.ZapretDir = ""
		c.TGRelay = false
		c.AdminListen = "127.0.0.1:8099"
	}
	return c
}

// Load читает конфиг поверх значений по умолчанию. Нет файла – умолчания.
func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		c.syncTelegram()
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if c.SelfRepo == "" || c.SelfRepo == "dushesmmm/router-demon" { // второе - имя репозитория до 22.12.2026
		c.SelfRepo = DefaultSelfRepo // старые config.json сохранены с пустым self_repo
	}
	// в config.json мог остаться список проверок от старой версии: новые проверки по умолчанию
	// (например, QUIC) дописываем по имени, свои и изменённые не трогаем
	have := map[string]bool{}
	for _, t := range c.Targets {
		have[t.Name] = true
	}
	for _, t := range probe.DefaultTargets() {
		if !have[t.Name] {
			c.Targets = append(c.Targets, t)
		}
	}
	c.syncTelegram()
	return c, nil
}

// syncTelegram: категория telegram (стратегия для доменов ретранслятора) включается и выключается вместе с tg_relay.
func (c *Config) syncTelegram() {
	i := slices.Index(c.Categories, "telegram")
	if c.TGRelay && i < 0 {
		c.Categories = append(slices.Clone(c.Categories), "telegram")
	} else if !c.TGRelay && i >= 0 {
		c.Categories = slices.Delete(slices.Clone(c.Categories), i, i+1)
	}
}

// TelegramList - хостлист с доменами Cloudflare, через которые ходит ретранслятор.
const TelegramList = "telegram.txt"

// tgDomains - домены из TelegramList без самого telegram.org.
func (c Config) tgDomains() []string {
	b, _ := os.ReadFile(filepath.Join(c.ListDir, TelegramList))
	return slices.DeleteFunc(strings.Fields(string(b)), func(d string) bool { return strings.HasSuffix(d, "telegram.org") })
}

// DefaultSelfRepo – репозиторий с релизами router-daemon.
const DefaultSelfRepo = "dushesmmm/router-daemon"

// Save пишет конфиг атомарно.
func Save(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, b, 0o600)
}

// WriteFileAtomic – запись через временный файл и rename, чтобы при сбое питания не остался огрызок.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// TargetsFor – пробы категории; light – только лёгкие (для сторожа).
func (c Config) TargetsFor(cat string, light bool) []probe.Target {
	var out []probe.Target
	for _, t := range c.Targets {
		if t.Category == cat && (!light || t.Light) {
			if t.Kind == probe.KindTGWS && len(t.Endpoints) == 0 {
				t.Endpoints = c.tgDomains()
			}
			out = append(out, t)
		}
	}
	return out
}
