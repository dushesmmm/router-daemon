// Package notify – Telegram-бот: уведомления и команды (если настроен).
//
// С роутера api.telegram.org напрямую часто не открывается (провайдер режет IP Telegram),
// поэтому запросы идут сначала через прокси VPN-подсети, если он есть, потом напрямую.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Telegram – бот и чат.
type Telegram struct {
	Token, Chat string
	clients     []*http.Client // по порядку: через прокси, напрямую
	good        atomic.Int32   // какой путь сработал последним
}

// New возвращает nil, если бот не настроен. proxy – например socks5://127.0.0.1:2081, может быть пустым.
func New(token, chat, proxy string) *Telegram {
	if token == "" || chat == "" {
		return nil
	}
	t := &Telegram{Token: token, Chat: chat}
	if proxy != "" {
		if u, err := url.Parse(proxy); err == nil {
			t.clients = append(t.clients, &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}})
		}
	}
	t.clients = append(t.clients, &http.Client{Transport: &http.Transport{}})
	return t
}

// call – метод Bot API; перебирает пути, начиная с последнего удачного.
func (t *Telegram) call(ctx context.Context, method string, form url.Values, out any) error {
	var last error
	start := int(t.good.Load())
	for i := range t.clients {
		k := (start + i) % len(t.clients)
		err := t.callVia(ctx, t.clients[k], method, form, out)
		if err == nil {
			t.good.Store(int32(k))
			return nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return last
}

func (t *Telegram) callVia(ctx context.Context, cl *http.Client, method string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.telegram.org/bot"+t.Token+"/"+method, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := cl.Do(req)
	if err != nil {
		// в ошибке net/http есть URL с токеном – наружу его не отдаём
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	if !r.OK {
		return fmt.Errorf("%s: %s", method, r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// Send отправляет текст; ошибки не роняют вызывающего.
func (t *Telegram) Send(text string) error {
	if t == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	return t.send(ctx, text)
}

func (t *Telegram) send(ctx context.Context, text string) error {
	if r := []rune(text); len(r) > 3900 {
		text = string(r[:3900]) + "…"
	}
	return t.call(ctx, "sendMessage", url.Values{"chat_id": {t.Chat}, "text": {text},
		"disable_web_page_preview": {"true"}}, nil)
}

// Command – команда бота для меню Telegram.
type Command struct{ Name, Help string }

// Handler отвечает на команду (без «/»). Пустой ответ – не отвечать.
type Handler func(ctx context.Context, cmd string, args []string) string

// Serve читает команды (long polling) до отмены ctx. Отвечает только своему чату, чужих молча игнорирует.
func (t *Telegram) Serve(ctx context.Context, cmds []Command, h Handler, logf func(string, ...any)) {
	if t == nil {
		return
	}
	menu := make([]map[string]string, 0, len(cmds))
	for _, c := range cmds {
		menu = append(menu, map[string]string{"command": c.Name, "description": c.Help})
	}
	mb, _ := json.Marshal(menu)
	menuSet := false
	offset := 0
	fails := 0
	for ctx.Err() == nil {
		if !menuSet {
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			menuSet = t.call(c, "setMyCommands", url.Values{"commands": {string(mb)}}, nil) == nil
			cancel()
		}
		var ups []struct {
			UpdateID int `json:"update_id"`
			Message  *struct {
				Text string `json:"text"`
				Chat struct {
					ID int64 `json:"id"`
				} `json:"chat"`
			} `json:"message"`
		}
		c, cancel := context.WithTimeout(ctx, 70*time.Second)
		err := t.call(c, "getUpdates", url.Values{"offset": {strconv.Itoa(offset)}, "timeout": {"50"},
			"allowed_updates": {`["message"]`}}, &ups)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			fails++
			if fails == 3 {
				logf("бот: Telegram не отвечает (%v), команды пока не принимаются", err)
			}
			wait := time.Duration(min(fails, 12)) * 10 * time.Second
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			continue
		}
		if fails >= 3 {
			logf("бот: Telegram снова отвечает")
		}
		fails = 0
		for _, u := range ups {
			offset = u.UpdateID + 1
			m := u.Message
			if m == nil || strconv.FormatInt(m.Chat.ID, 10) != t.Chat || !strings.HasPrefix(m.Text, "/") {
				continue
			}
			f := strings.Fields(m.Text)
			cmd := strings.ToLower(strings.TrimPrefix(f[0], "/"))
			if i := strings.IndexByte(cmd, '@'); i >= 0 {
				cmd = cmd[:i] // /status@имя_бота в группах
			}
			go func(cmd string, args []string) {
				if ans := h(ctx, cmd, args); ans != "" {
					sc, cancel := context.WithTimeout(ctx, 40*time.Second)
					defer cancel()
					if err := t.send(sc, ans); err != nil {
						logf("бот: ответ не ушёл: %v", err)
					}
				}
			}(cmd, f[1:])
		}
	}
}
