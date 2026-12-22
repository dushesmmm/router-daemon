package vpnimport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	id     = "11111111-2222-3333-4444-555555555555"
	pbk    = "jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0"
	vless  = "vless://" + id + "@203.0.113.1:443?security=reality&type=tcp&flow=xtls-rprx-vision&pbk=" + pbk + "&sid=0123ab&sni=example.com&fp=firefox#%D0%A4%D0%B8%D0%BD%D0%BB%D1%8F%D0%BD%D0%B4%D0%B8%D1%8F"
	trojan = "trojan://p%40ss@vpn.example.com:443?type=ws&path=%2Fws&host=cdn.example.com&sni=vpn.example.com&alpn=h2,http/1.1#T"
	hy2    = "hy2://user:pw@203.0.113.2:443,20000-30000/?obfs=salamander&obfs-password=o&insecure=1&sni=a.com#H"
)

func TestUnwrap(t *testing.T) {
	want := "https://sub.example.com/a?b=1"
	for _, in := range []string{want, "happ://add/" + want, "happ://add/https%3A%2F%2Fsub.example.com%2Fa%3Fb%3D1",
		"clash://install-config?url=https%3A%2F%2Fsub.example.com%2Fa%3Fb%3D1&name=x", "clash://install-config/?url=https%3A%2F%2Fsub.example.com%2Fa%3Fb%3D1",
		"sn://subscription?url=https%3A%2F%2Fsub.example.com%2Fa%3Fb%3D1", "v2raytun://import/" + base64.StdEncoding.EncodeToString([]byte(want)), " " + want + "\r\n"} {
		if got, err := Unwrap(in); err != nil || got != want {
			t.Errorf("%q → %q, %v", in, got, err)
		}
	}
	if got, err := Unwrap("happ://add/" + vless); err != nil || got != vless {
		t.Errorf("%q %v", got, err)
	}
	for _, in := range []string{"happ://crypt/AAAA", "happ://crypt4/AAAA"} {
		if _, err := Unwrap(in); !errors.Is(err, ErrHidden) {
			t.Errorf("%q: %v", in, err)
		}
	}
	if _, err := Unwrap("happ://routing/off"); err == nil {
		t.Error("нужна ошибка")
	}
}

