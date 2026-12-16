package update

import (
	"context"
	"strings"
)

// CFDomainsURL – список Cloudflare-доменов tg-ws-proxy (хранится закодированным).
const CFDomainsURL = "https://raw.githubusercontent.com/Flowseal/tg-ws-proxy/main/.github/cfproxy-domains.txt"

// DefaultCFEncoded – список по умолчанию из tg-ws-proxy (proxy/config.py), если GitHub недоступен.
var DefaultCFEncoded = []string{
	"virkgj.com", "vmmzovy.com", "mkuosckvso.com", "zaewayzmplad.com", "twdmbzcm.com",
	"awzwsldi.com", "clngqrflngqin.com", "tjacxbqtj.com", "bxaxtxmrw.com", "dmohrsgmohcrwb.com",
	"vwbmtmoi.com", "khgrre.com", "ulihssf.com", "tmhqsdqmfpmk.com", "xwuwoqbm.com",
	"orgcnunpj.com", "zhkuldz.com", "zypoljnslxa.com", "efabnxaowuzs.com", "zaftuzsftqdq.com",
}

// DecodeCF раскодирует домен так же, как _dd() в tg-ws-proxy:
// у имени без ".com" буквы сдвигаются назад на число букв, в конце ".co.uk".
func DecodeCF(s string) string {
	if !strings.HasSuffix(s, ".com") {
		return s
	}
	p := s[:len(s)-4]
	n := 0
	for _, c := range p {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			n++
		}
	}
	var b strings.Builder
	for _, c := range p {
		switch {
		case c >= 'a' && c <= 'z':
			b.WriteRune('a' + ((c-'a'-rune(n))%26+26)%26)
		case c >= 'A' && c <= 'Z':
			b.WriteRune('A' + ((c-'A'-rune(n))%26+26)%26)
		default:
			b.WriteRune(c)
		}
	}
	return b.String() + ".co.uk"
}

// CFDomains – свежий раскодированный список (или встроенный, если свежий плохой).
func (cl *Client) CFDomains(ctx context.Context) []string {
	enc := DefaultCFEncoded
	if b, err := cl.get(ctx, CFDomainsURL, 64<<10); err == nil {
		var fresh []string
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if l != "" && !strings.HasPrefix(l, "#") {
				fresh = append(fresh, l)
			}
		}
		if len(fresh) >= 3 {
			enc = fresh
		}
	}
	out := make([]string, 0, len(enc))
	for _, e := range enc {
		out = append(out, strings.ToLower(DecodeCF(e)))
	}
	return out
}
