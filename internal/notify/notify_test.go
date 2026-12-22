package notify

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"testing"
	"time"
)

type fake func(method string, form url.Values) string

func (f fake) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(b))
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(f(path.Base(r.URL.Path), form)))}, nil
}

func TestServe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	sent := map[string]url.Values{}
	polls := 0
	tg := &Telegram{Token: "t", Chat: "7", clients: []*http.Client{{Transport: fake(func(m string, form url.Values) string {
		mu.Lock()
		defer mu.Unlock()
		if m != "getUpdates" {
			sent[m] = form
			if sent["editMessageText"] != nil && sent["sendMessage"] != nil {
				cancel()
			}
			return `{"ok":true,"result":true}`
		}
		polls++
		if polls > 1 {
			time.Sleep(20 * time.Millisecond)
			return `{"ok":true,"result":[]}`
		}
		return `{"ok":true,"result":[
			{"update_id":1,"message":{"message_id":1,"text":"https://bad.com","chat":{"id":8}}},
			{"update_id":2,"callback_query":{"id":"x","data":"bad","message":{"message_id":2,"chat":{"id":8}}}},
			{"update_id":3,"message":{"message_id":3,"text":"https://a.com","chat":{"id":7}}},
			{"update_id":4,"callback_query":{"id":"q","data":"go","message":{"message_id":55,"chat":{"id":7}}}}]}`
	})}}}
	var got []string
	tg.Serve(ctx, nil, func(_ context.Context, cmd string, args []string) Reply {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, cmd+" "+args[0])
		return Reply{Text: "ok", Buttons: [][]Button{{{Text: "A", Data: "d"}}}}
	}, t.Logf)
	mu.Lock()
	defer mu.Unlock()
	if s := strings.Join(got, "|"); len(got) != 2 || strings.Contains(s, "bad") {
		t.Fatal("чужой чат должен молча игнорироваться:", s)
	}
	if e := sent["editMessageText"]; e.Get("message_id") != "55" || e.Get("reply_markup") != `{"inline_keyboard":[[{"text":"A","callback_data":"d"}]]}` {
		t.Fatal(e)
	}
	if sent["answerCallbackQuery"].Get("callback_query_id") != "q" {
		t.Fatal(sent)
	}
}
