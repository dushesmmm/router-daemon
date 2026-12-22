package vpnimport

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ErrHidden - ссылка вида happ://crypt…: продавец спрятал адрес, вскрывать её не пытаемся.
var ErrHidden = errors.New("ссылка только для приложения, адрес в ней скрыт")

// Unwrap снимает обёртку приложения: happ://add/<ссылка>, clash://install-config?url=<ссылка>, sn://subscription?url=<ссылка>.
// Возвращает адрес подписки (https://…) или ссылку на сервер.
func Unwrap(s string) (string, error) {
	s = strings.TrimSpace(s)
	for range 3 {
		scheme, rest, ok := strings.Cut(s, "://")
		scheme = strings.ToLower(scheme)
		if !ok || scheme == "https" || scheme == "http" || isServer(scheme) {
			return s, nil
		}
		if strings.HasPrefix(strings.ToLower(rest), "crypt") {
			return "", ErrHidden
		}
		in := inner(rest)
		if in == "" {
			return "", errors.New("не нашёл адрес подписки внутри ссылки " + scheme + "://")
		}
		s = in
	}
	return "", errors.New("слишком много вложенных ссылок")
}

func inner(rest string) string {
	if _, q, ok := strings.Cut(rest, "?"); ok {
		if v, err := url.ParseQuery(q); err == nil && strings.Contains(v.Get("url"), "://") {
			return v.Get("url")
		}
	}
	_, tail, ok := strings.Cut(rest, "/") // add/<ссылка>, import/<ссылка>
	if !ok {
		return ""
	}
	if strings.Contains(tail, "://") {
		return tail
	}
	if u, err := url.PathUnescape(tail); err == nil && strings.Contains(u, "://") {
		return u
	}
	if b := unbase64(tail); strings.Contains(b, "://") {
		return strings.TrimSpace(b)
	}
	return ""
}

func isServer(scheme string) bool {
	switch scheme {
	case "vless", "trojan", "hysteria2", "hy2", "vmess", "ss", "ssr", "tuic", "hysteria", "wireguard":
		return true
	}
	return false
}

func unbase64(s string) string {
	s = strings.NewReplacer("\r", "", "\n", "", " ", "", "-", "+", "_", "/").Replace(s)
	b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return ""
	}
	return string(b)
}

// Parse достаёт серверы из тела подписки: список ссылок (открытый или в base64), JSON для Xray
// и sing-box, YAML для Clash. nil - формат не узнали.
func Parse(body string) []Server {
	body = strings.TrimSpace(strings.TrimPrefix(body, "\ufeff"))
	if body == "" || strings.HasPrefix(body, "<") {
		return nil
	}
	if body[0] == '{' || body[0] == '[' {
		return parseJSON([]byte(body))
	}
	if l := parseLinks(body); l != nil {
		return l
	}
	if l := parseLinks(unbase64(body)); l != nil {
		return l
	}
	return parseClash([]byte(body))
}

func parseLinks(text string) []Server {
	var out []Server
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if scheme, _, ok := strings.Cut(l, "://"); ok && isServer(strings.ToLower(scheme)) {
			out = append(out, parseLink(l))
		}
	}
	return out
}

func parseLink(l string) Server {
	scheme, rest, _ := strings.Cut(l, "://")
	scheme = strings.ToLower(scheme)
	s := Server{Proto: scheme}
	switch scheme {
	case "hy2", "hysteria2":
		s.Proto = "hysteria2"
		rest = multiPort(rest, &s)
	case "vless", "trojan":
	default:
		return s // протокол не поддерживаем, это скажет Outbound
	}
	u, err := url.Parse(scheme + "://" + rest)
	if err != nil {
		return s
	}
	q := u.Query()
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := q.Get(k); v != "" {
				return v
			}
		}
		return ""
	}
	s.Name, s.Host = u.Fragment, u.Hostname()
	s.Port, _ = strconv.Atoi(u.Port())
	if s.Port == 0 && s.Proto == "hysteria2" {
		s.Port = 443
	}
	s.Secret = u.User.Username()
	if p, ok := u.User.Password(); ok {
		s.Secret += ":" + p
	}
	s.Flow, s.Enc, s.Net, s.Security = q.Get("flow"), q.Get("encryption"), strings.ToLower(q.Get("type")), strings.ToLower(q.Get("security"))
	if s.Security == "" && s.Proto == "trojan" {
		s.Security = "tls" // у trojan TLS есть всегда, часть панелей его не пишет
	}
	s.SNI, s.FP, s.PBK, s.SID = first("sni", "peer"), q.Get("fp"), q.Get("pbk"), q.Get("sid")
	s.WSHost, s.Path = q.Get("host"), q.Get("path")
	if s.Net == "grpc" {
		s.Path = q.Get("serviceName")
	}
	s.ALPN = splitList(q.Get("alpn"))
	s.Insecure = truthy(first("insecure", "allowInsecure"))
	s.Obfs, s.ObfsPass = q.Get("obfs"), first("obfs-password", "obfsParam")
	if s.Obfs == "none" {
		s.Obfs = ""
	}
	if s.Ports == "" {
		s.Ports = first("mport", "ports")
	}
	return s
}

