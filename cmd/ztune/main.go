// ztune – свой обход DPI с ночным автоподбором стратегий для nfqws2 (zapret2).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	_ "golang.org/x/crypto/x509roots/fallback" // корневые сертификаты, если на роутере нет ca-bundle

	"ztune/internal/admin"
	"ztune/internal/config"
	"ztune/internal/engine"
	"ztune/internal/netx"
	"ztune/internal/probe"
	"ztune/internal/sitefix"
	"ztune/internal/strategy"
	"ztune/internal/tgrelay"
	"ztune/internal/tune"
	"ztune/internal/update"
	"ztune/internal/vpnimport"
	"ztune/internal/vpnsites"
)

var version = "dev"

const usage = `ztune – обход DPI с автоподбором стратегий

  ztune daemon                         сторож, ночной подбор, обновления, админка, Telegram-WS
  ztune probe [категория] [--prod]     прогнать пробы (без обхода / через боевой путь)
  ztune eval "<стратегия>" [категория]  оценить одну стратегию на тестовом движке
  ztune tune [категория] [--minutes N]  подобрать сейчас
  ztune apply <категория> "<стратегия>" применить вручную (с проверкой и откатом)
  ztune rollback <категория>           вернуть прошлую стратегию
  ztune update [all|zapret2|blobs|lists|seeds|self]
  ztune init                           первичная настройка на роутере (списки, блобы, zapret2, боевой конфиг)
  ztune fw up|down                     поставить/снять правила nftables
  ztune status                         кратко о состоянии
  ztune tg-selftest                    проверить Telegram-ретранслятор (рукопожатие с DC через WS)
  ztune pins [--hosts]                 найти домены, которые режутся по IP, и подменить адрес
                                       (--hosts: записать подмены в hosts Windows, нужны права админа)
  ztune site <ссылка> [all|vpn|lan]    сайт не открывается: проверить, найти путь (обход или VPN) и включить
  ztune trace <url> [N]                время по шагам запроса через боевой путь
  ztune vpn                            проверить туннель VPN-подсети (выходной IP)
  ztune bat [--out файл]               собрать батник для Flowseal (ПК) из лучших подобранных стратегий
                                       YouTube и Discord (сначала ztune tune youtube / discord)
  ztune gencheck [N]                   прогнать стартовые и N сгенерированных стратегий через --dry-run движка
  ztune version

Категории: youtube, discord, pinterest, instagram, whatsapp, steam. Конфиг: -c /etc/ztune/config.json`

