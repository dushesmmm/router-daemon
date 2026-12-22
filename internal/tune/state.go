package tune

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ztune/internal/config"
)

// Entry – стратегия в рейтинге категории.
type Entry struct {
	Strategy  string    `json:"strategy"`
	Source    string    `json:"source"` // seed:<имя> | mutate | cross | random | manual
	Score     float64   `json:"score"`  // сглаженная оценка 0..1
	LastScore float64   `json:"last_score"`
	Runs      int       `json:"runs"`
	Born      time.Time `json:"born"`
	LastRun   time.Time `json:"last_run"`
	LastGood  time.Time `json:"last_good,omitempty"`
	ProdFails int       `json:"prod_fails,omitempty"` // сколько раз падала в бою
	Invalid   string    `json:"invalid,omitempty"`    // почему не запускается
}

// Event – запись журнала.
type Event struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"` // info | warn | error
	Msg   string    `json:"msg"`
}

// VoiceEP – адрес голосового сервера Discord, подсмотренный в conntrack.
type VoiceEP struct {
	Addr string    `json:"addr"`
	Seen time.Time `json:"seen"`
}

// State – всё, что ztune помнит между запусками (данные + замок).
type State struct {
	mu   sync.Mutex
	path string
	Data
}

// Data – сохраняемая часть состояния.
type Data struct {
	Active   map[string]string    `json:"active"`   // категория → стратегия
	History  map[string][]string  `json:"history"`  // прежние активные, свежие первыми
	Board    map[string][]*Entry  `json:"board"`    // рейтинг
	Fallback map[string]bool      `json:"fallback"` // категория сейчас идёт через запасной путь
	Health   map[string]Health    `json:"health"`   // последняя проверка сторожа
	Voice    []VoiceEP            `json:"voice"`
	LastTune time.Time            `json:"last_tune"`
	Report   string               `json:"report"` // итог последнего подбора
	Events   []Event              `json:"events"`
	Versions map[string]string    `json:"versions"`         // zapret2, blobs, lists, ztune
	Pins     map[string]string    `json:"pins"`             // домен → рабочий IP (свой адрес режется по IP)
	Window   map[string]time.Time `json:"window,omitempty"` // группы адресов Google, закрытые целиком → когда нашли
	VPN      VPNHealth            `json:"vpn"`              // сторож VPN-подсети
	Upgrade  UpgradeInfo          `json:"upgrade"`          // новая версия router-daemon, если вышла
}

// UpgradeInfo – последний релиз router-daemon на GitHub.
type UpgradeInfo struct {
	Available bool      `json:"available"` // новее запущенной
	Latest    string    `json:"latest"`
	Notes     string    `json:"notes,omitempty"`
	URL       string    `json:"url,omitempty"`
	Checked   time.Time `json:"checked"`
	Notified  string    `json:"notified,omitempty"` // о какой версии уже написали в бота
}

// Health – состояние категории по последней проверке.
type Health struct {
	OK         bool      `json:"ok"`
	Score      float64   `json:"score"`
	Checked    time.Time `json:"checked"`
	FailsInRow int       `json:"fails_in_row"`
	Detail     string    `json:"detail,omitempty"`
}

// LoadState читает state.json (или создаёт пустое состояние).
func LoadState(c config.Config) (*State, error) {
	s := &State{path: filepath.Join(c.StateDir, "state.json")}
	b, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(b, &s.Data); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if s.Active == nil {
		s.Active = map[string]string{}
	}
	if s.History == nil {
		s.History = map[string][]string{}
	}
	if s.Board == nil {
		s.Board = map[string][]*Entry{}
	}
	if s.Fallback == nil {
		s.Fallback = map[string]bool{}
	}
	if s.Health == nil {
		s.Health = map[string]Health{}
	}
	if s.Versions == nil {
		s.Versions = map[string]string{}
	}
	if s.Pins == nil {
		s.Pins = map[string]string{}
	}
	return s, nil
}

// Lock/Unlock – для правок снаружи пакета (админка).
func (s *State) Lock()   { s.mu.Lock() }
func (s *State) Unlock() { s.mu.Unlock() }

