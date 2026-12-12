package bots

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/storage"
)

// Interaction tokens are bearer credentials. Store only an authenticated envelope.
func interactionBox(key string) (cipher.AEAD, error) {
	sum := sha256.Sum256([]byte("discord-interaction\x00" + key))
	block, e := aes.NewCipher(sum[:])
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(block)
}
func sealToken(key, id, raw string) (string, error) {
	box, e := interactionBox(key)
	if e != nil {
		return "", e
	}
	nonce := make([]byte, box.NonceSize())
	if _, e = rand.Read(nonce); e != nil {
		return "", e
	}
	return base64.RawStdEncoding.EncodeToString(box.Seal(nonce, nonce, []byte(raw), []byte(id))), nil
}
func openToken(key, id, raw string) (string, error) {
	box, e := interactionBox(key)
	if e != nil {
		return "", e
	}
	blob, e := base64.RawStdEncoding.DecodeString(raw)
	n := box.NonceSize()
	if e != nil || len(blob) <= n {
		return "", errProvider
	}
	buf, e := box.Open(nil, blob[:n], blob[n:], []byte(id))
	return string(buf), e
}
func decryptCBC(key, iv, body []byte, unit int) ([]byte, error) {
	block, e := aes.NewCipher(key)
	if e != nil || len(iv) != aes.BlockSize || len(body) < aes.BlockSize || len(body)%aes.BlockSize != 0 {
		return nil, storage.ErrUnauthorized
	}
	plain := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, body)
	n := int(plain[len(plain)-1])
	if n == 0 || n > unit || n > len(plain) || !bytes.Equal(plain[len(plain)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
		return nil, storage.ErrUnauthorized
	}
	return plain[:len(plain)-n], nil
}
func wxSign(token string, q url.Values, encrypted string) bool {
	a := []string{token, q.Get("timestamp"), q.Get("nonce")}
	key := "signature"
	if encrypted != "" {
		a = append(a, encrypted)
		key = "msg_signature"
	}
	sort.Strings(a)
	digest := sha1.Sum([]byte(strings.Join(a, "")))
	return fresh(q.Get("timestamp"), false) && q.Get("nonce") != "" && equal(q.Get(key), hex.EncodeToString(digest[:]))
}
func wxPlain(b Binding, k string, q url.Values, v string) (string, error) {
	deny := storage.ErrUnauthorized
	if v == "" || !wxSign(k, q, v) {
		return "", deny
	}
	aesKey, e := secret(b.AESFile)
	if e != nil {
		return "", e
	}
	key, e := base64.RawStdEncoding.DecodeString(strings.TrimRight(aesKey, "="))
	if e != nil || len(key) != 32 {
		return "", deny
	}
	buf, e := base64.StdEncoding.DecodeString(v)
	if e != nil {
		return "", deny
	}
	data, e := decryptCBC(key, key[:16], buf, 32)
	if e != nil || len(data) < 20 {
		return "", deny
	}
	n := int(binary.BigEndian.Uint32(data[16:20]))
	if n > len(data)-20 || string(data[20+n:]) != b.AppID {
		return "", deny
	}
	return string(data[20 : 20+n]), nil
}
func verifyWeChat(b Binding, k string, q url.Values) (string, error) {
	echo := q.Get("echostr")
	if b.Platform == "wechat" && wxSign(k, q, "") {
		return echo, nil
	}
	return wxPlain(b, k, q, echo)
}
func wechatMessage(b Binding, k string, q url.Values, raw []byte) (socialEvent, error) {
	var env struct{ Encrypt string }
	if xml.Unmarshal(raw, &env) != nil {
		return socialEvent{}, storage.ErrUnauthorized
	}
	data, e := wxPlain(b, k, q, env.Encrypt)
	if e != nil {
		return socialEvent{}, e
	}
	var m struct{ MsgType, FromUserName, Content, MsgId, AgentID string }
	if xml.Unmarshal([]byte(data), &m) != nil || m.MsgType != "text" || b.Platform == "wecom" && m.AgentID != b.AgentID {
		return socialEvent{}, ErrIgnored
	}
	return socialEvent{key: m.MsgId, sender: m.FromUserName, room: m.FromUserName, text: m.Content}, nil
}
func feishuEvent(b Binding, k string, h http.Header, raw []byte) (socialEvent, string, error) {
	var env struct{ Encrypt string }
	var empty socialEvent
	deny := storage.ErrUnauthorized
	if json.Unmarshal(raw, &env) != nil {
		return empty, "", deny
	}
	if env.Encrypt != "" {
		data, e := base64.StdEncoding.DecodeString(env.Encrypt)
		if e != nil || len(data) < 32 {
			return empty, "", deny
		}
		key := sha256.Sum256([]byte(k))
		v, e := decryptCBC(key[:], data[:16], data[16:], 16)
		if e != nil {
			return empty, "", deny
		}
		if !json.Valid(v) {
			return empty, "", deny
		}
		return feishuPayload(b, k, h, raw, v)
	}
	return feishuPayload(b, k, h, raw, raw)
}
func feishuPayload(b Binding, k string, h http.Header, raw, data []byte) (socialEvent, string, error) {
	var u struct {
		Token, Type, Challenge string
		Header                 struct {
			Token string
			App   string `json:"app_id"`
			Event string `json:"event_type"`
		}
		Event struct {
			Sender struct {
				Type string `json:"sender_type"`
				ID   struct {
					Open string `json:"open_id"`
				} `json:"sender_id"`
			}
			Message struct {
				ID      string `json:"message_id"`
				Type    string `json:"message_type"`
				Chat    string `json:"chat_id"`
				Kind    string `json:"chat_type"`
				Content string
			}
		}
	}
	var empty socialEvent
	verify, e := secret(b.VerifyFile)
	if e != nil || json.Unmarshal(data, &u) != nil {
		return empty, "", storage.ErrUnauthorized
	}
	if u.Type == "url_verification" && equal(u.Token, verify) {
		return empty, u.Challenge, nil
	}
	ts := h.Get("X-Lark-Request-Timestamp")
	digest := sha256.Sum256(append([]byte(ts+h.Get("X-Lark-Request-Nonce")+k), raw...))
	if !fresh(ts, false) || !equal(h.Get("X-Lark-Signature"), hex.EncodeToString(digest[:])) || !equal(u.Header.Token, verify) || u.Header.App != b.AppID {
		return empty, "", storage.ErrUnauthorized
	}
	m := u.Event.Message
	var content struct{ Text string }
	if u.Header.Event != "im.message.receive_v1" || u.Event.Sender.Type != "user" || m.Type != "text" || json.Unmarshal([]byte(m.Content), &content) != nil {
		return empty, "", ErrIgnored
	}
	return socialEvent{key: m.ID, sender: u.Event.Sender.ID.Open, room: m.Chat, group: m.Kind == "group", text: content.Text}, "", nil
}