func main() {
	cfgPath := defaultConfigPath()
	args := os.Args[1:]
	if len(args) >= 2 && (args[0] == "-c" || args[0] == "--config") {
		cfgPath, args = args[1], args[2:]
	}
	if len(args) == 0 {
		fmt.Println(usage)
		os.Exit(2)
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Println(version)
		return
	}
	if runtime.GOOS == "linux" {
		useRouterTZ("/etc/TZ", "/etc/localtime")
	}
	c, err := config.Load(cfgPath)
	if err != nil {
		fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "daemon":
		err = daemon(ctx, c, cfgPath)
	case "probe":
		err = cmdProbe(ctx, c, args[1:])
	case "eval":
		err = cmdEval(ctx, c, args[1:])
	case "tune":
		err = cmdTune(ctx, c, args[1:])
	case "apply":
		err = cmdApply(ctx, c, args[1:])
	case "rollback":
		err = cmdRollback(ctx, c, args[1:])
	case "update":
		err = cmdUpdate(ctx, c, args[1:])
	case "init":
		err = cmdInit(ctx, c, cfgPath)
	case "fw":
		if len(args) < 2 {
			err = fmt.Errorf("fw up|down")
		} else if args[1] == "up" {
			err = engine.FwUp(c)
		} else {
			err = engine.FwDown()
		}
	case "status":
		err = cmdStatus(c)
	case "tg-selftest":
		err = cmdTGSelftest(ctx, c, args[1:])
	case "pins":
		err = cmdPins(ctx, c, args[1:])
	case "trace":
		err = cmdTrace(ctx, c, args[1:])
	case "site":
		err = cmdSite(ctx, c, args[1:])
	case "gencheck":
		err = cmdGenCheck(c, args[1:])
	case "bat":
		err = cmdBat(c, args[1:])
	case "vpn-import": // из vpn.sh import: ссылка на stdin
		p := c.VPNEnv
		if len(args) > 1 {
			p = args[1]
		}
		err = vpnimport.Run(ctx, os.Stdin, os.Stdout, p, &http.Client{Timeout: 30 * time.Second})
	case "vpn":
		var env *tune.Env
		if env, err = loadEnv(c); err == nil {
			h := env.CheckVPN(ctx)
			if !h.Enabled {
				fmt.Println("VPN-подсеть не настроена (нет", c.VPNEnv+")")
			} else {
				fmt.Printf("VPN: ok=%v выход %s (%s) %s %s\n", h.OK, h.IP, h.Colo, h.RTT, h.Detail)
			}
		}
	default:
		fmt.Println(usage)
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
}

func defaultConfigPath() string {
	return filepath.Join(config.Default().StateDir, "config.json")
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ошибка:", err)
	os.Exit(1)
}

func loadEnv(c config.Config) (*tune.Env, error) {
	st, err := tune.LoadState(c)
	if err != nil {
		return nil, err
	}
	return buildEnv(c, st)
}

func catArg(args []string, def string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return def
}

func printResults(res []probe.Result) {
	for _, r := range res {
		st := "OK  "
		if r.Skipped {
			st = "SKIP"
		} else if !r.OK {
			st = "FAIL"
		}
		extra := ""
		if r.Stage != "" {
			extra = " [" + r.Stage + "] " + r.Err
		}
		fmt.Printf("  %s %-10s %8d байт %6s%s\n", st, r.Target, r.Bytes, r.Duration.Round(10*time.Millisecond), extra)
	}
}

func cmdProbe(ctx context.Context, c config.Config, args []string) error {
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	prod := false
	for _, a := range args {
		if a == "--prod" {
			prod = true
		}
	}
	cats := c.Categories
	if cat := catArg(args, ""); cat != "" {
		cats = []string{cat}
	}
	// при работающем демоне подмены ведёт он, иначе два процесса перетирают dnsmasq
	if !daemonUp(c) {
		env.RefreshPins(ctx)
	}
	if p := env.State.Snapshot().Pins; len(p) > 0 {
		fmt.Println("подмена адресов:", p)
	}
	for _, cat := range cats {
		var score float64
		var res []probe.Result
		if prod {
			if env.Prod == nil {
				return fmt.Errorf("боевого пути нет (это не роутер)")
			}
			score, res = env.CheckProd(ctx, cat)
		} else {
			score, res = env.Baseline(ctx, cat)
		}
		fmt.Printf("%s: %.2f\n", cat, score)
		printResults(res)
	}
	return nil
}

func cmdEval(ctx context.Context, c config.Config, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf(`ztune eval "<стратегия>" [категория]`)
	}
	s, err := strategy.Parse(args[0])
	if err != nil {
		return err
	}
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	cat := catArg(args[1:], "youtube")
	if !daemonUp(c) {
		env.RefreshPins(ctx)
	}
	ev := env.Evaluate(ctx, cat, s, 1)
	if ev.Invalid != "" {
		return fmt.Errorf("стратегия не запускается: %s", ev.Invalid)
	}
	fmt.Printf("%s: %.2f\n", cat, ev.Score)
	printResults(ev.Results)
	return nil
}

func cmdTune(ctx context.Context, c config.Config, args []string) error {
	fs := flag.NewFlagSet("tune", flag.ContinueOnError)
	minutes := fs.Int("minutes", 0, "бюджет времени")
	var rest []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "--minutes") || strings.HasPrefix(args[i], "-minutes") {
			_ = fs.Parse(args[i:])
			break
		}
		rest = append(rest, args[i])
	}
	if *minutes > 0 {
		c.TuneBudget.Duration = time.Duration(*minutes) * time.Minute
	}
	cat := catArg(rest, "")
	if daemonUp(c) {
		return remoteTune(ctx, c, cat, *minutes)
	}
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	fmt.Println(tuneNow(ctx, env, c, cat, 0))
	return nil
}