// Save пишет состояние атомарно.
func (s *State) Save() error {
	s.mu.Lock()
	b, err := json.MarshalIndent(&s.Data, "", " ")
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(s.path, b, 0o600)
}

// Snapshot – копия для чтения (админка, статус).
func (s *State) Snapshot() Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(&s.Data)
	var out Data
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *State) addEvent(level, msg string) {
	s.Events = append(s.Events, Event{Time: time.Now(), Level: level, Msg: msg})
	if len(s.Events) > 300 {
		s.Events = s.Events[len(s.Events)-300:]
	}
}

// entry находит стратегию в рейтинге.
func (s *State) entry(cat, strat string) *Entry {
	for _, e := range s.Board[cat] {
		if e.Strategy == strat {
			return e
		}
	}
	return nil
}

// upsert добавляет или возвращает запись.
func (s *State) upsert(cat, strat, source string) *Entry {
	if e := s.entry(cat, strat); e != nil {
		return e
	}
	e := &Entry{Strategy: strat, Source: source, Born: time.Now()}
	s.Board[cat] = append(s.Board[cat], e)
	return e
}

// record учитывает новый прогон в сглаженной оценке.
func (e *Entry) record(score float64, rounds int) {
	e.LastScore = score
	e.LastRun = time.Now()
	if e.Runs == 0 {
		e.Score = score
	} else {
		// свежие прогоны весят больше: DPI меняется, вчерашняя оценка стареет
		alpha := 0.5
		e.Score = alpha*score + (1-alpha)*e.Score
	}
	e.Runs += rounds
	if score >= 0.9 {
		e.LastGood = time.Now()
	}
}

// sorted – рейтинг по убыванию оценки (невалидные в конце).
func (s *State) sorted(cat string) []*Entry {
	out := append([]*Entry(nil), s.Board[cat]...)
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Invalid == "") != (out[j].Invalid == "") {
			return out[i].Invalid == ""
		}
		// оценки в пределах 0.02 считаем равными: тогда выше та, что чаще проверена
		// и реже падала в бою, а потом более простая (меньше действий – меньше ломается)
		a, b := out[i], out[j]
		if d := a.Score - b.Score; d > 0.02 || d < -0.02 {
			return d > 0
		}
		if a.ProdFails != b.ProdFails {
			return a.ProdFails < b.ProdFails
		}
		if ra, rb := min(a.Runs, 12), min(b.Runs, 12); ra != rb {
			return ra > rb
		}
		if ca, cb := complexity(a.Strategy), complexity(b.Strategy); ca != cb {
			return ca < cb
		}
		return a.Score > b.Score
	})
	return out
}

// complexity – грубая сложность стратегии: действия весят больше параметров.
func complexity(line string) int {
	return strings.Count(line, "--lua-desync=")*10 + strings.Count(line, ":")
}

// prune оставляет лучших, но не выкидывает активную.
func (s *State) prune(cat string, keep int) {
	all := s.sorted(cat)
	var out []*Entry
	for _, e := range all {
		if len(out) < keep || e.Strategy == s.Active[cat] {
			out = append(out, e)
		}
	}
	s.Board[cat] = out
}

// setActive меняет активную стратегию и запоминает прежнюю.
func (s *State) setActive(cat, strat string) {
	if prev := s.Active[cat]; prev != "" && prev != strat {
		h := append([]string{prev}, s.History[cat]...)
		if len(h) > 10 {
			h = h[:10]
		}
		s.History[cat] = h
	}
	s.Active[cat] = strat
}

// Best возвращает лучшую проверенную стратегию категории: она запускается, прогнана не меньше minRuns раз
// и проходит ok (например, все её блобы есть на диске). Копия записи, без замка снаружи.
func (s *State) Best(cat string, minRuns int, ok func(strat string) bool) (Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.sorted(cat) {
		if e.Invalid == "" && e.Runs >= minRuns && (ok == nil || ok(e.Strategy)) {
			return *e, true
		}
	}
	return Entry{}, false
}
