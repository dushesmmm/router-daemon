// Package strategy описывает стратегию обхода DPI для nfqws2/winws2
// (формат --payload / --lua-desync из zapret2) и умеет её разбирать и собирать обратно.
package strategy

import (
	"fmt"
	"strings"
)

// Param – один параметр действия: key=val или флаг без значения (Val == "").
type Param struct {
	Key string `json:"k"`
	Val string `json:"v,omitempty"`
}

// Action – один вызов --lua-desync=func:k=v:flag.
type Action struct {
	Func   string  `json:"f"`
	Params []Param `json:"p,omitempty"`
}

// Step – группа действий под одним --payload (или без него).
// Opts – прочие опции профиля, которые идут перед действиями (например --out-range=-n3).
type Step struct {
	Payload string   `json:"payload,omitempty"`
	Opts    []string `json:"opts,omitempty"`
	Actions []Action `json:"actions"`
}

// Strategy – набор шагов. Фильтры профиля (порты, хостлисты) сюда не входят:
// их подставляет тот, кто собирает профиль.
type Strategy struct {
	Steps []Step `json:"steps"`
}

// Get возвращает значение параметра и признак наличия.
func (a *Action) Get(key string) (string, bool) {
	for _, p := range a.Params {
		if p.Key == key {
			return p.Val, true
		}
	}
	return "", false
}

// Has сообщает, есть ли параметр (флаг или key=val).
func (a *Action) Has(key string) bool {
	_, ok := a.Get(key)
	return ok
}

// Set ставит значение параметра, сохраняя порядок, если параметр уже был.
func (a *Action) Set(key, val string) {
	for i := range a.Params {
		if a.Params[i].Key == key {
			a.Params[i].Val = val
			return
		}
	}
	a.Params = append(a.Params, Param{Key: key, Val: val})
}

// Del удаляет параметр.
func (a *Action) Del(key string) {
	out := a.Params[:0]
	for _, p := range a.Params {
		if p.Key != key {
			out = append(out, p)
		}
	}
	a.Params = out
}

// String собирает действие в вид func:k=v:flag.
func (a Action) String() string {
	var b strings.Builder
	b.WriteString(a.Func)
	for _, p := range a.Params {
		b.WriteByte(':')
		b.WriteString(p.Key)
		if p.Val != "" {
			b.WriteByte('=')
			b.WriteString(p.Val)
		}
	}
	return b.String()
}

// Args собирает стратегию в список аргументов командной строки.
func (s Strategy) Args() []string {
	var out []string
	for _, st := range s.Steps {
		if st.Payload != "" {
			out = append(out, "--payload="+st.Payload)
		}
		out = append(out, st.Opts...)
		for _, a := range st.Actions {
			out = append(out, "--lua-desync="+a.String())
		}
	}
	return out
}

// String – каноническая запись стратегии одной строкой. Используется и как ключ в рейтинге.
func (s Strategy) String() string {
	return strings.Join(s.Args(), " ")
}

// Clone делает глубокую копию.
func (s Strategy) Clone() Strategy {
	c := Strategy{Steps: make([]Step, len(s.Steps))}
	for i, st := range s.Steps {
		ns := Step{Payload: st.Payload, Opts: append([]string(nil), st.Opts...)}
		ns.Actions = make([]Action, len(st.Actions))
		for j, a := range st.Actions {
			ns.Actions[j] = Action{Func: a.Func, Params: append([]Param(nil), a.Params...)}
		}
		c.Steps[i] = ns
	}
	return c
}

// Blobs возвращает имена блобов, на которые ссылается стратегия (blob=, seqovl_pattern=, pattern=).
func (s Strategy) Blobs() []string {
	seen := map[string]bool{}
	var out []string
	for _, st := range s.Steps {
		for _, a := range st.Actions {
			for _, k := range []string{"blob", "seqovl_pattern", "pattern"} {
				if v, ok := a.Get(k); ok && v != "" && !strings.HasPrefix(v, "0x") && !seen[v] {
					seen[v] = true
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// Parse разбирает строку вида
// "--payload=tls_client_hello --lua-desync=fake:blob=x:repeats=6 --lua-desync=multisplit:pos=1".
// Опции до первого --payload попадают в шаг без payload.
func Parse(line string) (Strategy, error) {
	var s Strategy
	cur := -1
	// опции, встреченные до --payload, относятся к следующему шагу
	var pending []string
	newStep := func(payload string) {
		s.Steps = append(s.Steps, Step{Payload: payload, Opts: pending})
		pending = nil
		cur = len(s.Steps) - 1
	}
	fields := strings.Fields(line)
	for i := 0; i < len(fields); i++ {
		f := strings.Trim(fields[i], `"'^`)
		if f == "" {
			continue
		}
		switch {
		case f == "--payload" && i+1 < len(fields):
			i++
			newStep(fields[i])
		case strings.HasPrefix(f, "--payload="):
			newStep(strings.TrimPrefix(f, "--payload="))
		case strings.HasPrefix(f, "--lua-desync="):
			a, err := parseAction(strings.TrimPrefix(f, "--lua-desync="))
			if err != nil {
				return s, err
			}
			if cur < 0 {
				newStep("")
			}
			s.Steps[cur].Actions = append(s.Steps[cur].Actions, a)
		case strings.HasPrefix(f, "--"):
			// опция до первого действия шага (или до первого шага) ждёт свой шаг
			if cur < 0 || len(s.Steps[cur].Actions) > 0 {
				pending = append(pending, f)
			} else {
				s.Steps[cur].Opts = append(s.Steps[cur].Opts, f)
			}
		default:
			return s, fmt.Errorf("непонятный аргумент %q", f)
		}
	}
	if len(pending) > 0 {
		return s, fmt.Errorf("опции %v без --lua-desync после них", pending)
	}
	if len(s.Steps) == 0 {
		return s, fmt.Errorf("пустая стратегия")
	}
	for _, st := range s.Steps {
		if len(st.Actions) == 0 {
			return s, fmt.Errorf("шаг payload=%q без --lua-desync", st.Payload)
		}
	}
	return s, nil
}

// MustParse – Parse для встроенных стратегий; паникует при ошибке.
func MustParse(line string) Strategy {
	s, err := Parse(line)
	if err != nil {
		panic(fmt.Sprintf("strategy %q: %v", line, err))
	}
	return s
}

func parseAction(spec string) (Action, error) {
	parts := strings.Split(spec, ":")
	if parts[0] == "" {
		return Action{}, fmt.Errorf("пустое имя функции в %q", spec)
	}
	a := Action{Func: parts[0]}
	for _, p := range parts[1:] {
		if p == "" {
			continue
		}
		k, v, _ := strings.Cut(p, "=")
		a.Params = append(a.Params, Param{Key: k, Val: v})
	}
	return a, nil
}
