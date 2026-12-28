// Package tune – подбор стратегий: оценка кандидатов, ночной перебор,
// применение с проверкой и откатом, сторож.
package tune

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"time"

	"ztune/internal/config"
	"ztune/internal/engine"
	"ztune/internal/flowseal"
	"ztune/internal/netx"
	"ztune/internal/pins"
	"ztune/internal/probe"
	"ztune/internal/strategy"
)

// Env – всё, что нужно подборщику от платформы.
type Env struct {
	Cfg   config.Config
	State *State
	// StartTest поднимает тестовый движок с кандидатом.
	StartTest func(strategy.Strategy) (engine.Tester, error)
	// Test – пробы через тестовый путь (метка/порты тестера).
	Test *probe.Prober
	// Prod – пробы через боевой путь (без метки). nil – боевого движка нет (ПК).
	Prod *probe.Prober
	// ApplyProd пишет боевые профили и перезапускает движок; возвращает функцию отката.
	ApplyProd func(engine.Profiles) (rollback func() error, err error)
	// Notify – уведомление наружу (Telegram-бот и т.п.), может быть nil.
	Notify func(string)
	// Applied вызывается, когда у категории сменилась боевая стратегия, может быть nil.
	Applied func(cat string)

	busy sync.Mutex // один подбор/переключение за раз

	windowSeen    map[string]time.Time // группа адресов Google → когда проверяли (под busy)
	lastRepin     time.Time            // внеочередная проверка подмен адресов (под busy)
	lastWindow    time.Time            // внеочередной поиск закрытых адресов (под busy)
	lastEmergency map[string]time.Time // когда был экстренный подбор категории (под State.mu)
}