// tuneNow – подбор одной категории (или ночной по всем, если cat пустая).
// minutes > 0 задаёт бюджет времени вместо c.TuneBudget.
func tuneNow(ctx context.Context, env *tune.Env, c config.Config, cat string, minutes int) string {
	budget := c.TuneBudget.Duration
	if minutes > 0 {
		budget = time.Duration(minutes) * time.Minute
	}
	if cat == "" {
		return env.Night(ctx)
	}
	env.RefreshPins(ctx)
	start := time.Now()
	rep := env.TuneCategory(ctx, cat, time.Now().Add(budget), false)
	env.State.Lock()
	env.State.LastTune, env.State.Report = start, rep
	env.State.Unlock()
	if err := env.State.Save(); err != nil {
		env.Log("error", "состояние: %v", err)
	}
	return rep
}

func cmdApply(ctx context.Context, c config.Config, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf(`ztune apply <категория> "<стратегия>"`)
	}
	if daemonUp(c) {
		return remoteApply(ctx, c, args[0], args[1])
	}
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	return env.Apply(ctx, args[0], args[1], "вручную")
}

func cmdRollback(ctx context.Context, c config.Config, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("ztune rollback <категория>")
	}
	if daemonUp(c) {
		return remoteRollback(ctx, c, args[0])
	}
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	return env.Rollback(ctx, args[0])
}

func cmdStatus(c config.Config) error {
	st, err := tune.LoadState(c)
	if err != nil {
		return err
	}
	d := st.Snapshot()
	for _, cat := range append(c.Categories, "discord-voice") {
		h := d.Health[cat]
		fmt.Printf("%-14s ok=%v score=%.2f checked=%s fallback=%v\n", cat, h.OK, h.Score, h.Checked.Format("02.01 15:04"), d.Fallback[cat])
		if a := d.Active[cat]; a != "" {
			fmt.Printf("  активна: %s\n", a)
		}
		fmt.Printf("  в рейтинге: %d\n", len(d.Board[cat]))
	}
	fmt.Printf("последний подбор: %s\n%s\n", d.LastTune.Format("02.01 15:04"), d.Report)
	b, _ := json.Marshal(d.Versions)
	fmt.Printf("версии: %s\n", b)
	return nil
}

// cmdInit – первичная настройка на роутере: списки, блобы, zapret2, боевой конфиг по умолчанию.
func cmdInit(ctx context.Context, c config.Config, cfgPath string) error {
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		if err := config.Save(cfgPath, c); err != nil {
			return err
		}
		fmt.Println("записан конфиг по умолчанию:", cfgPath)
	}
	cl := update.NewClient(c)
	st, err := tune.LoadState(c)
	if err != nil {
		return err
	}
	if n, err := cl.Lists(ctx, c); err != nil {
		return fmt.Errorf("списки: %w", err)
	} else {
		fmt.Println("списки: изменено", n)
	}
	if n, err := cl.Blobs(ctx, c); err != nil {
		fmt.Println("блобы: часть не скачалась:", err)
	} else {
		fmt.Println("блобы: изменено", n)
	}
	if n, err := cl.FlowsealSeeds(ctx, c); err != nil {
		fmt.Println("стратегии из батников Flowseal:", err)
	} else {
		fmt.Println("стратегии из батников Flowseal:", n)
	}
	if c.ZapretDir != "" {
		res, err := cl.Zapret2(ctx, c, st.Versions["zapret2"])
		if err != nil {
			// GitHub бывает недоступен или упирается в лимит запросов. Повторной установке это
			// не помеха: движок уже стоит, обновится ночью
			if _, e := os.Stat(engine.NfqwsBin(c)); e != nil {
				return fmt.Errorf("zapret2: %w", err)
			}
			fmt.Println("zapret2: обновление не проверил, остаётся установленный:", err)
		} else {
			st.Versions["zapret2"] = res.To
			fmt.Println("zapret2:", res.To)
		}
		// повторная установка не должна затирать то, что уже выбрал подбор
		act := st.Snapshot().Active
		pick := func(cat, seed string) string {
			if s := act[cat]; s != "" {
				return s
			}
			return strategy.SeedLine(seed)
		}
		p := engine.DefaultFixed()
		p.YouTube = pick("youtube", "kdn-2026-11-yt")
		p.Discord = pick("discord", "kdn-2026-11-dc")
		p.Pinterest = pick("pinterest", "flowseal-general-tls")
		p.Extra = map[string]string{}
		for _, cat := range engine.ExtraTLS {
			if slices.Contains(c.Categories, cat) {
				if s := act[cat]; s != "" {
					p.Extra[cat] = s
				} else {
					p.Extra[cat] = strategy.StartLine(cat)
				}
			}
		}
		args, err := engine.ProdArgs(c, p)
		if err != nil {
			return err
		}
		if err := engine.DryRun(c, args); err != nil {
			return err
		}
		if _, err := engine.WriteProd(c, args); err != nil {
			return err
		}
		fmt.Println("боевой конфиг записан (активные стратегии, где их нет – стартовые)")
	}
	return st.Save()
}

