package tune

import (
	"context"
	"errors"
	"time"

	"ztune/internal/netx"
	"ztune/internal/strategy"
)

// ErrBusy - тестовая очередь занята подбором.
var ErrBusy = errors.New("сейчас идёт подбор стратегий")

// FindBypass ищет среди активных стратегий ту, с которой try проходит, и возвращает её категорию
// ("" - ни одна). Кандидаты поднимаются на тестовой очереди, боевой обход не трогается.
func (e *Env) FindBypass(ctx context.Context, try func(context.Context, *netx.Dialer) bool) (string, error) {
	if e.Prod == nil || e.StartTest == nil {
		return "", nil
	}
	// сторож держит замок секунды, подбор - часы: ждём только первого
	for i := 0; !e.busy.TryLock(); i++ {
		if i >= 60 {
			return "", ErrBusy
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	defer e.busy.Unlock()
	e.State.mu.Lock()
	active := map[string]string{}
	for c, s := range e.State.Active {
		active[c] = s
	}
	e.State.mu.Unlock()
	seen := map[string]bool{}
	// discord первым: его стратегия обслуживает общий список
	for _, cat := range append([]string{"discord"}, e.Cfg.Categories...) {
		line := active[cat]
		if cat == "telegram" || line == "" || // её список - только домены ретранслятора
			seen[line] || ctx.Err() != nil {
			continue
		}
		seen[line] = true
		s, err := strategy.Parse(line)
		if err != nil {
			continue
		}
		t, err := e.StartTest(s)
		if err != nil {
			continue
		}
		ok := t.Alive() && try(ctx, e.Test.D)
		t.Stop()
		if ok {
			return cat, nil
		}
	}
	return "", ctx.Err()
}
