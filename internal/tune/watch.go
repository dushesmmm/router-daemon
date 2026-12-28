package tune

import (
	"bufio"
	"context"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"ztune/internal/engine"
	"ztune/internal/pins"
	"ztune/internal/probe"
	"ztune/internal/strategy"
)

// CheckProd – лёгкая проверка категории через боевой путь.
func (e *Env) CheckProd(ctx context.Context, cat string) (float64, []probe.Result) {
	ts := e.Cfg.TargetsFor(cat, true)
	if cat == "discord-voice" {
		e.State.mu.Lock()
		eps := e.voiceEndpoints()
		e.State.mu.Unlock()
		for i := range ts {
			ts[i].Endpoints = eps
		}
	}
	return runTargets(ctx, e.Prod, ts, 1)
}

// Watch – одна итерация сторожа: проверить категории, при падении переключиться.
func (e *Env) Watch(ctx context.Context) {
	if e.Prod == nil {
		return
	}
	if !e.busy.TryLock() {
		return // идёт подбор – не мешаем
	}
	defer e.busy.Unlock()
	// мёртвый движок – не повод менять стратегии: сначала поднять его
	if !engine.ProdRunning() {
		if err := engine.RestartProd(); err != nil {
			e.Log("error", "боевой nfqws2 не запущен и не поднимается: %v", err)
		} else {
			e.Log("warn", "боевой nfqws2 не был запущен, поднял")
			e.notify("Обход был выключен (nfqws2 не работал), сторож его поднял")
		}
	}
	e.learnVoice()
	cats := append(append([]string{}, e.Cfg.Categories...), "discord-voice", "quic")
	// сначала все категории и дешёвое переключение по рейтингу, экстренные подборы потом:
	// иначе 25 минут подбора одной категории держат остальные упавшими
	var emergency []string
	for _, cat := range cats {
		score, res := e.CheckProd(ctx, cat)
		// DNS мог перейти на адрес, который закрыт по IP: стратегией это не лечится, нужен другой адрес
		if score < 0.75 && e.repin(ctx, cat) {
			score, res = e.CheckProd(ctx, cat)
		}
		// видео могло перейти на адрес, закрытый целиком: его открывает окно, а не другая стратегия
		if cat == "youtube" && score < 0.75 && e.rewindow(ctx) {
			score, res = e.CheckProd(ctx, cat)
		}
		allSkipped := true
		for _, r := range res {
			if !r.Skipped {
				allSkipped = false
			}
		}
		if allSkipped {
			continue
		}
		e.State.mu.Lock()
		h := e.State.Health[cat]
		h.Score, h.Checked, h.Detail = score, time.Now(), describe(res)
		h.OK = score >= 0.75
		if h.OK {
			h.FailsInRow = 0
		} else {
			h.FailsInRow++
		}
		e.State.Health[cat] = h
		fallback := e.State.Fallback[cat]
		e.State.mu.Unlock()

		if h.OK && fallback {
			e.fallbackOff(cat)
		}
		if h.OK || h.FailsInRow < e.Cfg.FailsToSwitch {
			continue
		}
		if cat == "quic" {
			// QUIC не подбирается: браузеры при отказе сами уходят на TCP. Только запись в журнал.
			if h.FailsInRow == e.Cfg.FailsToSwitch {
				e.Log("info", "QUIC YouTube не отвечает (%s), браузеры работают по TCP", h.Detail)
			}
			continue
		}
		if cat == "discord-voice" {
			// голос пока не подбирается автоматически – только сообщаем
			if h.FailsInRow == e.Cfg.FailsToSwitch {
				e.Log("warn", "голос Discord не проходит: %s", h.Detail)
				e.notify("Голос Discord не проходит (%s)", h.Detail)
			}
			continue
		}
		e.Log("warn", "%s: упало (%.2f, %d раз подряд): %s", cat, score, h.FailsInRow, h.Detail)
		if !e.failover(ctx, cat) {
			emergency = append(emergency, cat)
		}
	}
	_ = e.State.Save()
	for _, cat := range emergency {
		if ctx.Err() != nil {
			return
		}
		e.emergencyTune(ctx, cat)
		_ = e.State.Save()
	}
}

