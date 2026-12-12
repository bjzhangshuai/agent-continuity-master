package bots

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/storage"
)

var graphVersion = regexp.MustCompile("^v[0-9]{1,3}\\.[0-9]+$")

func validChannel(b Binding) bool {
	if b.Room == "" || b.Room == "." || b.Room == ".." || strings.ContainsAny(b.Room, "/\\?#") || b.Group && b.Mention == "" {
		return false
	}
	switch b.Platform {
	case "telegram", "line":
		return true
	case "slack":
		return b.Team != ""
	case "discord":
		return b.AppID != ""
	case "qq", "dingtalk":
		return b.AppID != ""
	case "feishu":
		_, e := secret(b.VerifyFile)
		return e == nil && b.AppID != ""
	case "wechat", "wecom":
		k, e := secret(b.AESFile)
		key, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(k, "="))
		return !b.Group && b.AppID != "" && e == nil && err == nil && len(key) == 32 && (b.Platform != "wecom" || b.AgentID != "")
	case "messenger", "whatsapp":
		_, e := secret(b.VerifyFile)
		return e == nil && !b.Group && b.AppID != "" && graphVersion.MatchString(b.GraphVersion)
	case "teams":
		u, e := url.Parse(b.ServiceURL)
		return b.AppID != "" && b.Team != "" && e == nil && u.Scheme == "https" && u.Host == "smba.trafficmanager.net" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
	}
	return false
}
func fresh(stamp string, millis bool) bool {
	n, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return false
	}
	if millis {
		n /= 1000
	}
	now := time.Now().Unix()
	return n >= now-300 && n <= now+300
}
func mac256(key string, data []byte) []byte {
	m := hmac.New(sha256.New, []byte(key))
	m.Write(data)
	return m.Sum(nil)
}
func equal(a, b string) bool { return a != "" && hmac.Equal([]byte(a), []byte(b)) }

type socialEvent struct {
	media                          remoteFile
	key, sender, room, text, reply string
	group, mentioned               bool
}