// Trust only the operator-mounted Bot Framework JWKS. Do not follow URLs
// in the inbound JWT, or use an activity's arbitrary serviceUrl for replies.
func (s *Service) teamsEvent(ctx context.Context, b Binding, h http.Header, raw []byte) (socialEvent, error) {
	var empty socialEvent
	deny := storage.ErrUnauthorized
	auth := h.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return empty, deny
	}
	parts := strings.Split(strings.TrimPrefix(auth, "Bearer "), ".")
	if len(parts) != 3 {
		return empty, deny
	}
	decode := func(v string) []byte { data, _ := base64.RawURLEncoding.DecodeString(v); return data }
	var header struct{ Alg, Kid string }
	var c struct {
		Iss, Aud, ServiceURL string
		Exp, Nbf             int64
	}
	var set struct {
		Keys []struct {
			Kty, Kid, N, E string
			Endorsements   []string
		}
	}
	buf, e := os.ReadFile(b.SecretFile)
	if e != nil || json.Unmarshal(buf, &set) != nil || json.Unmarshal(decode(parts[0]), &header) != nil || header.Alg != "RS256" || header.Kid == "" {
		return empty, deny
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	valid := false
	for _, key := range set.Keys {
		if key.Kty != "RSA" || key.Kid != header.Kid {
			continue
		}
		if len(key.Endorsements) > 0 && !hasTeams(key.Endorsements) {
			continue
		}
		pub := rsa.PublicKey{N: new(big.Int).SetBytes(decode(key.N)), E: int(new(big.Int).SetBytes(decode(key.E)).Int64())}
		if pub.N.BitLen() >= 2048 && rsa.VerifyPKCS1v15(&pub, crypto.SHA256, digest[:], decode(parts[2])) == nil {
			valid = true
			break
		}
	}
	now := time.Now().Unix()
	if !valid || json.Unmarshal(decode(parts[1]), &c) != nil || c.Iss != "https://api.botframework.com" || c.Aud != b.AppID || c.Exp <= now || c.Nbf > now || c.ServiceURL != b.ServiceURL {
		return empty, deny
	}
	var msg struct {
		ID, ChannelID, Type, Text, ServiceURL string
		From, Recipient                       struct{ ID string }
		Conversation                          struct {
			ID, TenantID, ConversationType string
			IsGroup                        bool
		}
		ChannelData struct{ Tenant struct{ ID string } }
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ServiceURL != c.ServiceURL || msg.ChannelID != "msteams" || msg.ChannelData.Tenant.ID != b.Team || msg.Recipient.ID != "28:"+b.AppID {
		return empty, deny
	}
	if msg.Type != "message" || msg.From.ID == msg.Recipient.ID {
		return empty, ErrIgnored
	}
	return socialEvent{key: msg.ID, sender: msg.From.ID, room: msg.Conversation.ID, group: msg.Conversation.IsGroup || msg.Conversation.ConversationType != "personal", text: msg.Text}, nil
}
func hasTeams(values []string) bool {
	for _, v := range values {
		if v == "msteams" {
			return true
		}
	}
	return false
}
