package probe

import (
	"context"
	"math/rand"
	"strconv"

	"ztune/internal/tgrelay"
)

// tgws ведёт разговор с DC через домен Cloudflare тем же кодом, каким ходит ретранслятор.
// Провайдер после сорванного TLS с запрещённым именем минуту-другую не пускает на этот адрес даже по TCP,
// и плохая стратегия портила бы оценку следующей. Поэтому домен каждый раз случайный, а отказ TCP
// (стратегия на него не влияет) - повод взять другой. Канал заглох - пробуем ещё один домен, вдруг сломан сам домен.
func (p *Prober) tgws(ctx context.Context, dc string, domains []string) Result {
	n, err := strconv.Atoi(dc)
	if err != nil {
		return Result{Stage: "config", Err: "в URL нужен номер DC"}
	}
	if len(domains) == 0 {
		return Result{Skipped: true, Stage: "config", Err: "нет доменов Cloudflare"}
	}
	var last Result
	mute := 0
	for k, i := range rand.Perm(len(domains)) {
		if k >= 5 || mute >= 2 || ctx.Err() != nil {
			break
		}
		open, err := tgrelay.CheckDomain(ctx, p.D, domains[i], n)
		if err == nil {
			return Result{OK: true}
		}
		last = Result{Stage: classify(err), Err: short(err)}
		if open {
			last.Stage = "stall"
			mute++
		} else if !tgrelay.IsTCP(err) {
			break
		}
	}
	return last
}