// multiPort вынимает из hy2://пароль@хост:443,20000-30000/?… список портов: url.Parse такого не понимает.
func multiPort(rest string, s *Server) string {
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	auth := rest[:end]
	i := strings.LastIndexByte(auth, ':')
	if i < strings.LastIndexByte(auth, '@') || !strings.ContainsAny(auth[i+1:], ",-") || strings.ContainsAny(auth[i+1:], "]") {
		return rest
	}
	s.Ports = auth[i+1:]
	first := s.Ports[:strings.IndexAny(s.Ports, ",-")]
	return auth[:i+1] + first + rest[end:]
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' })
}

func truthy(s string) bool { return s == "1" || strings.EqualFold(s, "true") }

type clashProxy struct {
	Name        string   `yaml:"name"`
	Type        string   `yaml:"type"`
	Server      string   `yaml:"server"`
	Port        string   `yaml:"port"`
	Ports       string   `yaml:"ports"`
	UUID        string   `yaml:"uuid"`
	Password    string   `yaml:"password"`
	Flow        string   `yaml:"flow"`
	Encryption  string   `yaml:"encryption"`
	Network     string   `yaml:"network"`
	TLS         bool     `yaml:"tls"`
	ServerName  string   `yaml:"servername"`
	SNI         string   `yaml:"sni"`
	Insecure    bool     `yaml:"skip-cert-verify"`
	Fingerprint string   `yaml:"client-fingerprint"`
	ALPN        []string `yaml:"alpn"`
	Obfs        string   `yaml:"obfs"`
	ObfsPass    string   `yaml:"obfs-password"`
	Reality     *struct {
		PublicKey string `yaml:"public-key"`
		ShortID   string `yaml:"short-id"`
	} `yaml:"reality-opts"`
	WS struct {
		Path        string            `yaml:"path"`
		Headers     map[string]string `yaml:"headers"`
		HTTPUpgrade bool              `yaml:"v2ray-http-upgrade"`
	} `yaml:"ws-opts"`
	GRPC struct {
		Service string `yaml:"grpc-service-name"`
	} `yaml:"grpc-opts"`
}

func parseClash(b []byte) []Server {
	var doc struct {
		Proxies []yaml.Node `yaml:"proxies"`
	}
	if yaml.Unmarshal(b, &doc) != nil {
		return nil
	}
	var out []Server
	for i := range doc.Proxies {
		var p clashProxy
		// у незнакомых протоколов поля бывают других типов, один такой сервер не должен портить остальные
		if err := doc.Proxies[i].Decode(&p); err != nil && p.Server == "" {
			continue
		}
		port, _ := strconv.Atoi(p.Port) // бывает и числом, и в кавычках
		s := Server{Name: p.Name, Proto: strings.ToLower(p.Type), Host: p.Server, Port: port, Ports: p.Ports, Secret: p.UUID, Flow: p.Flow,
			Enc: p.Encryption, Net: p.Network, SNI: p.ServerName, FP: p.Fingerprint, ALPN: p.ALPN, Insecure: p.Insecure, Obfs: p.Obfs, ObfsPass: p.ObfsPass}
		if s.SNI == "" {
			s.SNI = p.SNI
		}
		if s.Proto != "vless" {
			s.Secret = p.Password
		}
		if p.TLS || s.Proto == "trojan" {
			s.Security = "tls"
		}
		if p.Reality != nil {
			s.Security, s.PBK, s.SID = "reality", p.Reality.PublicKey, p.Reality.ShortID
		}
		switch s.Net {
		case "ws":
			s.Path, s.WSHost = p.WS.Path, header(p.WS.Headers)
			if p.WS.HTTPUpgrade {
				s.Net = "httpupgrade"
			}
		case "grpc":
			s.Path = p.GRPC.Service
		}
		out = append(out, s)
	}
	return out
}

func header(h map[string]string) string {
	for k, v := range h {
		if strings.EqualFold(k, "host") {
			return v
		}
	}
	return ""
}

type xrayServer struct {
	Address    string `json:"address"`
	Port       int    `json:"port"`
	ID         string `json:"id"`
	Password   string `json:"password"`
	Flow       string `json:"flow"`
	Encryption string `json:"encryption"`
	Users      []struct {
		ID         string `json:"id"`
		Flow       string `json:"flow"`
		Encryption string `json:"encryption"`
	} `json:"users"`
}

type xrayTLS struct {
	ServerName    string   `json:"serverName"`
	Fingerprint   string   `json:"fingerprint"`
	AllowInsecure bool     `json:"allowInsecure"`
	ALPN          []string `json:"alpn"`
	PublicKey     string   `json:"publicKey"`
	Password      string   `json:"password"` // новое имя publicKey
	ShortID       string   `json:"shortId"`
}

