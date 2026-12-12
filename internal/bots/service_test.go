package bots

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/internal/storage"
	"github.com/agent-continuity/agent-continuity-master/internal/storage/memory"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

type intercept func(*http.Request) (*http.Response, error)

func (f intercept) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(s string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s))}, nil
}

func botStore(t *testing.T) *memory.Store {
	t.Helper()
	ctx := context.Background()
	s := memory.New()
	if e := s.CreateAccount(ctx, protocol.Account{ID: "owner"}); e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"task", "other"} {
		if e := s.CreateTask(ctx, protocol.Task{ID: id, AccountID: "owner", OrganizationID: "org"}); e != nil {
			t.Fatal(e)
		}
	}
	return s
}

func TestBotQuotaIsolationAndReplay(t *testing.T) {
	ctx := context.Background()
	repo := botStore(t)
	s, e := New(repo, `{"demo_enabled":true}`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Submit(ctx, "group", "owner", "task", "m", "hello"); e != plans.ErrBot {
		t.Fatal("group", e)
	}
	if _, e = s.Submit(ctx, "assistant", "guest", "task", "m", "hello"); e != storage.ErrUnauthorized {
		t.Fatal("owner", e)
	}
	for i := 0; i < 3; i++ {
		k := strconv.Itoa(i)
		turn, e := s.Submit(ctx, "companion", "owner", "task", k, k)
		if e != nil {
			t.Fatal(e)
		}
		if e = s.Tick(ctx); e != nil {
			t.Fatal(e)
		}
		result, e := s.Get(ctx, "owner", "task", turn.ID)
		if e != nil || result.Reply == "" || result.Status != "completed" {
			t.Fatal(result, e)
		}
		if _, e = s.Get(ctx, "owner", "other", turn.ID); e != storage.ErrNotFound {
			t.Fatal("cross-task leak")
		}
	}
	if _, e = s.Submit(ctx, "companion", "owner", "task", "0", "0"); e != nil {
		t.Fatal("replay", e)
	}
	if _, e = s.Submit(ctx, "companion", "owner", "task", "0", "conflict"); e != operations.ErrConflict {
		t.Fatal(e)
	}
	if _, e = s.Submit(ctx, "assistant", "owner", "other", "4", "msg"); e != plans.ErrReplies {
		t.Fatal("tenant quota", e)
	}
	history, e := History(ctx, repo, "task", "companion", roomKey(Binding{Platform: "api"}), 10)
	if e != nil || len(history) != 3 || history[0].Text != "0" || history[2].Text != "2" {
		t.Fatal(history, e)
	}
	if empty, _ := History(ctx, repo, "task", "assistant", "other", 10); len(empty) > 0 {
		t.Fatal("room leak")
	}
}

func TestSocialAndModelAdapters(t *testing.T) {
	ctx := context.Background()
	store := botStore(t)
	cred := filepath.Join(t.TempDir(), "credential")
	const key = "example-local-not-production"
	if e := os.WriteFile(cred, []byte(key), 0600); e != nil {
		t.Fatal(e)
	}
	c := config{Live: true, Models: map[string]Model{
		"basic":      {Driver: "openai", URL: "https://test.invalid/v1/chat/completions", Name: "model-x", TokenFile: cred},
		"specialist": {Driver: "anthropic", URL: "https://test.invalid/v1/messages", Name: "model-y", TokenFile: cred}},
		Bots: map[string]Binding{
			"tg": {Platform: "telegram", Task: "task", Owner: "owner", Room: "-8", Group: true, Mention: "@helper", Role: "assistant", Model: "basic", SecretFile: cred, TokenFile: cred},
			"sl": {Platform: "slack", Task: "other", Owner: "owner", Team: "T", Room: "C", Group: true, Mention: "<@U>", Role: "expert", Domain: "architecture", Model: "specialist", SecretFile: cred, TokenFile: cred}}}
	s, e := New(store, string(operations.Encode(c)))
	if e != nil {
		t.Fatal(e)
	}
	routes, err := s.Routes(ctx, "finance", "org")
	if err != nil || !s.Live() || len(routes) != 2 || !routes.Supports(plans.Demo().Offers[8].Benefits) || routes.Supports(plans.DefaultFree()) {
		t.Fatal("missing tenant routes", err)
	}
	for _, org := range []string{"", "different"} {
		if other, err := s.Routes(ctx, "owner", org); err != nil || len(other) != 0 {
			t.Fatal("cross-scope offers", err)
		}
	}
	calls := map[string]int{}
	down := false
	s.client.Transport = intercept(func(r *http.Request) (*http.Response, error) {
		calls[r.URL.Host]++
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("body")
		}
		switch r.URL.Host {
		case "test.invalid":
			if down {
				return nil, errors.New("offline")
			}
			if r.URL.Path == "/v1/messages" {
				if r.Header.Get("x-api-key") != key || body["model"] != "model-y" || !strings.Contains(body["system"].(string), "architecture") {
					t.Fatal("anthropic")
				}
				return response(`{"content":[{"type":"text","text":"review"}]}`)
			}
			if r.Header.Get("Authorization") != "Bearer "+key || body["model"] != "model-x" {
				t.Fatal("openai-compatible")
			}
			return response(`{"choices":[{"message":{"content":"answer"}}]}`)
		case "api.telegram.org":
			if body["chat_id"] != "-8" || body["text"] != "answer" {
				t.Fatal(body)
			}
		case "slack.com":
			if body["channel"] != "C" || body["text"] != "review" {
				t.Fatal(body)
			}
		default:
			t.Fatal("unexpected host")
		}
		return response(`{"ok":true}`)
	})
	raw := []byte(`{"update_id":12,"message":{"chat":{"id":-8,"type":"supergroup"},"from":{"id":20},"text":"@helper hi"}}`)
	h := http.Header{}
	if _, e = s.Webhook(ctx, "tg", h, raw); e != storage.ErrUnauthorized {
		t.Fatal("missing token")
	}
	h.Set("X-Telegram-Bot-Api-Secret-Token", key)
	if _, e = s.Webhook(ctx, "tg", h, raw); e != plans.ErrBot {
		t.Fatal("unpaid", e)
	}
	f := plans.DefaultFree()
	f.Group = true
	f.Roles = append(f.Roles, "expert")
	f.Models = append(f.Models, "specialist")
	store.ConfigurePlans(ctx, plans.Policy{Free: f})
	if _, e = s.Webhook(ctx, "tg", h, []byte(strings.Replace(string(raw), "@helper", "other", 1))); e != ErrIgnored {
		t.Fatal("not mentioned", e)
	}
	for range 2 {
		if _, e = s.Webhook(ctx, "tg", h, raw); e != nil {
			t.Fatal(e)
		}
	}
	sl := []byte(`{"team_id":"T","event_id":"s1","event":{"type":"app_mention","user":"A","channel":"C","text":"<@U> explain"}}`)
	sign := func(ts string) {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte("v0:" + ts + ":"))
		mac.Write(sl)
		h.Set("X-Slack-Request-Timestamp", ts)
		h.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
	}
	sign("100")
	if _, e = s.Webhook(ctx, "sl", h, sl); e != storage.ErrUnauthorized {
		t.Fatal("stale")
	}
	sign(strconv.FormatInt(time.Now().Unix(), 10))
	if _, e = s.Webhook(ctx, "sl", h, sl); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	if calls["test.invalid"] != 2 || calls["slack.com"] != 1 || calls["api.telegram.org"] != 1 {
		t.Fatal(calls)
	}
	down = true
	if _, e = s.Webhook(ctx, "tg", h, []byte(strings.Replace(string(raw), "12", "13", 1))); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	if v, _ := store.PlanStatus(ctx, "owner", "org"); v.Replies != 2 {
		t.Fatalf("unreturned reply allowance %+v", v)
	}
	if calls["api.telegram.org"] != 1 {
		t.Fatal("delivered after failure")
	}
}

func TestFailClosed(t *testing.T) {
	for _, raw := range []string{`{}`, `{"demo_enabled":true,"allow_live":true}`, `{"demo_enabled":true,"bots":{"unsafe":{}}}`, `{"allow_live":true}`, `{"allow_live":true,"bots":{"id":{}},"models":{"basic":{"url":"http://test.invalid"}}}`} {
		if _, e := New(nil, raw); !errors.Is(e, ErrConfig) {
			t.Fatal(raw, e)
		}
	}
	if s, e := New(nil, ""); s != nil || e != nil {
		t.Fatal("enabled by default")
	}
}
