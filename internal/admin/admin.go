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
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"ztune/internal/config"
	"ztune/internal/flowseal"
	"ztune/internal/sitefix"
	"ztune/internal/sysinfo"
	"ztune/internal/tgrelay"
	"ztune/internal/tune"
	"ztune/internal/vpnsites"
)

//go:embed index.html
var indexHTML []byte

// Actions – что админка умеет запускать.
type Actions struct {
	Tune     func(cat string, minutes int) // подбор в фоне: cat="" – ночной по всем категориям
	Check    func()                        // проверка сторожем (в фоне)
	Update   func()                        // обновления (в фоне)
	Upgrade  func()                        // поставить новую версию ztune (при успехе процесс перезапускается)
	Apply    func(ctx context.Context, cat, strat string) error
	Rollback func(ctx context.Context, cat string) error
	CheckVPN func(ctx context.Context) tune.VPNHealth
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
	CfgPath  string // куда сохранять настройки из админки
	Restart  func() // перезапуск демона после смены настроек (procd поднимет заново)

	Sites *vpnsites.Store // свои сайты: через VPN и на обходе
	Fixer *sitefix.Fixer  // «сайт не открывается»

	sys sysinfo.Sampler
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
	mux.HandleFunc("POST /api/upgrade", s.bg("обновление ztune", func() { s.Act.Upgrade() }))
	mux.HandleFunc("POST /api/apply", s.apply)
	mux.HandleFunc("POST /api/rollback", s.rollback)
	mux.HandleFunc("POST /api/vpn-check", s.vpnCheck)
	mux.HandleFunc("GET /api/vpn-sites", s.getSites)
	mux.HandleFunc("POST /api/vpn-sites", s.addSite)
	mux.HandleFunc("POST /api/site-fix", s.fixSite)
	mux.HandleFunc("DELETE /api/vpn-sites/{domain}", s.delSite)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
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
		"vpn": d.VPN, "system": s.sys.Read(), "upgrade": d.Upgrade, "categories": s.Cfg.Categories,
		"no_tcp_timestamps": s.Cfg.NoTCPTimestamps, "watch_every": s.Cfg.WatchEvery.String(),
	}
	fs := flowseal.Load(s.Cfg.StateDir)
	n := 0
	for _, ss := range fs.Seeds {
		n += len(ss)
	}
	out["flowseal"] = map[string]any{"count": n, "updated": fs.Updated}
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
var userLists = map[string]bool{"youtube-user.txt": true, "discord-user.txt": true, "pinterest-user.txt": true, "general-user.txt": true, "instagram-user.txt": true, "whatsapp-user.txt": true, "steam-user.txt": true}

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