// repinEvery - не чаще одной внеочередной проверки адресов.
const repinEvery = 10 * time.Minute

// rewindow внеочередно ищет закрытые адреса YouTube. true - нашлись новые, пробу стоит повторить.
func (e *Env) rewindow(ctx context.Context) bool {
	if time.Since(e.lastWindow) < repinEvery {
		return false
	}
	e.lastWindow = time.Now()
	return e.learnWindow(ctx, true)
}

// repin внеочередно проверяет адреса упавшей категории. true - подмены поменялись, пробу стоит повторить.
func (e *Env) repin(ctx context.Context, cat string) bool {
	if !pins.Has(cat) || time.Since(e.lastRepin) < repinEvery {
		return false
	}
	e.lastRepin = time.Now()
	before := e.State.Snapshot().Pins
	e.RefreshPins(ctx)
	return !maps.Equal(before, e.State.Snapshot().Pins)
}

// emergencyEvery – не чаще одного экстренного подбора на категорию: если сервис режут
// целиком, подбор раз в 2 минуты только грузит роутер. Ночной подбор всё равно попробует.
const emergencyEvery = 3 * time.Hour

// failover пробует следующих из рейтинга. false – ничего не поднялось, нужен экстренный подбор.
func (e *Env) failover(ctx context.Context, cat string) bool {
	e.State.mu.Lock()
	active := e.State.Active[cat]
	if en := e.State.entry(cat, active); en != nil {
		en.ProdFails++
	}
	board := e.State.sorted(cat)
	e.State.mu.Unlock()

	tried := 0
	for _, en := range board {
		if tried >= 5 || ctx.Err() != nil {
			break
		}
		if en.Strategy == active || en.Invalid != "" || en.Score < 0.6 {
			continue
		}
		s, err := strategy.Parse(en.Strategy)
		if err != nil || strategy.Validate(s) != nil {
			continue // например, fake только с tcp_ts при выключенных timestamps
		}
		tried++
		// сначала дешёвая проверка на тестовом пути, только потом в бой
		ev := e.Evaluate(ctx, cat, s, 1)
		e.State.mu.Lock()
		if ev.Invalid == "" {
			en.record(ev.Score, 1)
		}
		e.State.mu.Unlock()
		if ev.Score < 0.85 {
			continue
		}
		if err := e.Apply(ctx, cat, en.Strategy, "сторож"); err == nil {
			e.resetFails(cat)
			return true
		}
	}
	return false
}

// emergencyTune – экстренный подбор упавшей категории и запасной путь на время подбора.
func (e *Env) emergencyTune(ctx context.Context, cat string) {
	e.State.mu.Lock()
	active := e.State.Active[cat]
	last := e.lastEmergency[cat]
	e.State.mu.Unlock()
	if time.Since(last) < emergencyEvery {
		return
	}
	e.State.mu.Lock()
	if e.lastEmergency == nil {
		e.lastEmergency = map[string]time.Time{}
	}
	e.lastEmergency[cat] = time.Now()
	e.State.mu.Unlock()
	e.Log("warn", "%s: из рейтинга ничего не поднялось, экстренный подбор", cat)
	e.notify("%s: обход упал, запасных нет, запускаю экстренный подбор", cat)
	e.fallbackOn(cat)
	rep := e.TuneCategory(ctx, cat, time.Now().Add(e.Cfg.TuneBudget.Duration/3), true)
	e.Log("info", "экстренный подбор: %s", rep)
	e.State.mu.Lock()
	changed := e.State.Active[cat] != active
	e.State.mu.Unlock()
	if changed {
		e.resetFails(cat)
		e.fallbackOff(cat)
	}
}

