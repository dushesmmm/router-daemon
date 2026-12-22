package strategy

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
)

// Роли функций zapret-antidpi.lua.
var (
	fakeFuncs  = []string{"fake"}
	splitFuncs = []string{"multisplit", "multidisorder", "fakedsplit", "fakeddisorder", "hostfakesplit"}
	// функции, которые шлют фейки и поэтому обязаны иметь «обманку» (fooling),
	// иначе сервер примет фейк как настоящие данные и соединение сломается.
	needFooling = map[string]bool{"fake": true, "fakedsplit": true, "fakeddisorder": true, "hostfakesplit": true}
	// функции, которые понимают seqovl.
	seqovlFuncs = map[string]bool{"multisplit": true, "multidisorder": true, "fakedsplit": true, "fakeddisorder": true}
	// функции, у которых pos – список маркеров; у остальных – один маркер.
	multiPos = map[string]bool{"multisplit": true, "multidisorder": true}
)

// TLSBlobs – блобы с TLS ClientHello: встроенный в zapret2 и из набора Flowseal.
// Размеры нужны, чтобы подбирать seqovl под паттерн.
var TLSBlobs = map[string]int{
	"fake_default_tls": 0,
	"tls_google":       681,
	"tls_google2":      717,
	"tls_google3":      600,
	"tls_4pda":         284,
	"tls_5ka":          654,
	"tls_sferum":       661,
	"tls_onetrust":     664,
	"tls_sochi_park":   244,
}

// OtherFakeBlobs – не-TLS блобы, которые Flowseal тоже шлёт фейком перед ClientHello.
var OtherFakeBlobs = []string{"stun2", "0x00000000"}

var (
	singlePos = []string{"1", "2", "3", "sld", "sld+1", "midsld", "midsld+1", "host", "host+1", "endhost-1", "sniext", "sniext+1"}
	multiPosV = []string{"1", "2", "1,midsld", "2,midsld", "1,sld+1", "1,sld+1,midsld+1", "sniext+1,midsld", "1,host+1,midsld", "host,midsld,endhost-1", "2,sld,endsld"}
	tlsMods   = []string{"", "rnd", "rnd,dupsid", "rnd,dupsid,sni=www.google.com", "rnd,rndsni", "rnd,dupsid,sni=ya.ru", "rnd,dupsid,padencap"}
)

// foolingKeys – параметры-обманки, по одному из которых должно быть у фейков.
var foolingKeys = []string{"tcp_ts", "tcp_md5", "badsum", "ip_ttl", "ip_autottl", "tcp_seq", "tcp_ack"}

// NoTimestamps: подбираем для клиентов без TCP timestamps (Windows по умолчанию их не шлёт).
// tcp_ts меняет timestamp, только если опция уже есть в пакете (manual zapret2), поэтому
// у таких клиентов фейк с одной tcp_ts уходит без обманки и сервер принимает его как данные.
// Тогда tcp_ts не считается обманкой и генератор её не выбирает.
var NoTimestamps bool

func pick[T any](r *rand.Rand, xs []T) T { return xs[r.Intn(len(xs))] }

func randFooling(r *rand.Rand, a *Action) {
	for _, k := range foolingKeys {
		a.Del(k)
	}
	k := r.Intn(8)
	if NoTimestamps && k <= 1 {
		k = 2 + r.Intn(6)
	}
	switch k {
	case 0, 1:
		a.Set("tcp_ts", pick(r, []string{"-600000", "-1000", "-100000", "-1000000"}))
	case 2:
		a.Set("tcp_md5", "")
	case 3:
		a.Set("badsum", "")
	case 4:
		a.Set("ip_ttl", strconv.Itoa(2+r.Intn(8)))
	case 5:
		a.Set("ip_autottl", pick(r, []string{"-1,3-20", "-2,3-20", "-3,3-20"}))
	case 6:
		a.Set("tcp_seq", pick(r, []string{"-10000", "10000", "-66000"}))
	case 7: // подтверждение из прошлого: сервер такой пакет выбрасывает
		a.Set("tcp_ack", "-66000")
		a.Set("tcp_ts_up", "")
	}
	// иногда вторая обманка поверх первой
	if r.Intn(5) == 0 && !a.Has("tcp_md5") {
		a.Set("tcp_md5", "")
	}
}

func hasFooling(a *Action) bool {
	for _, k := range foolingKeys {
		if k == "tcp_ts" && NoTimestamps {
			continue
		}
		if a.Has(k) {
			return true
		}
	}
	return false
}

func tlsBlobNames() []string {
	names := make([]string, 0, len(TLSBlobs))
	for k := range TLSBlobs {
		names = append(names, k)
	}
	// детерминированный порядок, чтобы генерация от одного seed повторялась
	sortStrings(names)
	return names
}

func sortStrings(xs []string) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