func (s *Server) vpnCheck(w http.ResponseWriter, r *http.Request) {
	if s.Act.CheckVPN == nil {
		http.Error(w, "нет", http.StatusNotImplemented)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	h := s.Act.CheckVPN(ctx)
	_ = s.Env.State.Save()
	writeJSON(w, h)
}

// sitesReady - есть ли VPN, через который пускать свои сайты.
func (s *Server) sitesReady() bool { return s.Sites != nil && s.Env.VPNConfigured() }

func (s *Server) getSites(w http.ResponseWriter, r *http.Request) {
	l, err := s.Sites.List()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	vpn, lan := vpnsites.SSIDs()
	writeJSON(w, map[string]any{"vpn": s.sitesReady(), "sites": l, "bypass": s.Sites.Bypass(), "vpn_wifi": vpn, "lan_wifi": lan})
}

// addSite добавляет сайт из ссылки (или меняет ему сеть) и сразу пробует открыть его через VPN.
func (s *Server) addSite(w http.ResponseWriter, r *http.Request) {
	if !s.sitesReady() {
		http.Error(w, "VPN не настроен", http.StatusConflict)
		return
	}
	var in struct{ Link, Scope string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	d, err := vpnsites.Domain(in.Link)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// не r.Context(): закрытая вкладка не должна оборвать настройку на середине
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.Sites.Set(ctx, d, in.Scope); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.Env.Log("info", "через VPN добавлен сайт %s (%s)", d, in.Scope)
	out := map[string]any{"domain": d}
	if code, err := vpnsites.Probe(ctx, s.Cfg.VPNCheckProxy, d); err != nil {
		out["error"] = err.Error()
	} else {
		out["code"] = code
	}
	writeJSON(w, out)
}

// fixSite - «сайт не открывается»: проверить, найти путь, включить, показать недоступных соседей.
func (s *Server) fixSite(w http.ResponseWriter, r *http.Request) {
	var in struct{ Link, Scope string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	rep, err := s.Fixer.Fix(ctx, in.Link, in.Scope)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"report": rep, "text": rep.Text(), "share": rep.ShareURL()})
}

func (s *Server) delSite(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	d := r.PathValue("domain")
	if s.sitesReady() {
		if err := s.Sites.Remove(ctx, d); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
	}
	if err := s.Sites.RemoveBypass(d); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.Env.Log("info", "сайт %s убран из списка", d)
	writeJSON(w, map[string]string{"ok": "убрал " + d})
}

// settings – что можно менять из админки. Токены наружу не отдаются, только признак «задан».
type settings struct {
	TuneAt          string `json:"tune_at"`
	TuneBudget      string `json:"tune_budget"`
	Candidates      int    `json:"candidates"`
	TGRelay         bool   `json:"tg_relay"`
	NoTCPTimestamps bool   `json:"no_tcp_timestamps"`
	NotifyChat      string `json:"notify_chat"`
	NotifyToken     string `json:"notify_token,omitempty"` // при сохранении: "" – не менять, "-" – стереть
	AdminToken      string `json:"admin_token,omitempty"`
	HasNotifyToken  bool   `json:"has_notify_token"`
	HasAdminToken   bool   `json:"has_admin_token"`
	// Categories - что обходить; YouTube и Discord включены всегда
	Categories []string `json:"categories"`
}

// optionalCats - сервисы, которые можно выключить (порядок как в админке).
var optionalCats = []string{"pinterest", "instagram", "whatsapp", "steam"}

func (s *Server) loadCfg() (config.Config, error) {
	if s.CfgPath == "" {
		return s.Cfg, nil
	}
	return config.Load(s.CfgPath)
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	c, err := s.loadCfg()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, settings{TuneAt: c.TuneAt, TuneBudget: c.TuneBudget.String(), Candidates: c.Candidates,
		TGRelay: c.TGRelay, NoTCPTimestamps: c.NoTCPTimestamps, NotifyChat: c.NotifyChat,
		HasNotifyToken: c.NotifyToken != "", HasAdminToken: c.AdminToken != "", Categories: c.Categories})
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	if s.CfgPath == "" || s.Restart == nil {
		http.Error(w, "настройки из админки здесь не сохраняются", http.StatusNotImplemented)
		return
	}
	var in settings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c, err := s.loadCfg()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := time.Parse("15:04", in.TuneAt); err != nil {
		http.Error(w, "время подбора – ЧЧ:ММ, например 04:00", http.StatusBadRequest)
		return
	}
	b, err := time.ParseDuration(in.TuneBudget)
	if err != nil || b < 5*time.Minute || b > 6*time.Hour {
		http.Error(w, "длительность подбора – от 5m до 6h, например 75m", http.StatusBadRequest)
		return
	}
	if in.Candidates < 4 || in.Candidates > 200 {
		http.Error(w, "кандидатов за ночь – от 4 до 200", http.StatusBadRequest)
		return
	}
	c.TuneAt, c.TuneBudget, c.Candidates = in.TuneAt, config.Duration{Duration: b}, in.Candidates
	if in.Categories != nil {
		cats := []string{"youtube", "discord"}
		for _, cat := range optionalCats {
			if slices.Contains(in.Categories, cat) {
				cats = append(cats, cat)
			}
		}
		c.Categories = cats
	}
	c.TGRelay, c.NoTCPTimestamps, c.NotifyChat = in.TGRelay, in.NoTCPTimestamps, strings.TrimSpace(in.NotifyChat)
	for _, f := range []struct {
		in  string
		dst *string
	}{{in.NotifyToken, &c.NotifyToken}, {in.AdminToken, &c.AdminToken}} {
		switch v := strings.TrimSpace(f.in); v {
		case "":
		case "-":
			*f.dst = ""
		default:
			*f.dst = v
		}
	}
	if err := config.Save(s.CfgPath, c); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "сохранено, ztune перезапускается"})
	go func() {
		time.Sleep(time.Second)
		s.Restart()
	}()
}