func (e *Env) resetFails(cat string) {
	e.State.mu.Lock()
	h := e.State.Health[cat]
	h.FailsInRow, h.OK = 0, true
	e.State.Health[cat] = h
	e.State.mu.Unlock()
}

func (e *Env) fallbackOn(cat string) {
	e.State.mu.Lock()
	already := e.State.Fallback[cat]
	e.State.Fallback[cat] = true
	e.State.mu.Unlock()
	if already || e.Cfg.FallbackOnHook == "" {
		return
	}
	if out, err := exec.Command(e.Cfg.FallbackOnHook, cat).CombinedOutput(); err != nil {
		e.Log("error", "запасной путь для %s не включился: %v %s", cat, err, out)
		return
	}
	e.Log("warn", "%s пущен запасным путём (хук)", cat)
}

func (e *Env) fallbackOff(cat string) {
	e.State.mu.Lock()
	was := e.State.Fallback[cat]
	e.State.Fallback[cat] = false
	e.State.mu.Unlock()
	if !was || e.Cfg.FallbackOffHook == "" {
		return
	}
	_ = exec.Command(e.Cfg.FallbackOffHook, cat).Run()
	e.Log("info", "%s снова идёт через обход, запасной путь выключен", cat)
}

// Порты голоса Discord. 19302 лежит в том же диапазоне, но это порт STUN: на нём отвечают чужие сервисы
// звонков (155.212.x.x, Google), а на IP Discovery Discord они молчат, и проба зря бьёт тревогу.
func isVoicePort(p int) bool {
	return p >= 50000 && p <= 50100 || p >= 19294 && p <= 19344 && p != 19302
}

// learnVoice подсматривает в conntrack адреса голосовых серверов Discord,
// к которым ходили устройства в сети. Нужен для пробы голоса.
func (e *Env) learnVoice() {
	f, err := os.Open("/proc/net/nf_conntrack")
	if err != nil {
		return
	}
	defer f.Close()
	found := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, " udp ") {
			continue
		}
		var dst string
		var dport int
		for _, fld := range strings.Fields(line) {
			if strings.HasPrefix(fld, "dst=") && dst == "" {
				dst = fld[4:]
			}
			if strings.HasPrefix(fld, "dport=") && dport == 0 {
				dport, _ = strconv.Atoi(fld[6:])
			}
		}
		ip := net.ParseIP(dst)
		if ip == nil || ip.To4() == nil || ip.IsPrivate() || !isVoicePort(dport) {
			continue
		}
		found[fmt.Sprintf("%s:%d", dst, dport)] = true
	}
	e.State.mu.Lock()
	defer e.State.mu.Unlock()
	now := time.Now()
	idx := map[string]int{}
	for i, v := range e.State.Voice {
		idx[v.Addr] = i
	}
	for a := range found {
		if i, ok := idx[a]; ok {
			e.State.Voice[i].Seen = now
		} else {
			e.State.Voice = append(e.State.Voice, VoiceEP{Addr: a, Seen: now})
		}
	}
	// свежие первыми, держим не больше 8, старше недели выкидываем
	sort.Slice(e.State.Voice, func(i, j int) bool { return e.State.Voice[i].Seen.After(e.State.Voice[j].Seen) })
	var keep []VoiceEP
	for _, v := range e.State.Voice {
		// порт проверяем ещё раз: в состоянии могли остаться адреса от старых версий
		_, port, _ := net.SplitHostPort(v.Addr)
		n, _ := strconv.Atoi(port)
		if isVoicePort(n) && len(keep) < 8 && now.Sub(v.Seen) < 7*24*time.Hour {
			keep = append(keep, v)
		}
	}
	e.State.Voice = keep
}

func (e *Env) voiceEndpoints() []string {
	var out []string
	for _, v := range e.State.Voice {
		out = append(out, v.Addr)
	}
	return out
}
