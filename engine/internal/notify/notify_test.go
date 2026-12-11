package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BioHazard786/warpdock/engine/internal/secrets"
)

type received struct {
	mu   sync.Mutex
	reqs []*http.Request
	body []string
}

func (r *received) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.reqs, r.body = append(r.reqs, req), append(r.body, string(b))
		r.mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSend(t *testing.T) {
	box := secrets.New("test-key")
	seal := func(v any) string {
		b, _ := json.Marshal(v)
		s, _ := box.Seal(string(b))
		return s
	}
	var got received
	srv := got.server(t)
	s := &Sender{Secrets: box, HTTP: srv.Client(), TelegramAPI: srv.URL}
	m := Message{Kind: "deploy.rolled-back", Title: "box: web was rolled back", Body: "app is unhealthy", URL: "https://dock.example/x", Timestamp: time.Now()}
	ctx := context.Background()
	for _, ch := range []Channel{
		{Type: "webhook", Secret: seal(map[string]string{"url": srv.URL + "/hook", "signingSecret": "s3"})},
		{Type: "telegram", Config: []byte(`{"chatId":"42"}`), Secret: seal(map[string]string{"botToken": "T"})},
		{Type: "discord", Secret: seal(map[string]string{"webhookUrl": srv.URL + "/discord"})},
		{Type: "ntfy", Config: []byte(`{"server":"` + srv.URL + `","topic":"ops"}`)},
	} {
		if err := s.Send(ctx, ch, m); err != nil {
			t.Fatalf("%s: %v", ch.Type, err)
		}
	}
	hook := got.reqs[0]
	if want := Sign("s3", hook.Header.Get("X-Warpdock-Timestamp"), []byte(got.body[0])); hook.Header.Get("X-Warpdock-Signature") != want ||
		hook.Header.Get("X-Warpdock-Event") != "deploy.rolled-back" || !strings.Contains(got.body[0], `"kind":"deploy.rolled-back"`) {
		t.Errorf("webhook: %v %s", hook.Header, got.body[0])
	}
	if got.reqs[1].URL.Path != "/botT/sendMessage" || !strings.Contains(got.body[1], `"chat_id":"42"`) {
		t.Errorf("telegram: %s %s", got.reqs[1].URL, got.body[1])
	}
	if !strings.Contains(got.body[2], `"username":"Warpdock"`) || got.reqs[3].URL.Path != "/ops" || got.reqs[3].Header.Get("Click") != m.URL {
		t.Errorf("discord, ntfy: %v", got.body)
	}

	for name, ch := range map[string]Channel{
		"no secret":  {Type: "webhook"},
		"bad secret": {Type: "webhook", Secret: "v1:x:y"},
		"no smtp":    {Type: "email", Config: []byte(`{"to":"a@example.com"}`)},
		"unknown":    {Type: "pager"},
	} {
		if err := s.Send(ctx, ch, m); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
}

// A failed send names neither the webhook URL nor a bot token: errors reach the log and the browser.
func TestErrorsHideTheSecret(t *testing.T) {
	box := secrets.New("k")
	for _, c := range []struct{ typ, secret, api string }{
		{"telegram", `{"botToken":"123:SECRET"}`, "http://127.0.0.1:1"},
		{"slack", `{"webhookUrl":"http://127.0.0.1:1/services/SECRET"}`, ""},
		{"discord", `{"webhookUrl":"http://bad host/SECRET"}`, ""},
	} {
		sec, _ := box.Seal(c.secret)
		s := &Sender{Secrets: box, TelegramAPI: c.api}
		err := s.Send(context.Background(), Channel{Type: c.typ, Config: []byte(`{"chatId":"1"}`), Secret: sec}, Message{Kind: "test"})
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v", c.typ, err)
		}
	}
}

// The hub never posts into its own network, whatever a channel says.
func TestPrivateAddressesAreRefused(t *testing.T) {
	var got received
	srv := got.server(t) // listens on 127.0.0.1
	box := secrets.New("k")
	sec, _ := box.Seal(`{"url":"` + srv.URL + `"}`)
	err := (&Sender{Secrets: box}).Send(context.Background(), Channel{Type: "webhook", Secret: sec}, Message{Kind: "test"})
	if err == nil || !strings.Contains(err.Error(), "private") || len(got.reqs) != 0 {
		t.Errorf("reached a loopback webhook: %v", err)
	}
}