func cmdUpdate(ctx context.Context, c config.Config, args []string) error {
	what := catArg(args, "all")
	if what == "self" && daemonUp(c) {
		// бинарник подменяет демон: тогда он сам и перезапустится
		b, err := daemonCall(ctx, c, http.MethodPost, "/api/upgrade", nil)
		if err == nil {
			fmt.Println(strings.TrimSpace(string(b)))
		}
		return err
	}
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	runUpdates(ctx, env, nil, what)
	return env.State.Save()
}

// runUpdates – обновления с проверкой и откатом. relay – чтобы обновить CF-домены.
func runUpdates(ctx context.Context, env *tune.Env, relay *tgrelay.Relay, what string) {
	c := env.Cfg
	cl := update.NewClient(c)
	all := what == "all"
	needRestart := false
	if all || what == "lists" {
		if n, err := cl.Lists(ctx, c); err != nil {
			env.Log("warn", "обновление списков: %v", err)
		} else if n > 0 {
			env.Log("info", "списки обновлены (%d файлов)", n)
			needRestart = true
		}
	}
	if all || what == "blobs" {
		if n, err := cl.Blobs(ctx, c); err != nil {
			env.Log("warn", "обновление блобов: %v", err)
		} else if n > 0 {
			env.Log("info", "блобы обновлены (%d файлов)", n)
			needRestart = true
		}
	}
	if all || what == "seeds" {
		if n, err := cl.FlowsealSeeds(ctx, c); err != nil {
			env.Log("warn", "стратегии из батников Flowseal: %v", err)
		} else {
			env.Log("info", "стратегии из батников Flowseal: %d", n)
		}
	}
	if (all || what == "zapret2") && c.ZapretDir != "" {
		env.State.Lock()
		cur := env.State.Versions["zapret2"]
		env.State.Unlock()
		res, err := cl.Zapret2(ctx, c, cur)
		switch {
		case err != nil:
			env.Log("warn", "обновление zapret2: %v", err)
		case res.Updated:
			ok := engine.RestartProd() == nil
			if ok {
				for _, cat := range c.Categories {
					if s, _ := env.CheckProd(ctx, cat); s < 0.75 {
						ok = false
					}
				}
			}
			if !ok {
				rbErr := res.Rollback()
				_ = engine.RestartProd()
				env.Log("error", "zapret2 %s сломал обход, вернул %s (%v)", res.To, res.From, rbErr)
			} else {
				env.State.Lock()
				env.State.Versions["zapret2"] = res.To
				env.State.Unlock()
				env.Log("info", "zapret2 обновлён: %s → %s", res.From, res.To)
				needRestart = false
			}
		}
	}
	if needRestart && env.Prod != nil {
		if err := engine.RestartProd(); err != nil {
			env.Log("error", "перезапуск после обновления: %v", err)
		}
	}
	if relay != nil && (all || what == "cf") {
		relay.SetCF(cl.CFDomains(ctx))
	}
	if all {
		checkUpgrade(ctx, env, cl)
	}
	if what == "self" { // ставится только по команде: из админки, бота или ztune update self
		exe, _ := os.Executable()
		if v, updated, err := cl.Self(ctx, c, version, exe); err != nil {
			env.Log("warn", "самообновление: %v", err)
		} else if updated {
			env.Log("info", "ztune обновлён до %s, перезапускаюсь", v)
			env.State.Lock()
			env.State.Upgrade.Available = false
			env.State.Unlock()
			_ = env.State.Save()
			os.Exit(0) // procd поднимет новый бинарник
		}
	}
}