func one(t *testing.T, body string) Outbound {
	t.Helper()
	l := Parse(body)
	if len(l) != 1 {
		t.Fatalf("серверов %d: %+v", len(l), l)
	}
	o, err := l[0].Outbound()
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestLinks(t *testing.T) {
	o := one(t, vless)
	if o.UUID != id || o.Server != "203.0.113.1" || o.ServerPort != 443 || o.TLS.Reality.PublicKey != pbk || o.TLS.Reality.ShortID != "0123ab" ||
		o.TLS.UTLS.Fingerprint != "firefox" || o.Flow != "xtls-rprx-vision" || o.Transport != nil {
		t.Errorf("%+v", o)
	}
	o = one(t, trojan)
	if o.Password != "p@ss" || o.Transport.Path != "/ws" || o.Transport.Headers["Host"] != "cdn.example.com" || !o.TLS.Enabled || o.TLS.ALPN != nil {
		t.Errorf("%+v", o)
	}
	o = one(t, hy2)
	if o.Password != "user:pw" || o.ServerPort != 443 || strings.Join(o.Ports, " ") != "443:443 20000:30000" || o.Obfs.Password != "o" || !o.TLS.Insecure {
		t.Errorf("%+v", o)
	}
	l := Parse(base64.StdEncoding.EncodeToString([]byte(vless + "\r\nvmess://e30=\n" + trojan + "\n" + strings.Replace(vless, "203.0.113.1", "0.0.0.0", 1) + "\n" + strings.Replace(vless, "type=tcp", "type=xhttp", 1))))
	good, why := Usable(l)
	if len(l) != 5 || len(good) != 2 || len(why) != 3 || good[0].Name != "Финляндия" {
		t.Errorf("%d %d %q", len(l), len(good), why)
	}
}

func TestClash(t *testing.T) {
	l := Parse(`mixed-port: 7890
proxies:
  - {name: R, type: vless, server: a.example.com, port: 443, uuid: ` + id + `, network: tcp, tls: true, flow: xtls-rprx-vision, servername: s.com, client-fingerprint: chrome, reality-opts: {public-key: ` + pbk + `, short-id: 12345678}}
  - name: W
    type: trojan
    server: b.example.com
    port: "443"
    password: 123456
    sni: b.com
    network: ws
    ws-opts: {path: /p, headers: {Host: h.com}}
  - {name: H, type: hysteria2, server: c.example.com, port: 443, password: x, obfs: salamander, obfs-password: y, skip-cert-verify: true}
  - {name: S, type: ss, server: d.example.com, port: 1, cipher: aes-128-gcm, password: z}
proxy-groups: []
`)
	good, why := Usable(l)
	if len(l) != 4 || len(good) != 3 || len(why) != 1 {
		t.Fatalf("%+v %q", l, why)
	}
	if good[0].Out.TLS.Reality.ShortID != "12345678" || good[1].Out.Password != "123456" || good[1].Out.Transport.Headers["Host"] != "h.com" || good[2].Out.Obfs == nil {
		t.Errorf("%+v", good)
	}
}

func TestJSON(t *testing.T) {
	x := `[{"remarks":"NL","outbounds":[{"tag":"proxy","protocol":"vless","settings":{"vnext":[{"address":"a.com","port":443,"users":[{"id":"` + id + `","flow":"xtls-rprx-vision","encryption":"none"}]}]},
	"streamSettings":{"network":"tcp","security":"reality","realitySettings":{"serverName":"s.com","publicKey":"` + pbk + `","shortId":"ab","fingerprint":"chrome"}}},{"protocol":"freedom","tag":"direct"}]}]`
	l := Parse(x)
	if len(l) != 1 || l[0].Name != "NL" {
		t.Fatalf("%+v", l)
	}
	if o := one(t, x); o.TLS.Reality.PublicKey != pbk || o.UUID != id || o.TLS.ServerName != "s.com" {
		t.Errorf("%+v", o)
	}
	// свой же вывод в формате sing-box читается обратно
	for _, link := range []string{vless, trojan, hy2} {
		want := one(t, link)
		b, _ := json.Marshal(map[string]any{"outbounds": []any{want, map[string]string{"type": "direct", "tag": "direct"}}})
		got, _ := json.Marshal(one(t, string(b)))
		if w, _ := json.Marshal(want); string(got) != string(w) {
			t.Errorf("\n%s\n%s", got, w)
		}
	}
	for _, bad := range []string{"", "<html>", "{}", "[1]", "просто текст", "a: [", "{"} {
		if l := Parse(bad); len(l) != 0 {
			t.Errorf("%q: %+v", bad, l)
		}
	}
}

func TestRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.UserAgent(), "clash") { // панель не знает router-daemon и отдаёт заглушку
			w.Write([]byte(strings.Replace(vless, "203.0.113.1", "0.0.0.0", 1)))
			return
		}
		w.Write([]byte("proxies:\n- {name: A, type: trojan, server: a.com, port: 443, password: p}\n- {name: \"B\\e[31m\", type: hysteria2, server: b.com, port: 443, password: q}\n"))
	}))
	defer srv.Close()
	env := filepath.Join(t.TempDir(), "vpn.env")
	os.WriteFile(env, []byte("SERVER=old\nUUID=x\nNET=192.168.33\nLAN_DOMAINS=\"$LAN_DOMAINS a.com\"\n"), 0o600)
	t.Setenv("PATH", "") // sing-box на машине разработчика не нужен
	var out strings.Builder
	if err := Run(context.Background(), strings.NewReader("happ://add/"+srv.URL+"/s\n2\n"), &out, env, srv.Client()); err != nil {
		t.Fatal(err, out.String())
	}
	if strings.Contains(out.String(), "\x1b") || !strings.Contains(out.String(), "2. B") {
		t.Error(out.String())
	}
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(env), ServerFile))
	if !strings.Contains(string(b), `"server":"b.com"`) || !strings.Contains(string(b), `"tag":"vpn"`) {
		t.Error(string(b))
	}
	if e, _ := os.ReadFile(env); string(e) != "NET=192.168.33\nLAN_DOMAINS=\"$LAN_DOMAINS a.com\"\n" {
		t.Errorf("%q", e)
	}
	for _, in := range []string{"happ://crypt/x\n", "привет\n", "vmess://e30=\n", "\n", "happ://add/" + srv.URL + "/s\n9\n"} {
		if err := Run(context.Background(), strings.NewReader(in), &out, env, srv.Client()); err == nil {
			t.Errorf("%q: нужна ошибка", in)
		}
	}
	if err := Run(context.Background(), strings.NewReader("https://127.0.0.1:1/SECRET\n"), &out, env, srv.Client()); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("адрес подписки попал в ошибку: %v", err)
	}
}
