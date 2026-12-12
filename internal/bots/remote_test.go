package bots

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSocialMedia(t *testing.T) {
	ctx := t.Context()
	s, _ := demo(t)
	key := "media-adapter-local-test"
	cred := keyFile(t, key)
	s.config.Demo = false
	b := Binding{Platform: "telegram", Room: "23", ReceiveMedia: true, TokenFile: cred, SecretFile: cred, Role: "assistant", Model: "basic", Task: "task", Owner: "owner"}
	s.config.Bots["tg"] = b
	b.Platform = "line"
	s.config.Bots["line"] = b
	var sent int
	s.client.Transport = intercept(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "api.telegram.org/bot" + key + "/getFile":
			return response(`{"ok":true,"result":{"file_path":"photos/photo.jpg"}}`)
		case "api.telegram.org/file/bot" + key + "/photos/photo.jpg":
			if r.Method != "GET" {
				t.Fatal("method")
			}
			return response("photo")
		case "api-data.line.me/v2/bot/message/41/content":
			if r.Header.Get("Authorization") != "Bearer "+key {
				t.Fatal("missing token")
			}
			res, _ := response("audio")
			res.Header = http.Header{"Content-Type": {"audio/mp4"}}
			return res, nil
		case "api.telegram.org/bot" + key + "/sendMessage", "api.line.me/v2/bot/message/push":
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), []string{"[image", "[audio"}[sent]) {
				t.Fatal(string(raw))
			}
			sent++
			return response(`{"ok":true}`)
		default:
			t.Fatal("unexpected host")
		}
		return nil, errProvider
	})
	raw := []byte(`{"update_id":3,"message":{"from":{"id":23},"chat":{"id":23,"type":"private"},"photo":[{"file_id":"A"}]}}`)
	h := http.Header{}
	h.Set("X-Telegram-Bot-Api-Secret-Token", key)
	if _, e := s.Hook(ctx, "tg", "POST", h, nil, raw); e != nil {
		t.Fatal(e)
	}
	if e := s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	raw = []byte(`{"events":[{"type":"message","webhookEventId":"01","source":{"type":"user","userId":"23"},"message":{"type":"audio","id":"41"}}]}`)
	h.Set("X-Line-Signature", base64.StdEncoding.EncodeToString(mac256(key, raw)))
	if _, e := s.Hook(ctx, "line", "POST", h, nil, raw); e != nil {
		t.Fatal(e)
	}
	if e := s.Tick(ctx); e != nil || sent != 2 {
		t.Fatal(e, sent)
	}
	for _, f := range []remoteFile{{ID: "../x"}, {ID: "42", Size: mediaLimit + 1}, {ID: ".."}} {
		if _, err := s.fetchMedia(ctx, b, f); err == nil {
			t.Fatal("unsafe media")
		}
	}
	s.client.Transport = intercept(func(r *http.Request) (*http.Response, error) {
		res, _ := response("data")
		res.ContentLength = mediaLimit + 1
		return res, nil
	})
	if _, err := s.fetchMedia(ctx, b, remoteFile{ID: "42"}); err == nil {
		t.Fatal("oversized fetch")
	}
}