// plainNotes убирает из описания релиза разметку GitHub и служебную строку «Full Changelog».
func plainNotes(s string) string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		if strings.Contains(l, "Full Changelog") {
			continue
		}
		l = strings.ReplaceAll(strings.ReplaceAll(l, "**", ""), "__", "")
		l = strings.TrimLeft(l, "# ")
		if strings.HasPrefix(l, "* ") {
			l = "- " + l[2:]
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// checkUpgrade смотрит, не вышла ли новая версия, и один раз пишет о ней в бота.
func checkUpgrade(ctx context.Context, env *tune.Env, cl *update.Client) {
	rel, newer, err := cl.CheckSelf(ctx, env.Cfg, version)
	if err != nil {
		env.Log("warn", "проверка новой версии: %v", err)
		return
	}
	if rel.Tag == "" {
		return
	}
	env.State.Lock()
	u := &env.State.Upgrade
	u.Available, u.Latest, u.URL, u.Checked = newer, rel.Tag, rel.HTML, time.Now()
	u.Notes = short(plainNotes(rel.Body), 1500)
	tell := newer && u.Notified != rel.Tag
	if tell {
		u.Notified = rel.Tag
	}
	env.State.Unlock()
	if !tell {
		return
	}
	env.Log("info", "вышла новая версия router-daemon %s (сейчас %s)", rel.Tag, version)
	msg := fmt.Sprintf("Вышла новая версия router-daemon %s, у тебя %s.", rel.Tag, version)
	if u.Notes != "" {
		msg += "\n\nЧто нового:\n" + short(u.Notes, 1200)
	}
	env.Notify(msg + "\n\nОбновить: /upgrade или кнопка в админке.")
}

// nextAt – ближайшее время "ЧЧ:ММ" по местному времени.
func nextAt(hhmm string, now time.Time) time.Time {
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil {
		h, m = 4, 0
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !t.After(now) {
		t = t.Add(24 * time.Hour)
	}
	return t
}

// refreshProd после самообновления добавляет в боевой конфиг профиль, которого в старой версии не было.
func refreshProd(ctx context.Context, env *tune.Env) {
	refreshTelegram(ctx, env)
	if env.Prod == nil || !engine.HasWindow(env.Cfg) {
		return
	}
	b, err := os.ReadFile(filepath.Join(env.Cfg.StateDir, engine.ProdArgsFile))
	cur := env.State.Snapshot().Active["youtube"]
	if err != nil || cur == "" || strings.Contains(string(b), "--name=youtube-window") {
		return
	}
	if err := env.Apply(ctx, "youtube", cur, "новый профиль после обновления"); err != nil {
		env.Log("warn", "профиль для закрытых адресов YouTube не встал: %v", err)
	}
}

// refreshTelegram ставит профиль telegram, если боевой конфиг записан версией, где его ещё не было.
func refreshTelegram(ctx context.Context, env *tune.Env) {
	if env.Prod == nil || !slices.Contains(env.Cfg.Categories, "telegram") {
		return
	}
	b, err := os.ReadFile(filepath.Join(env.Cfg.StateDir, engine.ProdArgsFile))
	if err != nil || strings.Contains(string(b), "--name=telegram") {
		return
	}
	if err := update.NewClient(env.Cfg).EnsureTelegramList(ctx, env.Cfg); err != nil {
		env.Log("warn", "список доменов Telegram: %v", err)
		return
	}
	line := env.State.Snapshot().Active["telegram"]
	if line == "" {
		line = strategy.StartLine("telegram")
	}
	if err := env.Apply(ctx, "telegram", line, "своя стратегия вместо общей с Discord"); err != nil {
		env.Log("warn", "профиль Telegram не встал: %v", err)
	}
}

func daemon(ctx context.Context, c config.Config, cfgPath string) error {
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	env.Log("info", "ztune %s запущен", version)
	if runtime.GOOS == "linux" {
		// после самообновления и смены настроек правила должны быть от этой версии, а движок не перезапускался
		if err := engine.FwUp(c); err != nil {
			env.Log("warn", "правила nftables не встали: %v", err)
		}
	}

	var relay *tgrelay.Relay
	if c.TGRelay {
		relay = tgrelay.New(c.TGRelayListen, netx.New(netx.Options{DNSServer: c.DNSServer}), func(s string) { env.Log("info", "%s", s) })
		relay.SetCF(update.NewClient(c).CFDomains(ctx))
		go func() {
			if err := relay.Serve(ctx); err != nil {
				env.Log("error", "telegram-ws: %v", err)
			}
		}()
		env.Applied = func(cat string) {
			if cat == "telegram" {
				relay.RetryCF()
			}
		}
	}

	busy := &atomic.Bool{}
	busyWhat := &atomic.Value{}
	busyWhat.Store("")
	sites := vpnsites.New(c.StateDir, c.ListDir) // один на админку и бота: внутри замок на запись
	fixer := sitefix.New(env, sites)
	if runtime.GOOS == "linux" && env.VPNConfigured() {
		go siteRoutes(ctx, c, sites)
	}
	srv := &admin.Server{Cfg: c, Env: env, Relay: relay, Version: version, Started: time.Now(), Busy: busy, BusyWhat: busyWhat,
		CfgPath: cfgPath, Sites: sites, Fixer: fixer,
		Restart: func() {
			env.Log("info", "настройки изменены из админки, перезапуск")
			_ = env.State.Save()
			os.Exit(0) // procd (respawn) поднимет демона с новым конфигом
		},
		Act: admin.Actions{
			Tune:     func(cat string, min int) { tuneNow(ctx, env, c, cat, min) },
			Check:    func() { env.Watch(ctx) },
			Update:   func() { runUpdates(ctx, env, relay, "all") },
			Upgrade:  func() { runUpdates(ctx, env, relay, "self") },
			Apply:    func(ctx context.Context, cat, s string) error { return env.Apply(ctx, cat, s, "из админки") },
			Rollback: env.Rollback,
			CheckVPN: func(ctx context.Context) tune.VPNHealth { return env.CheckVPN(ctx) },
		}}
	if tgBot != nil {
		bd := &botDeps{env: env, c: c, relay: relay, busy: busy, busyWhat: busyWhat, sites: sites, fixer: fixer,
			tuneFn:  func(cat string, min int) string { return tuneNow(ctx, env, c, cat, min) },
			update:  func() { runUpdates(ctx, env, relay, "all") },
			upgrade: func() { runUpdates(ctx, env, relay, "self") },
			send:    func(s string) { _ = tgBot.Send(s) }}
		go tgBot.Serve(ctx, botCommands, bd.handle, func(f string, a ...any) { env.Log("warn", f, a...) })
		env.Notify("router-daemon запущен, версия " + version + ". Команды: /help")
	}
	if c.AdminListen != "" {
		hs := &http.Server{Addr: c.AdminListen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				env.Log("error", "админка: %v", err)
			}
		}()
		go func() { <-ctx.Done(); _ = hs.Close() }()
	}

	// фоновые операции не должны идти одновременно с действиями из админки
	// false - не запустилось, занято другим
	runExclusive := func(what string, f func()) bool {
		if !busy.CompareAndSwap(false, true) {
			return false
		}
		busyWhat.Store(what)
		defer busy.Store(false)
		f()
		return true
	}

	// Новую версию проверяем в своей горутине: сторож с экстренным подбором и ночной подбор
	// держат основной цикл десятки минут, а уведомление о релизе ждать их не должно.
	go func() {
		t := time.NewTimer(3 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			checkUpgrade(ctx, env, update.NewClient(c))
			_ = env.State.Save()
			t.Reset(6 * time.Hour)
		}
	}()

	refreshProd(ctx, env)
	watch := time.NewTicker(c.WatchEvery.Duration)
	defer watch.Stop()
	nextTune := nextAt(c.TuneAt, time.Now())
	nextUpdate := time.Now().Add(3 * time.Minute)
	nextCF := time.Now().Add(20 * time.Second) // первая проверка подмен вскоре после старта
	nextVPN := time.Now().Add(time.Minute)
	vpnBusy, winBusy := &atomic.Bool{}, &atomic.Bool{}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	env.Log("info", "следующий подбор: %s", nextTune.Format("02.01 15:04"))
	for {
		select {
		case <-ctx.Done():
			_ = env.State.Save()
			return nil
		case <-watch.C:
			runExclusive("проверка", func() { env.Watch(ctx) })
		case now := <-tick.C:
			if winBusy.CompareAndSwap(false, true) {
				go func() { defer winBusy.Store(false); env.LearnWindow(ctx) }()
			}
			if now.After(nextTune) {
				nextTune = nextAt(c.TuneAt, now.Add(time.Minute))
				runExclusive("подбор", func() { env.Night(ctx) })
			}
			if now.After(nextUpdate) {
				nextUpdate = now.Add(c.UpdateEvery.Duration)
				if !runExclusive("обновление", func() { runUpdates(ctx, env, relay, "all") }) {
					nextUpdate = now.Add(10 * time.Minute) // занято действием из админки или бота, повторим скоро
				}
			}
			if now.After(nextVPN) && c.VPNCheckEvery.Duration > 0 {
				nextVPN = now.Add(c.VPNCheckEvery.Duration)
				// лёгкая проверка, идёт параллельно подбору и не занимает busy
				if vpnBusy.CompareAndSwap(false, true) {
					go func() { defer vpnBusy.Store(false); env.CheckVPN(ctx); _ = env.State.Save() }()
				}
			}
			if now.After(nextCF) {
				nextCF = now.Add(6 * time.Hour)
				if relay != nil {
					go relay.SetCF(update.NewClient(c).CFDomains(ctx))
				}
				runExclusive("подмена адресов", func() { env.RefreshPins(ctx) })
			}
		}
	}
}

// cmdTGSelftest поднимает ретранслятор и делает через него настоящее рукопожатие с DC.
// На роутере исходящие соединения ретранслятора идут через боевой обход.
// На ПК их ловит тестовый winws2 со стратегией для Discord (диапазон портов тестера).
func cmdTGSelftest(ctx context.Context, c config.Config, args []string) error {
	listen := "127.0.0.1:18444"
	d := netx.New(netx.Options{DNSServer: c.DNSServer})
	if runtime.GOOS == "windows" && c.WinBindIface != "" {
		ip, err := netx.FirstIPv4(c.WinBindIface)
		if err != nil {
			return err
		}
		d = netx.New(netx.Options{BindIP: ip, PortLo: c.WinPortLo, PortHi: c.WinPortHi, DNSServer: "https://1.1.1.1/dns-query"})
		if c.WinwsPath != "" {
			line := strategy.SeedLine("kdn-2026-11-dc")
			if len(args) > 0 {
				line = args[0]
			}
			t, err := engine.StartTestWindows(c, strategy.MustParse(line))
			if err != nil {
				return err
			}
			defer t.Stop()
			fmt.Println("тестовый winws2 со стратегией:", line)
		}
	}
	r := tgrelay.New(listen, d, func(s string) { fmt.Println("  relay:", s) })
	r.SetCF(update.NewClient(c).CFDomains(ctx))
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = r.Serve(rctx) }()
	time.Sleep(300 * time.Millisecond)
	p := probe.NewProber(netx.New(netx.Options{}))
	for _, dc := range selftestDCs(args) {
		start := time.Now()
		res := p.Run(ctx, probe.Target{Name: fmt.Sprintf("DC%d", dc), Kind: probe.KindMTProto,
			Endpoints: []string{fmt.Sprintf("%d:%s", dc, listen)}, Timeout: 40 * time.Second})
		st := r.Stats()
		fmt.Printf("DC%d: ok=%v %s %s (ws=%d cf=%d pool=%d direct=%d)\n", dc, res.OK, res.Err, time.Since(start).Round(time.Millisecond), st.WS, st.CF, st.Pooled, st.Direct)
	}
	return nil
}

