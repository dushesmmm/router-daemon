package tgrelay

import (
	"context"
	"sync"
	"time"
)

// Пул заранее открытых WebSocket через Cloudflare.
//
// Открыть новый канал – это TCP + TLS до Cloudflare, апгрейд на WebSocket и
// подключение воркера к Telegram: 1–2 секунды. Telegram открывает новые
// соединения постоянно (под каждую загрузку фото и видео), и каждый раз
// висел «Обновление…». Поэтому для DC, которыми недавно пользовались, держим
// по три готовых канала: клиенту достаётся уже открытый, а замена
// открывается в фоне.

const (
	poolSize   = 3                // готовых каналов на DC (Telegram открывает соединения пачкой)
	poolTTL    = 20 * time.Second // старше – закрываем: воркер или Telegram могут сбросить простаивающий канал
	poolActive = 10 * time.Minute // DC без новых соединений дольше этого пул не держит
)

type pooledWS struct {
	ws *wsConn
	at time.Time
}

type wsPool struct {
	mu      sync.Mutex
	ready   map[int][]pooledWS
	lastUse map[int]time.Time
	filling map[int]bool
}

func newPool() *wsPool {
	return &wsPool{ready: map[int][]pooledWS{}, lastUse: map[int]time.Time{}, filling: map[int]bool{}}
}

// take отдаёт готовый канал для dc (nil – пул пуст) и отмечает, что DC в ходу.
func (p *wsPool) take(dc int) *wsConn {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastUse[dc] = time.Now()
	list := p.ready[dc]
	for len(list) > 0 {
		it := list[len(list)-1]
		list = list[:len(list)-1]
		if time.Since(it.at) < poolTTL {
			p.ready[dc] = list
			return it.ws
		}
		it.ws.c.Close()
	}
	p.ready[dc] = list
	return nil
}

// refill дополняет пул dc до poolSize в фоне (один заполнитель на DC).
func (r *Relay) refill(ctx context.Context, dc int) {
	p := r.pool
	p.mu.Lock()
	if p.filling[dc] {
		p.mu.Unlock()
		return
	}
	p.filling[dc] = true
	p.mu.Unlock()
	go func() {
		defer func() {
			p.mu.Lock()
			p.filling[dc] = false
			p.mu.Unlock()
		}()
		for {
			p.mu.Lock()
			need := len(p.ready[dc]) < poolSize && time.Since(p.lastUse[dc]) < poolActive
			p.mu.Unlock()
			if !need || ctx.Err() != nil {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			ws, _, err := r.openCF(cctx, dc)
			cancel()
			if err != nil {
				return // Cloudflare сейчас не открывается – не долбим, попробуем при следующем соединении
			}
			p.mu.Lock()
			p.ready[dc] = append(p.ready[dc], pooledWS{ws: ws, at: time.Now()})
			p.mu.Unlock()
		}
	}()
}

// janitor закрывает устаревшие каналы и обновляет пул для DC, которые в ходу.
func (r *Relay) janitor(ctx context.Context) {
	t := time.NewTicker(poolTTL / 2)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			r.pool.closeAll()
			return
		case <-t.C:
		}
		p := r.pool
		var active []int
		p.mu.Lock()
		for dc, list := range p.ready {
			kept := list[:0]
			for _, it := range list {
				if time.Since(it.at) < poolTTL {
					kept = append(kept, it)
				} else {
					it.ws.c.Close()
				}
			}
			p.ready[dc] = kept
		}
		for dc, at := range p.lastUse {
			if time.Since(at) < poolActive {
				active = append(active, dc)
			}
		}
		p.mu.Unlock()
		for _, dc := range active {
			r.refill(ctx, dc)
		}
	}
}

func (p *wsPool) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for dc, list := range p.ready {
		for _, it := range list {
			it.ws.c.Close()
		}
		delete(p.ready, dc)
	}
}
