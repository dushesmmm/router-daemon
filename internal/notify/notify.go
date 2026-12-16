// Package notify шлёт сообщения в Telegram-бота (если настроен).
package notify

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Telegram – бот и чат.
type Telegram struct {
	Token, Chat string
	HTTP        *http.Client
}

// New возвращает nil, если бот не настроен.
func New(token, chat string) *Telegram {
	if token == "" || chat == "" {
		return nil
	}
	return &Telegram{Token: token, Chat: chat, HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// Send отправляет текст; ошибки не роняют вызывающего.
func (t *Telegram) Send(text string) error {
	if t == nil {
		return nil
	}
	if len(text) > 3900 {
		text = text[:3900] + "…"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	form := url.Values{"chat_id": {t.Chat}, "text": {"ztune: " + text}, "disable_web_page_preview": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.telegram.org/bot"+t.Token+"/sendMessage", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