// cmdGenCheck сверяет генератор с настоящим парсером движка: всё, что он выдаёт, должно запускаться.
func cmdGenCheck(c config.Config, args []string) error {
	n := 200
	if len(args) > 0 {
		fmt.Sscanf(args[0], "%d", &n)
	}
	dry := func(s strategy.Strategy) error {
		if runtime.GOOS == "windows" {
			return engine.DryRunWindows(c, s)
		}
		a := append([]string{fmt.Sprintf("--qnum=%d", c.QueueTest)}, engine.TestArgs(c, filepath.Join(c.ZapretDir, "lua"), s)...)
		return engine.DryRun(c, a)
	}
	bad := 0
	for _, sd := range strategy.Seeds {
		if err := dry(strategy.MustParse(sd.Line)); err != nil {
			if strings.Contains(err.Error(), "elevation") {
				return fmt.Errorf("winws2 нужны права администратора, запусти из PowerShell от администратора")
			}
			bad++
			fmt.Printf("СТАРТОВАЯ %s: %v\n", sd.Source, err)
		}
	}
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	seeds := strategy.SeedStrategies()
	tested, skipped := 0, 0
	for i := 0; i < n; i++ {
		var s strategy.Strategy
		switch i % 3 {
		case 0:
			s = strategy.Random(r)
		case 1:
			s = strategy.Mutate(r, seeds[r.Intn(len(seeds))])
		default:
			s = strategy.Crossover(r, seeds[r.Intn(len(seeds))], seeds[r.Intn(len(seeds))])
		}
		if strategy.Validate(s) != nil || len(engine.MissingBlobs(c, s)) > 0 {
			skipped++
			continue
		}
		tested++
		if err := dry(s); err != nil {
			bad++
			fmt.Printf("ПЛОХАЯ: %s\n  %v\n", s, err)
		}
	}
	fmt.Printf("стартовых %d, сгенерировано %d (отсеяно валидатором %d), отвергнуто движком %d\n", len(strategy.Seeds), tested, skipped, bad)
	if bad > 0 {
		return fmt.Errorf("движок отверг %d стратегий", bad)
	}
	return nil
}

// selftestDCs – DC из аргументов ("1 2 3 4 5" или "all"), по умолчанию 2 и 4.
func selftestDCs(args []string) []int {
	var out []int
	for _, a := range args {
		if a == "all" {
			return []int{1, 2, 3, 4, 5}
		}
		var n int
		if _, err := fmt.Sscan(a, &n); err == nil && n >= 1 && n <= 5 {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return []int{2, 4}
	}
	return out
}

// siteRoutes держит в туннеле настоящие адреса сайтов, которым включён VPN (vpnsites.Router).
func siteRoutes(ctx context.Context, c config.Config, sites *vpnsites.Store) {
	d := netx.New(netx.Options{})
	r := &vpnsites.Router{Sites: sites, File: filepath.Join(c.RunDir, "site-routes.txt"), Run: vpnsites.IPRoute,
		Resolve: func(ctx context.Context, h string) []string {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			ips, _ := d.LookupVia(ctx, "https://1.1.1.1/dns-query", h)
			return ips
		}}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		r.Sync(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-sites.Changed():
		}
	}
}
