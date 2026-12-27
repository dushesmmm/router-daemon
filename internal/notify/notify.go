// Package notify – Telegram-бот: уведомления и команды (если настроен).
//
// С роутера api.telegram.org напрямую часто не открывается (провайдер режет IP Telegram),
// поэтому запросы идут сначала через прокси VPN-подсети, если он есть, потом напрямую
// через первый ответивший адрес Telegram (direct.go).
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
			t.clients = append(t.clients, &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u),
				TLSHandshakeTimeout: dialTimeout, IdleConnTimeout: 60 * time.Second}})
		}
	}
	t.clients = append(t.clients, directClient(&net.Dialer{}, directEndpoints, nil))
	return t
}

// shortCall - сколько ждать один путь. На getUpdates не действует: он сам держит соединение 50 с.
var shortCall = 15 * time.Second

// apiError - Telegram ответил отказом: путь рабочий, другой не поможет.
type apiError struct{ method, text string }

func (e *apiError) Error() string { return e.method + ": " + e.text }

// call – метод Bot API; перебирает пути, начиная с последнего удачного.
func (t *Telegram) call(ctx context.Context, method string, form url.Values, out any) error {
	var last error
	start := int(t.good.Load())
	for i := range t.clients {
		k := (start + i) % len(t.clients)
		c, cancel := ctx, context.CancelFunc(func() {})
		if method != "getUpdates" {
			c, cancel = context.WithTimeout(ctx, shortCall)
		}
		err := t.callVia(c, t.clients[k], method, form, out)
		cancel()
		var ae *apiError
		if err == nil || errors.As(err, &ae) {
			t.good.Store(int32(k))
			return err
		}
		last = err
		// время вышло на этом пути: следующий вызов начнёт с другого
		t.good.Store(int32((k + 1) % len(t.clients)))
		if ctx.Err() != nil {
			break
		}
	}
	return last
}

func (t *Telegram) callVia(ctx context.Context, cl *http.Client, method string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://"+apiHost+"/bot"+t.Token+"/"+method, strings.NewReader(form.Encode()))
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
		return &apiError{method, r.Description}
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
	return t.reply(ctx, Reply{Text: text}, 0)
}

// Button - кнопка под сообщением. Data возвращается в Handler, Telegram пускает не больше 64 байт.
type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data,omitempty"`
	URL  string `json:"url,omitempty"` // вместо Data: открыть ссылку
}

// Reply - ответ бота. Buttons - ряды кнопок.
type Reply struct {
	Text    string
	Buttons [][]Button
}

// Text - ответ без кнопок.
func Text(s string) Reply { return Reply{Text: s} }

// reply шлёт сообщение, а если edit не 0, правит уже отправленное (после нажатия кнопки).
func (t *Telegram) reply(ctx context.Context, r Reply, edit int) error {
	text := r.Text
	if x := []rune(text); len(x) > 3900 {
		text = string(x[:3900]) + "…"
	}
	form := url.Values{"chat_id": {t.Chat}, "text": {text}, "disable_web_page_preview": {"true"}}
	if len(r.Buttons) > 0 {
		b, err := json.Marshal(map[string]any{"inline_keyboard": r.Buttons})
		if err != nil {
			return err
		}
		form.Set("reply_markup", string(b))
	}
	if edit == 0 {
		return t.call(ctx, "sendMessage", form, nil)
	}
	form.Set("message_id", strconv.Itoa(edit))
	err := t.call(ctx, "editMessageText", form, nil)
	if err != nil && strings.Contains(err.Error(), "not modified") {
		return nil // нажали ту же кнопку ещё раз
	}
	return err
}

// Command – команда бота для меню Telegram.
type Command struct{ Name, Help string }

// Вместо команды Handler получает TextCmd на обычный текст (args - слова) и ButtonCmd на кнопку (args[0] - Data).
// Пробел в начале не даёт прислать их руками как команду.
const (
	TextCmd   = " text"
	ButtonCmd = " button"
)

// Handler отвечает на команду (без «/»). Пустой ответ – не отвечать.
type Handler func(ctx context.Context, cmd string, args []string) Reply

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
	run := func(cmd string, args []string, edit int) {
		r := h(ctx, cmd, args)
		if r.Text == "" {
			return
		}
		sc, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		if err := t.reply(sc, r, edit); err != nil {
			logf("бот: ответ не ушёл: %v", err)
		}
	}
	type message struct {
		ID   int    `json:"message_id"`
		Text string `json:"text"`
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
	}
	for ctx.Err() == nil {
		if !menuSet {
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			menuSet = t.call(c, "setMyCommands", url.Values{"commands": {string(mb)}}, nil) == nil
			cancel()
		}
		var ups []struct {
			UpdateID int      `json:"update_id"`
			Message  *message `json:"message"`
			Callback *struct {
				ID      string   `json:"id"`
				Data    string   `json:"data"`
				Message *message `json:"message"`
			} `json:"callback_query"`
		}
		c, cancel := context.WithTimeout(ctx, 70*time.Second)
		err := t.call(c, "getUpdates", url.Values{"offset": {strconv.Itoa(offset)}, "timeout": {"50"},
			"allowed_updates": {`["message","callback_query"]`}}, &ups)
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
			if q := u.Callback; q != nil {
				if q.Message == nil || strconv.FormatInt(q.Message.Chat.ID, 10) != t.Chat {
					continue
				}
				go func() {
					c, cancel := context.WithTimeout(ctx, 20*time.Second)
					_ = t.call(c, "answerCallbackQuery", url.Values{"callback_query_id": {q.ID}, "text": {"Секунду"}}, nil)
					cancel()
					run(ButtonCmd, []string{q.Data}, q.Message.ID)
				}()
				continue
			}
			m := u.Message
			if m == nil || strconv.FormatInt(m.Chat.ID, 10) != t.Chat {
				continue
			}
			f := strings.Fields(m.Text)
			if len(f) == 0 {
				continue
			}
			if !strings.HasPrefix(m.Text, "/") {
				if m.Chat.ID > 0 { // в группе обычные разговоры не трогаем
					go run(TextCmd, f, 0)
				}
				continue
			}
			cmd := strings.ToLower(strings.TrimPrefix(f[0], "/"))
			if i := strings.IndexByte(cmd, '@'); i >= 0 {
				cmd = cmd[:i] // /status@имя_бота в группах
			}
			go run(cmd, f[1:], 0)
		}
	}
}