// RandomFake – случайное действие fake.
func RandomFake(r *rand.Rand) Action {
	a := Action{Func: "fake"}
	if r.Intn(5) == 0 {
		a.Set("blob", pick(r, OtherFakeBlobs))
	} else {
		b := pick(r, tlsBlobNames())
		a.Set("blob", b)
		if m := pick(r, tlsMods); m != "" {
			a.Set("tls_mod", m)
		}
	}
	randFooling(r, &a)
	if r.Intn(3) == 0 {
		a.Set("ip_id", "zero")
	}
	a.Set("repeats", strconv.Itoa(pick(r, []int{1, 2, 3, 4, 5, 6, 8, 10, 12})))
	return a
}

// RandomSplit – случайное действие-разрезалка.
func RandomSplit(r *rand.Rand) Action {
	f := pick(r, splitFuncs)
	a := Action{Func: f}
	switch {
	case multiPos[f]:
		a.Set("pos", pick(r, multiPosV))
	case f == "hostfakesplit":
		if r.Intn(2) == 0 {
			a.Set("midhost", "midsld")
		}
	default:
		a.Set("pos", pick(r, singlePos))
	}
	if seqovlFuncs[f] && r.Intn(2) == 0 {
		setRandomSeqovl(r, &a)
	}
	if needFooling[f] {
		randFooling(r, &a)
		if r.Intn(3) == 0 {
			a.Set("repeats", strconv.Itoa(1+r.Intn(6)))
		}
		if (f == "fakedsplit" || f == "fakeddisorder") && r.Intn(3) == 0 {
			a.Set(pick(r, []string{"nofake1", "nofake2", "nofake3", "nofake4"}), "")
		}
	}
	if r.Intn(4) == 0 {
		a.Set("ip_id", "zero")
	}
	return a
}

func setRandomSeqovl(r *rand.Rand, a *Action) {
	if a.Func == "multidisorder" {
		// у multidisorder seqovl должен быть меньше первого сегмента, берём маленькие значения
		a.Set("seqovl", strconv.Itoa(1+r.Intn(5)))
		a.Del("seqovl_pattern")
		return
	}
	pats := []string{"tls_google", "tls_google2", "tls_4pda", "tls_sferum", "tls_5ka"}
	p := pick(r, pats)
	n := TLSBlobs[p]
	switch r.Intn(3) {
	case 0:
		a.Set("seqovl", strconv.Itoa(n))
	case 1:
		a.Set("seqovl", strconv.Itoa(2*n))
	default:
		a.Set("seqovl", strconv.Itoa(100+r.Intn(700)))
	}
	a.Set("seqovl_pattern", p)
}

// Random – случайная TLS-стратегия: 0–2 фейка и разрезалка (или только фейки).
func Random(r *rand.Rand) Strategy {
	var acts []Action
	nf := pick(r, []int{0, 1, 1, 2})
	for i := 0; i < nf; i++ {
		acts = append(acts, RandomFake(r))
	}
	if nf == 0 || r.Intn(6) != 0 {
		acts = append(acts, RandomSplit(r))
	}
	return Strategy{Steps: []Step{{Payload: "tls_client_hello", Actions: acts}}}
}

// Mutate возвращает изменённую копию стратегии. Меняется только последний шаг с tls_client_hello,
// остальные шаги (http_req и т.п.) переносятся как есть.
func Mutate(r *rand.Rand, s Strategy) Strategy {
	c := s.Clone()
	st := tlsStep(&c)
	if st == nil {
		return Random(r)
	}
	n := 1 + r.Intn(2) // одна-две мутации за раз
	for i := 0; i < n; i++ {
		mutateOnce(r, st)
	}
	return c
}

func tlsStep(s *Strategy) *Step {
	for i := len(s.Steps) - 1; i >= 0; i-- {
		if s.Steps[i].Payload == "tls_client_hello" || s.Steps[i].Payload == "" || strings.Contains(s.Steps[i].Payload, "tls_client_hello") {
			return &s.Steps[i]
		}
	}
	return nil
}