// Log пишет событие в журнал состояния и в stdout.
func (e *Env) Log(level, format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	fmt.Printf("%s [%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), level, msg)
	e.State.mu.Lock()
	e.State.addEvent(level, msg)
	e.State.mu.Unlock()
}

func (e *Env) notify(format string, a ...any) {
	if e.Notify != nil {
		e.Notify(fmt.Sprintf(format, a...))
	}
}

// RefreshPins ищет домены, которые режутся по IP, и подменяет им адрес
// (для проб ztune и, на роутере, для всей сети через dnsmasq).
func (e *Env) RefreshPins(ctx context.Context) {
	p := e.Test
	if e.Prod != nil {
		p = e.Prod
	}
	prev := e.State.Snapshot().Pins
	// группы выключенных категорий не проверяем, их записи в dnsmasq снимутся ниже
	got, res := pins.Check(ctx, p.D, pins.For(e.Cfg.Categories), prev)
	netx.SetPins(got)
	e.State.mu.Lock()
	old := e.State.Pins
	e.State.Pins = got
	e.State.mu.Unlock()
	same := len(old) == len(got)
	for h, ip := range got {
		if old[h] != ip {
			same = false
		}
	}
	if !same {
		var parts []string
		for _, r := range res {
			switch {
			case r.Pin != "":
				parts = append(parts, fmt.Sprintf("%s → %s (свой %s режется по IP)", r.Host, r.Pin, r.OwnIP))
			case r.Blocked:
				parts = append(parts, fmt.Sprintf("%s режется по IP, замены нет", r.Host))
			}
		}
		if len(parts) == 0 {
			parts = append(parts, "подмены сняты, свои адреса снова доступны")
		}
		e.Log("info", "подмена адресов: %s", strings.Join(parts, "; "))
	}
	if changed, err := pins.ApplyDnsmasq(pins.Default, got); err != nil {
		e.Log("error", "dnsmasq: %v", err)
	} else if changed {
		e.Log("info", "dnsmasq: подмены адресов обновлены для всей сети")
	}
}

// Eval – результат оценки кандидата.
type Eval struct {
	Score   float64
	Invalid string
	Results []probe.Result
}

// tlsTargets – пробы категории без UDP-голоса (кандидат – TLS-стратегия).
func (e *Env) tlsTargets(cat string, light bool) []probe.Target {
	var out []probe.Target
	for _, t := range e.Cfg.TargetsFor(cat, light) {
		if t.Kind != probe.KindVoice {
			out = append(out, t)
		}
	}
	return out
}

// runTargets прогоняет пробы rounds раз и считает взвешенную оценку.
// Внутри раунда пробы идут параллельно: кандидат, который всё режет, иначе съедает
// по 8-15 секунд на каждую пробу.
func runTargets(ctx context.Context, p *probe.Prober, ts []probe.Target, rounds int) (float64, []probe.Result) {
	var sum, wsum float64
	var res []probe.Result
	for r := 0; r < rounds && ctx.Err() == nil; r++ {
		out := make([]probe.Result, len(ts))
		var wg sync.WaitGroup
		for i, t := range ts {
			wg.Add(1)
			go func(i int, t probe.Target) {
				defer wg.Done()
				out[i] = p.Run(ctx, t)
			}(i, t)
		}
		wg.Wait()
		for i, t := range ts {
			rr := out[i]
			res = append(res, rr)
			if rr.Skipped {
				continue
			}
			w := t.Weight
			if w == 0 {
				w = 1
			}
			sum += w * rr.Score(t.MinBytes)
			wsum += w
		}
	}
	if wsum == 0 {
		return 0, res
	}
	return sum / wsum, res
}

// progress – строчка хода подбора в stdout (на роутере видна в logread), не в журнал админки.
func progress(format string, a ...any) {
	fmt.Printf("%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

// Evaluate поднимает тестовый движок с кандидатом и прогоняет пробы категории.
func (e *Env) Evaluate(ctx context.Context, cat string, s strategy.Strategy, rounds int) Eval {
	if err := strategy.Validate(s); err != nil {
		return Eval{Invalid: err.Error()}
	}
	if miss := engine.MissingBlobs(e.Cfg, s); len(miss) > 0 {
		return Eval{Invalid: "нет блобов: " + strings.Join(miss, ",")}
	}
	t, err := e.StartTest(s)
	if err != nil {
		return Eval{Invalid: "движок не стартует: " + err.Error()}
	}
	defer t.Stop()
	if !t.Alive() {
		return Eval{Invalid: "движок упал: " + firstLine(t.Log())}
	}
	score, res := runTargets(ctx, e.Test, e.tlsTargets(cat, false), rounds)
	if !t.Alive() {
		return Eval{Invalid: "движок упал во время теста: " + firstLine(t.Log()), Results: res}
	}
	return Eval{Score: score, Results: res}
}

// Baseline – пробы без обхода: заблокировано ли вообще.
func (e *Env) Baseline(ctx context.Context, cat string) (float64, []probe.Result) {
	return runTargets(ctx, e.Test, e.tlsTargets(cat, false), 1)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// candidate – кандидат на ночь.
type candidate struct {
	s      strategy.Strategy
	source string
}

// generate готовит n новых кандидатов для категории, которых ещё нет в рейтинге.
func (e *Env) generate(r *rand.Rand, cat string, n int) []candidate {
	e.State.mu.Lock()
	board := e.State.sorted(cat)
	e.State.mu.Unlock()
	seen := map[string]bool{}
	for _, b := range board {
		seen[b.Strategy] = true
	}
	var top []strategy.Strategy
	for _, b := range board {
		if b.Invalid != "" || b.Score < 0.5 {
			continue
		}
		if s, err := strategy.Parse(b.Strategy); err == nil {
			top = append(top, s)
		}
		if len(top) >= 6 {
			break
		}
	}
	var out []candidate
	push := func(s strategy.Strategy, src string) {
		k := s.String()
		if seen[k] || strategy.Validate(s) != nil || len(engine.MissingBlobs(e.Cfg, s)) > 0 {
			return
		}
		seen[k] = true
		out = append(out, candidate{s, src})
	}
	// стартовые, которых ещё не пробовали
	for _, sd := range strategy.Seeds {
		if len(out) >= n/3 {
			break
		}
		push(strategy.MustParse(sd.Line), "seed:"+sd.Source)
	}
	// стратегии из свежих батников Flowseal (обновляются раз в сутки), в случайном порядке
	fs := flowseal.Load(e.Cfg.StateDir).Seeds[cat]
	limit := len(out) + max(2, n/4)
	for _, i := range r.Perm(len(fs)) {
		if len(out) >= limit {
			break
		}
		if s, err := strategy.Parse(fs[i].Line); err == nil {
			push(s, fs[i].Source)
		}
	}
	seeds := strategy.SeedStrategies()
	parents := top
	if len(parents) == 0 {
		parents = seeds
	}
	for tries := 0; len(out) < n && tries < n*20; tries++ {
		switch x := r.Intn(10); {
		case x < 5:
			push(strategy.Mutate(r, parents[r.Intn(len(parents))]), "mutate")
		case x < 7:
			a := parents[r.Intn(len(parents))]
			b := seeds[r.Intn(len(seeds))]
			if len(parents) > 1 && r.Intn(2) == 0 {
				b = parents[r.Intn(len(parents))]
			}
			push(strategy.Crossover(r, a, b), "cross")
		default:
			push(strategy.Random(r), "random")
		}
	}
	return out
}

// TuneCategory – ночной подбор одной категории. Возвращает краткий отчёт.
func (e *Env) TuneCategory(ctx context.Context, cat string, deadline time.Time, emergency bool) string {
	c := e.Cfg
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	base, _ := e.Baseline(ctx, cat)
	e.Log("info", "%s: без обхода %.2f", cat, base)

	// 1. перепроверить лидеров: DPI меняется, вчерашние оценки стареют
	e.State.mu.Lock()
	leaders := e.State.sorted(cat)
	active := e.State.Active[cat]
	e.State.mu.Unlock()
	recheck := 0
	for _, l := range leaders {
		if recheck >= 6 || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		if l.Invalid != "" {
			continue
		}
		s, err := strategy.Parse(l.Strategy)
		if err != nil {
			continue
		}
		ev := e.Evaluate(ctx, cat, s, c.Rounds+1)
		e.State.mu.Lock()
		if ev.Invalid != "" {
			l.Invalid = ev.Invalid
		} else {
			l.record(ev.Score, c.Rounds+1)
		}
		e.State.mu.Unlock()
		recheck++
		progress("%s: перепроверка %d: %.2f %s", cat, recheck, ev.Score, describe(ev.Results))
	}

	// 2. новые кандидаты
	n := c.Candidates
	if emergency {
		n = max(8, n/3)
	}
	cands := e.generate(r, cat, n)
	tested, good := 0, 0
	for _, cd := range cands {
		if time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		ev := e.Evaluate(ctx, cat, cd.s, c.Rounds)
		tested++
		if ev.Invalid != "" {
			progress("%s: %d/%d не запустилась: %s", cat, tested, len(cands), ev.Invalid)
		} else {
			progress("%s: %d/%d %.2f [%s] %s", cat, tested, len(cands), ev.Score, cd.source, describe(ev.Results))
		}
		e.State.mu.Lock()
		en := e.State.upsert(cat, cd.s.String(), cd.source)
		if ev.Invalid != "" {
			en.Invalid = ev.Invalid
			e.State.mu.Unlock()
			continue
		}
		en.record(ev.Score, c.Rounds)
		e.State.mu.Unlock()
		// 3. перспективных подтверждаем повторными прогонами
		if ev.Score >= 0.75 && time.Now().Before(deadline) {
			ev2 := e.Evaluate(ctx, cat, cd.s, c.ConfirmRounds)
			progress("%s: подтверждение %.2f: %s", cat, ev2.Score, cd.s)
			e.State.mu.Lock()
			if ev2.Invalid == "" {
				en.record(ev2.Score, c.ConfirmRounds)
			}
			e.State.mu.Unlock()
			if ev2.Score >= 0.9 {
				good++
			}
		}
	}

	// 4. выбрать лучшего и, если он заметно лучше активной, применить
	e.State.mu.Lock()
	e.State.prune(cat, c.BoardSize)
	var best *Entry
	for _, en := range e.State.sorted(cat) {
		if en.Invalid == "" && en.Runs >= c.ConfirmRounds && en.LastRun.After(deadline.Add(-24*time.Hour)) {
			best = en
			break
		}
	}
	activeScore := 0.0
	if a := e.State.entry(cat, active); a != nil {
		activeScore = a.LastScore
	}
	e.State.mu.Unlock()

	rep := fmt.Sprintf("%s: без обхода %.2f, перепроверено %d, новых %d, хороших %d", cat, base, recheck, tested, good)
	if base >= 0.9 {
		// провайдер сейчас это не режет: высокие оценки ничего не говорят о стратегиях
		rep += " (без обхода и так открывается, оценки сейчас ничего не доказывают)"
	}
	if best == nil {
		return rep + ", лучшего не нашлось"
	}
	rep += fmt.Sprintf(", лучшая %.2f (активная %.2f)", best.Score, activeScore)
	// применяем, если лучшая заметно лучше активной; совсем слабые (< 0.6) не трогаем
	if best.Strategy != active && best.Score >= 0.6 && best.Score >= activeScore+0.05 {
		if err := e.Apply(ctx, cat, best.Strategy, "подбор"); err != nil {
			rep += ", применить не вышло: " + err.Error()
		} else {
			rep += ", применена"
		}
	}
	return rep
}

// Night – полный ночной подбор по всем категориям.
func (e *Env) Night(ctx context.Context) string {
	if !e.busy.TryLock() {
		return "подбор уже идёт"
	}
	defer e.busy.Unlock()
	start := time.Now()
	deadline := start.Add(e.Cfg.TuneBudget.Duration)
	e.RefreshPins(ctx)
	e.learnWindow(ctx, true)
	var reps []string
	cats := e.Cfg.Categories
	// бюджет делится по весам: YouTube и Discord важнее остальных
	weight := func(c string) float64 {
		if c == "youtube" || c == "discord" {
			return 1
		}
		return 0.5
	}
	for i, cat := range cats {
		rest := 0.0
		for _, c := range cats[i:] {
			rest += weight(c)
		}
		share := time.Duration(float64(time.Until(deadline)) * weight(cat) / rest)
		reps = append(reps, e.TuneCategory(ctx, cat, time.Now().Add(share), false))
	}
	rep := strings.Join(reps, "\n")
	e.State.mu.Lock()
	e.State.LastTune = start
	e.State.Report = rep
	e.State.mu.Unlock()
	_ = e.State.Save()
	e.Log("info", "подбор за %s:\n%s", time.Since(start).Round(time.Second), rep)
	e.notify("Ночной подбор:\n%s", rep)
	return rep
}

// profiles собирает боевые профили из активных стратегий с заменой одной категории.
func (e *Env) profiles(cat, strat string) engine.Profiles {
	e.State.mu.Lock()
	defer e.State.mu.Unlock()
	p := engine.DefaultFixed()
	get := func(c string) string {
		if c == cat {
			return strat
		}
		return e.State.Active[c]
	}
	p.YouTube = get("youtube")
	p.Discord = get("discord")
	p.Pinterest = get("pinterest")
	// пока подбор ещё ничего не выбрал – свежие рабочие стратегии из конфига 2026-11
	if p.YouTube == "" {
		p.YouTube = strategy.SeedLine("kdn-2026-11-yt")
	}
	if p.Discord == "" {
		p.Discord = strategy.SeedLine("kdn-2026-11-dc")
	}
	if p.Pinterest == "" {
		p.Pinterest = strategy.SeedLine("flowseal-general-tls")
	}
	p.Extra = map[string]string{}
	for _, c := range engine.ExtraTLS {
		if !slices.Contains(e.Cfg.Categories, c) {
			continue // категория выключена в конфиге – её профиль не ставим
		}
		if s := get(c); s != "" {
			p.Extra[c] = s
		} else {
			p.Extra[c] = strategy.StartLine(c)
		}
	}
	return p
}

// Apply делает стратегию активной: пишет боевой конфиг, перезапускает движок,
// проверяет категорию боевыми пробами и откатывает, если стало хуже.
func (e *Env) Apply(ctx context.Context, cat, strat, why string) error {
	if _, err := strategy.Parse(strat); err != nil {
		return err
	}
	if e.ApplyProd == nil || e.Prod == nil {
		// на ПК боевого движка нет – просто запоминаем рекомендацию
		e.State.mu.Lock()
		e.State.setActive(cat, strat)
		e.State.mu.Unlock()
		_ = e.State.Save()
		e.Log("info", "%s: рекомендована стратегия (%s): %s", cat, why, strat)
		return nil
	}
	rollback, err := e.ApplyProd(e.profiles(cat, strat))
	if err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	score, res := runTargets(ctx, e.Prod, e.tlsTargets(cat, true), 2)
	if score < 0.75 {
		rbErr := rollback()
		e.State.mu.Lock()
		if en := e.State.entry(cat, strat); en != nil {
			en.ProdFails++
		}
		e.State.mu.Unlock()
		e.Log("warn", "%s: после применения %.2f, откат (%v). %s", cat, score, rbErr, describe(res))
		return fmt.Errorf("боевая проверка %.2f, откатил", score)
	}
	e.State.mu.Lock()
	e.State.setActive(cat, strat)
	e.State.mu.Unlock()
	_ = e.State.Save()
	if e.Applied != nil {
		e.Applied(cat)
	}
	e.Log("info", "%s: применена стратегия (%s, проверка %.2f): %s", cat, why, score, strat)
	e.notify("%s: новая стратегия (%s), проверка %.2f", cat, why, score)
	return nil
}

// Rollback возвращает предыдущую активную стратегию категории.
func (e *Env) Rollback(ctx context.Context, cat string) error {
	e.State.mu.Lock()
	h := e.State.History[cat]
	e.State.mu.Unlock()
	if len(h) == 0 {
		return fmt.Errorf("%s: откатывать некуда", cat)
	}
	return e.Apply(ctx, cat, h[0], "ручной откат")
}

func describe(res []probe.Result) string {
	var parts []string
	for _, r := range res {
		if r.Skipped {
			continue
		}
		s := r.Target + ":ok"
		if !r.OK {
			s = r.Target + ":" + r.Stage
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}
