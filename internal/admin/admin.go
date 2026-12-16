// Package admin – веб-админка в локальной сети: статус, рейтинг, ручные действия, свои списки.
package admin

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"ztune/internal/config"
	"ztune/internal/tgrelay"
	"ztune/internal/tune"
)

//go:embed index.html
var indexHTML []byte

// Actions – что админка умеет запускать.
type Actions struct {
	Tune     func(cat string, minutes int) // подбор в фоне: cat="" – ночной по всем категориям
	Check    func()                        // проверка сторожем (в фоне)
	Update   func()                        // обновления (в фоне)
	Apply    func(ctx context.Context, cat, strat string) error
	Rollback func(ctx context.Context, cat string) error
}

// Server – админка.
type Server struct {
	Cfg      config.Config
	Env      *tune.Env
	Relay    *tgrelay.Relay // может быть nil
	Act      Actions
	Version  string
	Started  time.Time
	Busy     *atomic.Bool // идёт фоновая операция
	BusyWhat *atomic.Value
}

// Handler – http.Handler со всеми маршрутами.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/tune", func(w http.ResponseWriter, r *http.Request) {
		cat := r.URL.Query().Get("category")
		min, _ := strconv.Atoi(r.URL.Query().Get("minutes"))
		what := "подбор"
		if cat != "" {
			what += " " + cat
		}
		s.bg(what, func() { s.Act.Tune(cat, min) })(w, r)
	})
	mux.HandleFunc("POST /api/check", s.bg("проверка", func() { s.Act.Check() }))
	mux.HandleFunc("POST /api/update", s.bg("обновление", func() { s.Act.Update() }))
	mux.HandleFunc("POST /api/apply", s.apply)
	mux.HandleFunc("POST /api/rollback", s.rollback)
	mux.HandleFunc("GET /api/list/{name}", s.getList)
	mux.HandleFunc("PUT /api/list/{name}", s.putList)
	return s.guard(mux)
}

// guard пускает только из частных сетей и проверяет токен, если он задан.
func (s *Server) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		if ip == nil || !(ip.IsPrivate() || ip.IsLoopback()) {
			http.Error(w, "только из локальной сети", http.StatusForbidden)
			return
		}
		if tok := s.Cfg.AdminToken; tok != "" {
			got := r.Header.Get("X-Token")
			if got == "" {
				if c, err := r.Cookie("ztune_token"); err == nil {
					got = c.Value
				}
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(tok)) != 1 && r.URL.Path != "/" {
				http.Error(w, "нужен токен", http.StatusUnauthorized)
				return
			}
		}
		// защита от CSRF: изменяющие запросы только с нашей же страницы
		if r.Method != http.MethodGet && r.Header.Get("X-Ztune") != "1" {
			http.Error(w, "нет заголовка X-Ztune", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) bg(what string, f func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.Busy.CompareAndSwap(false, true) {
			http.Error(w, "уже идёт: "+s.BusyWhat.Load().(string), http.StatusConflict)
			return
		}
		s.BusyWhat.Store(what)
		go func() {
			defer s.Busy.Store(false)
			f()
		}()
		writeJSON(w, map[string]string{"started": what})
	}
}

type boardRow struct {
	Strategy string    `json:"strategy"`
	Source   string    `json:"source"`
	Score    float64   `json:"score"`
	Last     float64   `json:"last"`
	Runs     int       `json:"runs"`
	LastRun  time.Time `json:"last_run"`
	Fails    int       `json:"fails"`
	Active   bool      `json:"active"`
	Invalid  string    `json:"invalid,omitempty"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	d := s.Env.State.Snapshot()
	board := map[string][]boardRow{}
	for cat, es := range d.Board {
		rows := make([]boardRow, 0, len(es))
		for _, e := range es {
			rows = append(rows, boardRow{e.Strategy, e.Source, e.Score, e.LastScore, e.Runs, e.LastRun, e.ProdFails, e.Strategy == d.Active[cat], e.Invalid})
		}
		sort.SliceStable(rows, func(i, j int) bool {
			if (rows[i].Invalid == "") != (rows[j].Invalid == "") {
				return rows[i].Invalid == ""
			}
			return rows[i].Score > rows[j].Score
		})
		if len(rows) > 25 {
			rows = rows[:25]
		}
		board[cat] = rows
	}
	ev := d.Events
	if len(ev) > 150 {
		ev = ev[len(ev)-150:]
	}
	out := map[string]any{
		"version": s.Version, "uptime": time.Since(s.Started).Round(time.Second).String(),
		"busy": s.Busy.Load(), "busy_what": s.BusyWhat.Load(),
		"health": d.Health, "active": d.Active, "fallback": d.Fallback, "history": d.History,
		"board": board, "events": ev, "last_tune": d.LastTune, "report": d.Report,
		"voice": d.Voice, "versions": d.Versions, "tune_at": s.Cfg.TuneAt,
	}
	if s.Relay != nil {
		out["telegram"] = s.Relay.Stats()
	}
	writeJSON(w, out)
}

func (s *Server) apply(w http.ResponseWriter, r *http.Request) {
	var req struct{ Category, Strategy string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !s.Busy.CompareAndSwap(false, true) {
		http.Error(w, "сейчас занято: "+s.BusyWhat.Load().(string), http.StatusConflict)
		return
	}
	s.BusyWhat.Store("применение")
	defer s.Busy.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := s.Act.Apply(ctx, req.Category, strings.TrimSpace(req.Strategy)); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, map[string]string{"ok": "применено"})
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) {
	cat := r.URL.Query().Get("category")
	if !s.Busy.CompareAndSwap(false, true) {
		http.Error(w, "сейчас занято: "+s.BusyWhat.Load().(string), http.StatusConflict)
		return
	}
	s.BusyWhat.Store("откат")
	defer s.Busy.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := s.Act.Rollback(ctx, cat); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, map[string]string{"ok": "откатил"})
}

// редактировать можно только пользовательские списки
var userLists = map[string]bool{"youtube-user.txt": true, "discord-user.txt": true, "pinterest-user.txt": true, "general-user.txt": true, "instagram-user.txt": true, "whatsapp-user.txt": true}

func (s *Server) getList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !userLists[name] {
		http.Error(w, "нельзя", http.StatusForbidden)
		return
	}
	b, _ := os.ReadFile(filepath.Join(s.Cfg.ListDir, name))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *Server) putList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !userLists[name] {
		http.Error(w, "нельзя", http.StatusForbidden)
		return
	}
	b := make([]byte, 0, 4096)
	buf := make([]byte, 4096)
	body := http.MaxBytesReader(w, r.Body, 256<<10)
	for {
		n, err := body.Read(buf)
		b = append(b, buf[:n]...)
		if err != nil {
			break
		}
	}
	if err := config.WriteFileAtomic(filepath.Join(s.Cfg.ListDir, name), b, 0o644); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "сохранено; применится после обновления списков"})
}
