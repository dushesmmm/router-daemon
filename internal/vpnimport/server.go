// Package vpnimport превращает то, что выдают VPN-сервисы (ссылка, подписка, конфиг Clash или Xray),
// в сервер для sing-box на роутере.
package vpnimport

import (
	"errors"
	"net"
	"strconv"
	"strings"
)

// Server - VPN-сервер в общем виде, из какого бы формата он ни пришёл.
type Server struct {
	Name     string
	Proto    string // vless, trojan, hysteria2
	Host     string
	Port     int
	Ports    string // hysteria2: диапазоны портов «20000-30000,443»
	Secret   string // UUID или пароль
	Flow     string
	Enc      string // vless encryption
	Net      string // tcp, ws, grpc, httpupgrade
	Security string // tls, reality
	SNI      string
	FP       string
	PBK, SID string
	ALPN     []string
	WSHost   string
	Path     string
	Insecure bool
	Obfs     string
	ObfsPass string
}

// Outbound - запись outbounds конфига sing-box 1.13.
type Outbound struct {
	Type       string     `json:"type"`
	Tag        string     `json:"tag"`
	Server     string     `json:"server"`
	ServerPort int        `json:"server_port,omitempty"`
	Ports      []string   `json:"server_ports,omitempty"`
	UUID       string     `json:"uuid,omitempty"`
	Password   string     `json:"password,omitempty"`
	Flow       string     `json:"flow,omitempty"`
	Obfs       *Obfs      `json:"obfs,omitempty"`
	TLS        *TLS       `json:"tls,omitempty"`
	Transport  *Transport `json:"transport,omitempty"`
}

// Obfs - маскировка hysteria2.
type Obfs struct {
	Type     string `json:"type"`
	Password string `json:"password"`
}

// TLS - настройки TLS исходящего соединения.
type TLS struct {
	Enabled    bool     `json:"enabled"`
	ServerName string   `json:"server_name,omitempty"`
	Insecure   bool     `json:"insecure,omitempty"`
	ALPN       []string `json:"alpn,omitempty"`
	UTLS       *UTLS    `json:"utls,omitempty"`
	Reality    *Reality `json:"reality,omitempty"`
}

// UTLS - под какой браузер маскировать рукопожатие.
type UTLS struct {
	Enabled     bool   `json:"enabled"`
	Fingerprint string `json:"fingerprint"`
}

// Reality - ключи Reality.
type Reality struct {
	Enabled   bool   `json:"enabled"`
	PublicKey string `json:"public_key"`
	ShortID   string `json:"short_id"`
}

// Transport - ws, grpc или httpupgrade.
type Transport struct {
	Type        string            `json:"type"`
	Path        string            `json:"path,omitempty"`
	Host        string            `json:"host,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	ServiceName string            `json:"service_name,omitempty"`
}

var fingerprints = map[string]bool{"chrome": true, "firefox": true, "edge": true, "safari": true, "360": true, "qq": true, "ios": true, "android": true, "random": true, "randomized": true}

// Outbound собирает запись для sing-box или объясняет, почему сервер не подходит.
func (s Server) Outbound() (Outbound, error) {
	o := Outbound{Type: s.Proto, Tag: "vpn", Server: strings.Trim(s.Host, "[]"), ServerPort: s.Port}
	if s.Proto != "vless" && s.Proto != "trojan" && s.Proto != "hysteria2" {
		return o, errors.New("протокол " + s.Proto)
	}
	// такие адреса подписка отдаёт вместо серверов, когда не признала приложение
	if ip := net.ParseIP(o.Server); o.Server == "" || o.Server == "localhost" || ip != nil && (ip.IsUnspecified() || ip.IsLoopback()) {
		return o, errors.New("заглушка вместо сервера")
	}
	if s.Port < 1 || s.Port > 65535 {
		return o, errors.New("нет порта")
	}
	if s.Secret == "" {
		return o, errors.New("нет ключа")
	}
	sni := s.SNI
	if sni == "" {
		sni = o.Server
	}
	o.TLS = &TLS{Enabled: true, ServerName: sni, Insecure: s.Insecure, ALPN: s.ALPN}
	if s.Proto == "hysteria2" {
		o.Password = s.Secret
		if s.Obfs != "" {
			if s.Obfs != "salamander" {
				return o, errors.New("маскировка " + s.Obfs)
			}
			o.Obfs = &Obfs{s.Obfs, s.ObfsPass}
		}
		var err error
		o.Ports, err = portRanges(s.Ports)
		return o, err
	}
	switch s.Proto {
	case "vless":
		o.UUID = s.Secret
		if s.Enc != "" && s.Enc != "none" {
			return o, errors.New("VLESS encryption")
		}
		if s.Flow != "" && s.Flow != "xtls-rprx-vision" {
			return o, errors.New("flow " + s.Flow)
		}
		o.Flow = s.Flow
	default:
		o.Password = s.Secret
	}
	fp := strings.ToLower(s.FP)
	if !fingerprints[fp] {
		fp = "chrome"
	}
	switch s.Security {
	case "reality":
		if s.PBK == "" {
			return o, errors.New("нет ключа Reality")
		}
		o.TLS.Reality = &Reality{true, s.PBK, s.SID}
		o.TLS.UTLS = &UTLS{true, fp}
	case "tls":
		if s.FP != "" {
			o.TLS.UTLS = &UTLS{true, fp}
		}
	default:
		return o, errors.New("без шифрования TLS")
	}
	switch s.Net {
	case "", "tcp", "raw":
	case "ws", "httpupgrade":
		o.Transport = &Transport{Type: s.Net, Path: s.Path}
		if s.WSHost != "" && s.Net == "ws" {
			o.Transport.Headers = map[string]string{"Host": s.WSHost}
		} else {
			o.Transport.Host = s.WSHost
		}
		// оба работают поверх HTTP/1.1, а отпечаток браузера и h2 в ALPN просят у сервера HTTP/2
		o.TLS.ALPN = nil
		if o.TLS.Reality == nil {
			o.TLS.UTLS = nil
		}
	case "grpc":
		o.Transport = &Transport{Type: "grpc", ServiceName: s.Path}
	default:
		return o, errors.New("транспорт " + s.Net)
	}
	if o.Transport != nil && o.Flow != "" {
		return o, errors.New("flow вместе с " + s.Net)
	}
	return o, nil
}

// portRanges переводит «20000-30000,443» в вид sing-box: «20000:30000», «443:443».
func portRanges(s string) ([]string, error) {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '/' || r == ' ' }) {
		a, b, ok := strings.Cut(strings.ReplaceAll(p, ":", "-"), "-")
		if !ok {
			b = a
		}
		x, e1 := strconv.ParseUint(a, 10, 16)
		y, e2 := strconv.ParseUint(b, 10, 16)
		if e1 != nil || e2 != nil || x == 0 || x > y {
			return nil, errors.New("неверные порты")
		}
		out = append(out, a+":"+b)
	}
	return out, nil
}