type xrayWS struct {
	Path    string            `json:"path"`
	Host    string            `json:"host"`
	Headers map[string]string `json:"headers"`
}

// outbound - запись outbounds и у Xray (protocol), и у sing-box (type).
type outbound struct {
	Protocol string `json:"protocol"`
	Tag      string `json:"tag"`
	Settings struct {
		xrayServer
		VNext   []xrayServer `json:"vnext"`
		Servers []xrayServer `json:"servers"`
	} `json:"settings"`
	Stream struct {
		Network  string  `json:"network"`
		Security string  `json:"security"`
		TLS      xrayTLS `json:"tlsSettings"`
		Reality  xrayTLS `json:"realitySettings"`
		WS       xrayWS  `json:"wsSettings"`
		Upgrade  xrayWS  `json:"httpupgradeSettings"`
		GRPC     struct {
			Service string `json:"serviceName"`
		} `json:"grpcSettings"`
		Hysteria struct {
			Auth string `json:"auth"`
		} `json:"hysteriaSettings"`
	} `json:"streamSettings"`

	Outbound // sing-box
}

func parseJSON(b []byte) []Server {
	type conf struct {
		Remarks   string            `json:"remarks"`
		Outbounds []json.RawMessage `json:"outbounds"`
	}
	var list []conf
	if b[0] == '{' {
		var c conf
		if json.Unmarshal(b, &c) != nil {
			return nil
		}
		list = []conf{c}
	} else if json.Unmarshal(b, &list) != nil {
		return nil
	}
	var out []Server
	for _, c := range list {
		for _, raw := range c.Outbounds {
			var o outbound
			_ = json.Unmarshal(raw, &o) // чужие типы полей не мешают разобрать остальное
			var s Server
			switch {
			case o.Protocol != "":
				s = o.xray()
				if c.Remarks != "" {
					s.Name = c.Remarks
				}
			case o.Type != "":
				s = o.singbox()
			}
			if s.Host != "" { // direct, block, dns и selector серверами не являются
				out = append(out, s)
			}
		}
	}
	return out
}

func (o outbound) xray() Server {
	x := o.Settings.xrayServer
	if len(o.Settings.VNext) > 0 {
		x = o.Settings.VNext[0]
	} else if len(o.Settings.Servers) > 0 {
		x = o.Settings.Servers[0]
	}
	if len(x.Users) > 0 {
		x.ID, x.Flow, x.Encryption = x.Users[0].ID, x.Users[0].Flow, x.Users[0].Encryption
	}
	st := o.Stream
	s := Server{Name: o.Tag, Proto: o.Protocol, Host: x.Address, Port: x.Port, Secret: x.ID, Flow: x.Flow, Enc: x.Encryption, Net: st.Network, Security: st.Security}
	t := st.TLS
	switch s.Proto {
	case "trojan":
		s.Secret = x.Password
	case "hysteria", "hysteria2":
		s.Proto, s.Secret = "hysteria2", st.Hysteria.Auth
	}
	if s.Security == "reality" {
		t = st.Reality
		if s.PBK = t.PublicKey; s.PBK == "" {
			s.PBK = t.Password
		}
		s.SID = t.ShortID
	}
	s.SNI, s.FP, s.ALPN, s.Insecure = t.ServerName, t.Fingerprint, t.ALPN, t.AllowInsecure
	switch s.Net {
	case "ws", "httpupgrade":
		w := st.WS
		if s.Net == "httpupgrade" {
			w = st.Upgrade
		}
		s.Path, s.WSHost = w.Path, w.Host
		if s.WSHost == "" {
			s.WSHost = header(w.Headers)
		}
	case "grpc":
		s.Path = st.GRPC.Service
	}
	return s
}

func (o outbound) singbox() Server {
	b := o.Outbound
	s := Server{Name: o.Tag, Proto: b.Type, Host: b.Server, Port: b.ServerPort, Ports: strings.Join(b.Ports, ","), Secret: b.UUID, Flow: b.Flow}
	if s.Secret == "" {
		s.Secret = b.Password
	}
	if b.Obfs != nil {
		s.Obfs, s.ObfsPass = b.Obfs.Type, b.Obfs.Password
	}
	if t := b.TLS; t != nil && t.Enabled {
		s.Security, s.SNI, s.Insecure, s.ALPN = "tls", t.ServerName, t.Insecure, t.ALPN
		if t.UTLS != nil {
			s.FP = t.UTLS.Fingerprint
		}
		if t.Reality != nil && t.Reality.Enabled {
			s.Security, s.PBK, s.SID = "reality", t.Reality.PublicKey, t.Reality.ShortID
		}
	}
	if t := b.Transport; t != nil {
		s.Net, s.Path, s.WSHost = t.Type, t.Path, t.Host
		if s.WSHost == "" {
			s.WSHost = header(t.Headers)
		}
		if t.Type == "grpc" {
			s.Path = t.ServiceName
		}
	}
	return s
}