func mutateOnce(r *rand.Rand, st *Step) {
	if len(st.Actions) == 0 {
		st.Actions = append(st.Actions, RandomSplit(r))
		return
	}
	i := r.Intn(len(st.Actions))
	a := &st.Actions[i]
	switch r.Intn(9) {
	case 0, 1, 2: // подкрутить числовой параметр
		tweakNumber(r, a)
	case 3: // сменить обманку
		if needFooling[a.Func] {
			randFooling(r, a)
		} else {
			tweakNumber(r, a)
		}
	case 4: // заменить действие на другое той же роли
		if a.Func == "fake" {
			st.Actions[i] = RandomFake(r)
		} else {
			st.Actions[i] = RandomSplit(r)
		}
	case 5: // добавить фейк в начало
		if len(st.Actions) < 4 {
			st.Actions = append([]Action{RandomFake(r)}, st.Actions...)
		}
	case 6: // удалить действие
		if len(st.Actions) > 1 {
			st.Actions = append(st.Actions[:i], st.Actions[i+1:]...)
		}
	case 7: // сменить блоб / tls_mod
		if a.Func == "fake" {
			if r.Intn(2) == 0 {
				a.Set("blob", pick(r, tlsBlobNames()))
			} else if m := pick(r, tlsMods); m != "" {
				a.Set("tls_mod", m)
			} else {
				a.Del("tls_mod")
			}
		} else if seqovlFuncs[a.Func] {
			setRandomSeqovl(r, a)
		}
	case 8: // сменить позиции разреза
		switch {
		case multiPos[a.Func]:
			a.Set("pos", pick(r, multiPosV))
		case a.Func != "fake" && a.Func != "hostfakesplit":
			a.Set("pos", pick(r, singlePos))
		default:
			tweakNumber(r, a)
		}
	}
}

func tweakNumber(r *rand.Rand, a *Action) {
	type knob struct {
		key      string
		min, max int
	}
	var knobs []knob
	for _, p := range a.Params {
		switch p.Key {
		case "repeats":
			knobs = append(knobs, knob{"repeats", 1, 12})
		case "seqovl":
			if a.Func == "multidisorder" {
				knobs = append(knobs, knob{"seqovl", 1, 5})
			} else {
				knobs = append(knobs, knob{"seqovl", 1, 1500})
			}
		case "ip_ttl":
			knobs = append(knobs, knob{"ip_ttl", 1, 12})
		case "tcp_ts":
			knobs = append(knobs, knob{"tcp_ts", -2000000, -100})
		}
	}
	if len(knobs) == 0 {
		if a.Func == "fake" {
			a.Set("repeats", strconv.Itoa(1+r.Intn(12)))
		} else if seqovlFuncs[a.Func] {
			setRandomSeqovl(r, a)
		}
		return
	}
	k := pick(r, knobs)
	cur, err := strconv.Atoi(func() string { v, _ := a.Get(k.key); return v }())
	if err != nil {
		cur = (k.min + k.max) / 2
	}
	// шаг ±10–50% или ±1 для маленьких
	delta := cur / (2 + r.Intn(9))
	if delta < 0 {
		delta = -delta
	}
	if delta < 1 {
		delta = 1
	}
	if r.Intn(2) == 0 {
		cur += delta
	} else {
		cur -= delta
	}
	if cur < k.min {
		cur = k.min
	}
	if cur > k.max {
		cur = k.max
	}
	a.Set(k.key, strconv.Itoa(cur))
}

// Crossover берёт фейки из a и разрезалку из b (или наоборот).
func Crossover(r *rand.Rand, a, b Strategy) Strategy {
	if r.Intn(2) == 0 {
		a, b = b, a
	}
	ca, cb := a.Clone(), b.Clone()
	sa, sb := tlsStep(&ca), tlsStep(&cb)
	if sa == nil || sb == nil {
		return Mutate(r, a)
	}
	var acts []Action
	for _, x := range sa.Actions {
		if x.Func == "fake" {
			acts = append(acts, x)
		}
	}
	gotSplit := false
	for _, x := range sb.Actions {
		if x.Func != "fake" {
			acts = append(acts, x)
			gotSplit = true
		}
	}
	if !gotSplit && len(acts) == 0 {
		return Mutate(r, a)
	}
	sa.Actions = acts
	return ca
}

// Validate проверяет то, что точно сломает соединение или не запустится.
func Validate(s Strategy) error {
	if len(s.Steps) == 0 {
		return fmt.Errorf("нет шагов")
	}
	total := 0
	for _, st := range s.Steps {
		if len(st.Actions) == 0 {
			return fmt.Errorf("шаг без действий")
		}
		for _, a := range st.Actions {
			total++
			if a.Func == "" {
				return fmt.Errorf("пустая функция")
			}
			if needFooling[a.Func] && !hasFooling(&a) && !a.Has("seqovl") {
				// у fakedsplit/fakeddisorder seqovl не спасает фейки, но Flowseal так делает
				// с fakedsplit без обманки только при nofake*; проверяем строго только fake.
				if a.Func == "fake" {
					return fmt.Errorf("fake без обманки (tcp_ts/tcp_md5/badsum/ip_ttl...)")
				}
			}
			if v, ok := a.Get("repeats"); ok {
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 || n > 20 {
					return fmt.Errorf("repeats=%q вне 1..20", v)
				}
			}
			if v, ok := a.Get("seqovl"); ok {
				if _, err := strconv.Atoi(v); err != nil && !strings.ContainsAny(v, "abcdefghijklmnopqrstuvwxyz") {
					return fmt.Errorf("seqovl=%q", v)
				}
			}
		}
	}
	if total > 6 {
		return fmt.Errorf("слишком много действий (%d)", total)
	}
	return nil
}
