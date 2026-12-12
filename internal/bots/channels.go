package bots

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/storage"
)

func (s *Service) Webhook(ctx context.Context, id string, h http.Header, raw []byte) (string, error) {
	b, ok := s.config.Bots[id]
	if !ok || b.Platform == "api" {
		return "", storage.ErrNotFound
	}
	sec, e := secret(b.SecretFile)
	if e != nil {
		return "", e
	}
	var key, text, sender string
	var remote remoteFile
	switch b.Platform {
	case "telegram":
		if !hmac.Equal([]byte(sec), []byte(h.Get("X-Telegram-Bot-Api-Secret-Token"))) {
			return "", storage.ErrUnauthorized
		}
		var u struct {
			ID      *int64 `json:"update_id"`
			Message struct {
				From struct {
					ID  int64
					Bot bool `json:"is_bot"`
				}
				Chat struct {
					ID   int64
					Type string
				}
				Text, Caption                 string
				Photo                         []remoteFile
				Video, Audio, Voice, Document remoteFile
			}
		}
		if json.Unmarshal(raw, &u) != nil || u.ID == nil {
			return "", operations.ErrInvalid
		}
		msg := u.Message
		if msg.From.Bot || msg.From.ID == 0 || strconv.FormatInt(msg.Chat.ID, 10) != b.Room || b.Group != (msg.Chat.Type == "group" || msg.Chat.Type == "supergroup") {
			return "", ErrIgnored
		}
		key = strconv.FormatInt(*u.ID, 10)
		text = msg.Text
		if text == "" && b.ReceiveMedia {
			for _, f := range []remoteFile{msg.Document, msg.Video, msg.Audio, msg.Voice} {
				if f.ID != "" {
					remote = f
					break
				}
			}
			if len(msg.Photo) > 0 {
				remote = msg.Photo[len(msg.Photo)-1]
				remote.MIME = "image/jpeg"
			}
			if remote.ID != "" && remote.Size <= mediaLimit {
				text = msg.Caption
			} else {
				return "", ErrIgnored
			}
		}
		if text == "" && remote.ID == "" {
			return "", ErrIgnored
		}
		sender = strconv.FormatInt(msg.From.ID, 10)
	case "slack":
		ts := h.Get("X-Slack-Request-Timestamp")
		stamp, e := strconv.ParseInt(ts, 10, 64)
		now := time.Now().Unix()
		if e != nil || stamp < now-300 || stamp > now+300 {
			return "", storage.ErrUnauthorized
		}
		mac := hmac.New(sha256.New, []byte(sec))
		mac.Write([]byte("v0:" + ts + ":"))
		mac.Write(raw)
		if !hmac.Equal([]byte("v0="+hex.EncodeToString(mac.Sum(nil))), []byte(h.Get("X-Slack-Signature"))) {
			return "", storage.ErrUnauthorized
		}
		var u struct {
			Type, Challenge string
			Team            string `json:"team_id"`
			ID              string `json:"event_id"`
			Event           struct {
				Type, User, Channel, Text, Subtype string
				Bot                                string `json:"bot_id"`
				Kind                               string `json:"channel_type"`
			}
		}
		if json.Unmarshal(raw, &u) != nil {
			return "", operations.ErrInvalid
		}
		if u.Type == "url_verification" && u.Challenge != "" {
			return u.Challenge, nil
		}
		msg := u.Event
		if u.Team != b.Team || msg.Channel != b.Room || msg.Bot != "" || msg.Subtype != "" || b.Group && msg.Type != "app_mention" || !b.Group && (msg.Type != "message" || msg.Kind != "im") {
			return "", ErrIgnored
		}
		key = u.ID
		text = msg.Text
		sender = msg.User
	default:
		return "", storage.ErrUnauthorized
	}
	if b.Group {
		if !strings.Contains(" "+strings.Join(strings.Fields(text), " ")+" ", " "+b.Mention+" ") {
			return "", ErrIgnored
		}
		text = strings.ReplaceAll(text, b.Mention, "")
	}
	if remote.ID != "" && strings.TrimSpace(text) == "" {
		text = mediaQuestion
	}
	return "", s.incoming(ctx, id, b, key, sender, text, "", remote)
}

var errProvider = errors.New("provider request failed")

func (s *Service) post(ctx context.Context, endpoint string, h map[string]string, body, output any) error {
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(operations.Encode(body)))
	if e != nil {
		return errProvider
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range h {
		req.Header.Set(k, v)
	}
	res, e := s.client.Do(req)
	if e != nil {
		return errProvider
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(output) != nil {
		return errProvider
	}
	return nil
}

func (s *Service) send(ctx context.Context, b Binding, text string, m conversation) error {
	if b.Platform != "telegram" && b.Platform != "slack" {
		return s.deliver(ctx, b, m, text)
	}
	token, e := secret(b.TokenFile)
	if e != nil {
		return e
	}
	var out struct{ OK bool }
	if b.Platform == "telegram" {
		e = s.post(ctx, "https://api.telegram.org/bot"+token+"/sendMessage", nil, map[string]any{"chat_id": b.Room, "text": text, "link_preview_options": map[string]bool{"is_disabled": true}}, &out)
	} else {
		e = s.post(ctx, "https://slack.com/api/chat.postMessage", map[string]string{"Authorization": "Bearer " + token}, map[string]any{"channel": b.Room, "text": text, "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}, &out)
	}
	if e != nil || !out.OK {
		return errProvider
	}
	return nil
}