func (s *Service) Hook(ctx context.Context, id, method string, h http.Header, q url.Values, raw []byte) (any, error) {
	b, ok := s.config.Bots[id]
	if !ok || b.Platform == "api" {
		return nil, storage.ErrNotFound
	}
	var k string
	var e error
	if b.Platform != "teams" {
		k, e = secret(b.SecretFile)
		if e != nil {
			return nil, e
		}
	}
	denied := storage.ErrUnauthorized
	invalid := operations.ErrInvalid
	if method == "GET" {
		switch b.Platform {
		case "wechat", "wecom":
			return verifyWeChat(b, k, q)
		case "messenger", "whatsapp":
			v, e := secret(b.VerifyFile)
			if e != nil || !equal(v, q.Get("hub.verify_token")) || q.Get("hub.mode") != "subscribe" {
				return nil, denied
			}
			return q.Get("hub.challenge"), nil
		}
		return nil, denied
	}
	if b.Platform == "telegram" || b.Platform == "slack" {
		challenge, e := s.Webhook(ctx, id, h, raw)
		if e != nil {
			return nil, e
		}
		if challenge != "" {
			return object{"challenge": challenge}, nil
		}
		return object{"accepted": true}, nil
	}
	var events []socialEvent
	var response any = object{"ok": true}
	switch b.Platform {
	case "wechat", "wecom":
		event, err := wechatMessage(b, k, q, raw)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
		response = "success"
	case "line":
		if !equal(h.Get("X-Line-Signature"), base64.StdEncoding.EncodeToString(mac256(k, raw))) {
			return nil, denied
		}
		var u struct {
			Destination string
			Events      []struct {
				Type, WebhookEventID string
				Source               struct{ Type, UserID, GroupID, RoomID string }
				Message              struct{ ID, Type, Text string }
			}
		}
		if json.Unmarshal(raw, &u) != nil {
			return nil, invalid
		}
		if b.AppID != "" && u.Destination != b.AppID {
			return nil, denied
		}
		for _, v := range u.Events {
			if v.Type != "message" {
				continue
			}
			var remote remoteFile
			if v.Message.Type != "text" {
				// A bare media event lacks a group mention.
				if !b.ReceiveMedia || v.Source.Type != "user" || v.Message.ID == "" {
					continue
				}
				switch v.Message.Type {
				case "image", "audio", "video", "file":
				default:
					continue
				}
				remote.ID = v.Message.ID
				v.Message.Text = mediaQuestion
			}
			from := v.Source
			room := from.UserID
			if from.Type == "group" {
				room = from.GroupID
			} else if from.Type == "room" {
				room = from.RoomID
			}
			events = append(events, socialEvent{key: v.WebhookEventID, media: remote, sender: from.UserID, room: room, group: from.Type != "user", text: v.Message.Text})
		}
	case "messenger", "whatsapp":
		if !equal(h.Get("X-Hub-Signature-256"), "sha256="+hex.EncodeToString(mac256(k, raw))) {
			return nil, denied
		}
		var u struct {
			Entry []struct {
				ID        string
				Messaging []struct {
					Sender  struct{ ID string }
					Message struct {
						Mid, Text string
						Echo      bool `json:"is_echo"`
					}
				}
				Changes []struct {
					Value struct {
						Metadata struct {
							Phone string `json:"phone_number_id"`
						}
						Messages []struct {
							ID, From, Type string
							Text           struct{ Body string }
						}
					}
				}
			}
		}
		if json.Unmarshal(raw, &u) != nil {
			return nil, invalid
		}
		for _, entry := range u.Entry {
			if b.Platform == "messenger" && entry.ID == b.AppID {
				for _, v := range entry.Messaging {
					if !v.Message.Echo {
						events = append(events, socialEvent{key: v.Message.Mid, sender: v.Sender.ID, room: v.Sender.ID, text: v.Message.Text})
					}
				}
			}
			if b.Platform == "whatsapp" {
				for _, v := range entry.Changes {
					if v.Value.Metadata.Phone != b.AppID {
						continue
					}
					for _, msg := range v.Value.Messages {
						if msg.Type == "text" {
							events = append(events, socialEvent{key: msg.ID, sender: msg.From, room: msg.From, text: msg.Text.Body})
						}
					}
				}
			}
		}
	case "dingtalk":
		ts := h.Get("Timestamp")
		if !fresh(ts, true) || !equal(h.Get("Sign"), base64.StdEncoding.EncodeToString(mac256(k, []byte(ts+"\n"+k)))) {
			return nil, denied
		}
		var v struct {
			MsgID, RobotCode, Msgtype, SenderID, SenderStaffID, ConversationID, ConversationType string
			IsInAtList                                                                           bool
			Text                                                                                 struct{ Content string }
		}
		if json.Unmarshal(raw, &v) != nil {
			return nil, invalid
		}
		if v.RobotCode != b.AppID || v.Msgtype != "text" {
			return nil, ErrIgnored
		}
		room := v.ConversationID
		group := v.ConversationType == "2"
		if !group {
			room = v.SenderStaffID
		}
		events = append(events, socialEvent{key: v.MsgID, room: room, sender: v.SenderID, group: group, mentioned: v.IsInAtList, text: v.Text.Content})
	case "feishu":
		ev, ch, err := feishuEvent(b, k, h, raw)
		if err != nil {
			return nil, err
		}
		if ch != "" {
			return object{"challenge": ch}, nil
		}
		events = append(events, ev)
		response = object{"code": 0}
	case "qq":
		var u struct {
			Op int
			T  string
			D  struct {
				Plain       string `json:"plain_token"`
				EventTS     string `json:"event_ts"`
				ID, Content string
				Group       string `json:"group_openid"`
				Author      struct {
					ID     string
					OpenID string `json:"user_openid"`
					Member string `json:"member_openid"`
					Bot    bool
				}
			}
		}
		if json.Unmarshal(raw, &u) != nil {
			return nil, invalid
		}
		priv := ed25519.NewKeyFromSeed([]byte(strings.Repeat(k, 2))[:32])
		if u.Op == 13 {
			if u.D.Plain == "" || !fresh(u.D.EventTS, false) {
				return nil, denied
			}
			return object{"plain_token": u.D.Plain, "signature": hex.EncodeToString(ed25519.Sign(priv, []byte(u.D.EventTS+u.D.Plain)))}, nil
		}
		ts := h.Get("X-Signature-Timestamp")
		sig, _ := hex.DecodeString(h.Get("X-Signature-Ed25519"))
		if !fresh(ts, false) || !ed25519.Verify(priv.Public().(ed25519.PublicKey), append([]byte(ts), raw...), sig) {
			return nil, denied
		}
		if u.D.Author.Bot || u.T != "GROUP_AT_MESSAGE_CREATE" && u.T != "C2C_MESSAGE_CREATE" {
			return nil, ErrIgnored
		}
		group := u.T == "GROUP_AT_MESSAGE_CREATE"
		sender := u.D.Author.OpenID
		if group {
			sender = u.D.Author.Member
		}
		if sender == "" {
			sender = u.D.Author.ID
		}
		room := sender
		if group {
			room = u.D.Group
		}
		events = append(events, socialEvent{key: u.D.ID, sender: sender, room: room, text: u.D.Content, group: group, mentioned: group})
		response = object{"op": 12, "d": 0}
	case "discord":
		pub, err := hex.DecodeString(k)
		ts := h.Get("X-Signature-Timestamp")
		sig, _ := hex.DecodeString(h.Get("X-Signature-Ed25519"))
		if err != nil || len(pub) != ed25519.PublicKeySize || !fresh(ts, false) || !ed25519.Verify(ed25519.PublicKey(pub), append([]byte(ts), raw...), sig) {
			return nil, denied
		}
		var u struct {
			ID, Token string
			App       string `json:"application_id"`
			Channel   string `json:"channel_id"`
			Guild     string `json:"guild_id"`
			Type      int
			User      struct{ ID string }
			Member    struct{ User struct{ ID string } }
			Data      struct {
				Name    string
				Options []struct{ Value string }
			}
		}
		if json.Unmarshal(raw, &u) != nil || u.App != b.AppID {
			return nil, invalid
		}
		if u.Type == 1 {
			return object{"type": 1}, nil
		}
		if u.Type != 2 || len(u.Data.Options) == 0 || u.Token == "" || b.Group && u.Data.Name != strings.TrimPrefix(b.Mention, "/") {
			return nil, ErrIgnored
		}
		sender := u.User.ID
		if sender == "" {
			sender = u.Member.User.ID
		}
		key, e := secret(b.TokenFile)
		if e != nil {
			return nil, e
		}
		sealed, e := sealToken(key, u.ID, u.Token)
		if e != nil {
			return nil, e
		}
		events = append(events, socialEvent{key: u.ID, sender: sender, room: u.Channel, text: u.Data.Options[0].Value, reply: sealed, group: u.Guild != "", mentioned: true})
		response = object{"type": 5}
	case "teams":
		ev, e := s.teamsEvent(ctx, b, h, raw)
		if e != nil {
			return nil, e
		}
		events = append(events, ev)
	default:
		return nil, denied
	}
	for _, ev := range events {
		if ev.room != b.Room || ev.group != b.Group || ev.sender == "" || ev.key == "" || strings.TrimSpace(ev.text) == "" {
			continue
		}
		if ev.group {
			if !ev.mentioned && !strings.Contains(" "+strings.Join(strings.Fields(ev.text), " ")+" ", " "+b.Mention+" ") {
				continue
			}
			ev.text = strings.TrimSpace(strings.ReplaceAll(ev.text, b.Mention, ""))
		}
		if ev.text == "" {
			continue
		}
		if e := s.incoming(ctx, id, b, ev.key, ev.sender, ev.text, ev.reply, ev.media); e != nil {
			return nil, e
		}
	}
	return response, nil
}
