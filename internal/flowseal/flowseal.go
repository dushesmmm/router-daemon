// Package flowseal достаёт стратегии из батников Flowseal zapret-discord-youtube (2.x, winws2)
// и хранит их как стартовые кандидаты для ночного подбора.
//
// Батник разбирается как текст, ничего из него не запускается. Синтаксис winws2 совпадает
// с nfqws2, поэтому стратегия – это просто строки --payload и --lua-desync профиля.
package flowseal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"ztune/internal/strategy"
)

// profileCats – какой профиль батника годится какой категории.
// Domain TLS – общий список Flowseal, в нём Discord и прочие сайты; им же кормим Instagram и др.
var profileCats = map[string][]string{
	"Youtube":       {"youtube"},
	"Googlevideo":   {"youtube"},
	"Discord Media": {"discord"},
	"Domain TLS":    {"discord", "pinterest", "instagram", "whatsapp", "steam", "telegram"},
}

// Seed – стратегия из батника.
type Seed struct {
	Source string `json:"source"` // "flowseal:general (ALT3).bat/Youtube"
	Line   string `json:"line"`
}

// File – сохранённые стратегии.
type File struct {
	Updated time.Time         `json:"updated"`
	Seeds   map[string][]Seed `json:"seeds"` // категория → стратегии
}

var hexBlob = regexp.MustCompile(`^--blob=([A-Za-z0-9_]+):(0x[0-9A-Fa-f]+)$`)

// ParseBat вытаскивает TLS-стратегии из одного батника. name – имя файла для подписи.
// Результат: категория → стратегии (каноническая строка, уже проверенная strategy.Parse).
func ParseBat(name, text string) map[string][]Seed {
	// склеить переносы cmd: "… ^\r\n"
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = regexp.MustCompile(`\^\s*\n`).ReplaceAllString(text, " ")
	tokens := splitArgs(text)

	inline := map[string]string{} // zero4 → 0x00000000
	for _, t := range tokens {
		if m := hexBlob.FindStringSubmatch(t); m != nil {
			inline[m[1]] = m[2]
		}
	}

	out := map[string][]Seed{}
	var prof []string
	flush := func() {
		defer func() { prof = nil }()
		pname := ""
		for _, t := range prof {
			if v, ok := strings.CutPrefix(t, "--name="); ok {
				pname = strings.Trim(v, `"`)
			}
		}
		cats := profileCats[pname]
		if len(cats) == 0 {
			return
		}
		line := tlsPart(prof, inline)
		if line == "" {
			return
		}
		s, err := strategy.Parse(line)
		if err != nil {
			return
		}
		src := "flowseal:" + strings.TrimSuffix(name, ".bat") + "/" + pname
		for _, c := range cats {
			out[c] = append(out[c], Seed{Source: src, Line: s.String()})
		}
	}
	for _, t := range tokens {
		if t == "--new" {
			flush()
			continue
		}
		prof = append(prof, t)
	}
	flush()
	return out
}

// tlsPart – шаги профиля для tls_client_hello: --payload с tls_client_hello и его --lua-desync.
// Шаги для http_req и прочего отбрасываются. Ссылки на встроенные блобы (--blob=x:0x…)
// заменяются самим hex, на роутере таких имён нет.
func tlsPart(prof []string, inline map[string]string) string {
	var out []string
	in := false
	for _, t := range prof {
		if v, ok := strings.CutPrefix(t, "--payload="); ok {
			in = strings.Contains(v, "tls_client_hello")
			if in {
				out = append(out, "--payload=tls_client_hello")
			}
			continue
		}
		if !in || !strings.HasPrefix(t, "--lua-desync=") {
			continue
		}
		if strings.Contains(t, "%") {
			return "" // переменные батника (%GameFilter% и т. п.) не раскрываем
		}
		for n, hex := range inline {
			t = regexp.MustCompile(`([:=])`+regexp.QuoteMeta(n)+`(:|$)`).ReplaceAllString(t, "${1}"+hex+"${2}")
		}
		out = append(out, t)
	}
	if len(out) < 2 {
		return ""
	}
	return strings.Join(out, " ")
}

// splitArgs режет текст на аргументы по пробелам с учётом кавычек.
func splitArgs(s string) []string {
	var out []string
	var b strings.Builder
	q := false
	for _, r := range s {
		switch {
		case r == '"':
			q = !q
			b.WriteRune(r)
		case !q && (r == ' ' || r == '\t' || r == '\n'):
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// Merge собирает стратегии нескольких батников без повторов (одна строка – один раз,
// подпись от первого файла по алфавиту).
func Merge(parts map[string]map[string][]Seed) map[string][]Seed {
	names := make([]string, 0, len(parts))
	for n := range parts {
		names = append(names, n)
	}
	sort.Strings(names)
	out := map[string][]Seed{}
	seen := map[string]bool{}
	for _, n := range names {
		for cat, ss := range parts[n] {
			for _, s := range ss {
				k := cat + "\x00" + s.Line
				if seen[k] {
					continue
				}
				seen[k] = true
				out[cat] = append(out[cat], s)
			}
		}
	}
	return out
}

// Path – где лежат стратегии Flowseal.
func Path(stateDir string) string { return filepath.Join(stateDir, "flowseal-seeds.json") }

// Load читает сохранённые стратегии; нет файла – пусто.
func Load(stateDir string) File {
	var f File
	b, err := os.ReadFile(Path(stateDir))
	if err == nil {
		_ = json.Unmarshal(b, &f)
	}
	return f
}
