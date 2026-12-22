package vpnimport

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"ztune/internal/config"
)

// ServerFile - выбранный сервер рядом с vpn.env, запись outbounds для sing-box.
const ServerFile = "vpn-server.json"

// Панели подписок по этому имени выбирают формат. Сначала представляемся собой, потом называем формат,
// который понимаем, и всё равно себя. За чужие приложения с привязкой к устройству (Happ) не выдаём.
var agents = []string{"router-daemon", "clash.meta (router-daemon)", "v2rayNG/1.10 (router-daemon)", "sing-box (router-daemon)"}

// Fetch качает подписку и возвращает серверы. Среди ответов на разные имена выбирается первый,
// в котором есть хоть один подходящий сервер. Адрес подписки секретный и в ошибки не попадает.
func Fetch(ctx context.Context, cl *http.Client, link string) ([]Server, error) {
	var best []Server
	var last error
	for _, a := range agents {
		body, err := get(ctx, cl, link, a)
		if err != nil {
			last = err
			continue
		}
		l := Parse(body)
		if good, _ := Usable(l); len(good) > 0 {
			return l, nil
		}
		if len(l) > len(best) {
			best = l
		}
		last = nil
	}
	if best == nil && last != nil {
		return nil, last
	}
	return best, nil
}

func get(ctx context.Context, cl *http.Client, link, agent string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", errors.New("неверная ссылка")
	}
	req.Header.Set("User-Agent", agent)
	resp, err := cl.Do(req)
	if err != nil {
		var ue *url.Error // в тексте url.Error есть сам адрес
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("сайт подписки ответил " + resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), err
}

// Choice - сервер, который роутер потянет.
type Choice struct {
	Server
	Out Outbound
}

// Usable отбирает подходящие серверы. why - почему не подошли остальные, без повторов.
func Usable(l []Server) (good []Choice, why []string) {
	seen := map[string]bool{}
	for _, s := range l {
		o, err := s.Outbound()
		if err == nil {
			good = append(good, Choice{s, o})
		} else if !seen[err.Error()] {
			seen[err.Error()] = true
			why = append(why, err.Error())
		}
	}
	return good, why
}

var names = map[string]string{"vless": "VLESS", "trojan": "Trojan", "hysteria2": "Hysteria2"}

func (c Choice) label() string {
	n := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, c.Name))
	if n == "" {
		n = "без имени"
	}
	return n + " (" + names[c.Proto] + ")"
}

// настройки, которые переживают смену сервера
var keep = regexp.MustCompile(`^(NET|RADIO|EXTRA|LAN_DOMAINS|WEB_CIDR)=`)

// Run - диалог vpn.sh import: спросить ссылку, показать серверы, записать выбранный рядом с vpn.env.
func Run(ctx context.Context, in io.Reader, out io.Writer, env string, cl *http.Client) error {
	rd := bufio.NewReader(io.LimitReader(in, 1<<20))
	fmt.Fprintln(out, "Вставь ссылку от VPN и нажми Enter (https://…, happ://add/…, clash://…, vless://…, trojan://…, hysteria2://…):")
	line, _ := rd.ReadString('\n')
	link, err := Unwrap(line)
	if errors.Is(err, ErrHidden) {
		return errors.New("это ссылка только для приложения, адрес в ней скрыт. Попроси у бота или поддержки VPN обычную ссылку-подписку (начинается с https://) или ключ для роутера")
	}
	if err != nil {
		return err
	}
	var all []Server
	switch {
	case strings.HasPrefix(link, "https://"), strings.HasPrefix(link, "http://"):
		if all, err = Fetch(ctx, cl, link); err != nil {
			return fmt.Errorf("не скачал подписку: %v. Ссылка неверная, устарела или её сайт не открывается с роутера", err)
		}
	case strings.Contains(link, "://"):
		all = Parse(link)
	default:
		return errors.New("нужна ссылка: в ней есть «://»")
	}
	good, why := Usable(all)
	if len(good) == 0 {
		t := fmt.Sprintf("подходящих серверов нет (всего в ссылке: %d", len(all))
		if len(why) > 0 {
			t += "; не подошло: " + strings.Join(why, ", ")
		}
		return errors.New(t + ").\n   Роутер умеет VLESS, Trojan и Hysteria2. Если в приложении серверы есть, VPN может быть привязан к устройству (HWID).\n" +
			"   Напиши в поддержку VPN: «нужен ключ для роутера, VLESS Reality TCP, Trojan или Hysteria2»")
	}
	n := 1
	if len(good) > 1 {
		fmt.Fprintln(out, "Подходят серверы:")
		for i, c := range good {
			fmt.Fprintf(out, "  %d. %s\n", i+1, c.label())
		}
		fmt.Fprintln(out, "Напиши номер (лучше страна, где работают нейросети, не Россия) и нажми Enter:")
		s, _ := rd.ReadString('\n')
		if n, err = strconv.Atoi(strings.TrimSpace(s)); err != nil || n < 1 || n > len(good) {
			return fmt.Errorf("нужен номер от 1 до %d", len(good))
		}
	}
	c := good[n-1]
	if c.Insecure {
		fmt.Fprintln(out, "! в ссылке отключена проверка сертификата сервера, так решил продавец VPN")
	}
	if err := save(ctx, env, c.Out); err != nil {
		return err
	}
	fmt.Fprintf(out, "готово, сервер записан: %s. Дальше: sh /etc/ztune/vpn.sh up\n", c.label())
	return nil
}

func save(ctx context.Context, env string, o Outbound) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	if err := singboxCheck(ctx, b); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(env), 0o755); err != nil {
		return err
	}
	if err := config.WriteFileAtomic(filepath.Join(filepath.Dir(env), ServerFile), append(b, '\n'), 0o600); err != nil {
		return err
	}
	// сервер теперь в json, в vpn.env остаются только настройки
	old, _ := os.ReadFile(env)
	var sb strings.Builder
	for _, l := range strings.Split(strings.ReplaceAll(string(old), "\r\n", "\n"), "\n") {
		if keep.MatchString(l) {
			sb.WriteString(l + "\n")
		}
	}
	return config.WriteFileAtomic(env, []byte(sb.String()), 0o600)
}

// singboxCheck прогоняет запись через sing-box check, если он уже стоит.
func singboxCheck(ctx context.Context, outbound []byte) error {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		return nil
	}
	f, err := os.CreateTemp("", "vpn-check-*.json") // CreateTemp даёт права 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintf(f, `{"outbounds":[%s]}`, outbound)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if o, err := exec.CommandContext(ctx, bin, "check", "-c", f.Name()).CombinedOutput(); err != nil {
		return fmt.Errorf("sing-box не принял этот сервер, выбери другой: %s", strings.TrimSpace(string(o)))
	}
	return nil
}
