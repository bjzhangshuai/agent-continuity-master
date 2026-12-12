package bots

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
)

const credential = "local-test-credential-1234567890"

func encrypt(key, iv, raw []byte, n int) []byte {
	block, _ := aes.NewCipher(key)
	pad := n - len(raw)%n
	buf := append(raw, bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(buf, buf)
	return buf
}

type sample struct {
	raw  []byte
	h    http.Header
	q    url.Values
	b    Binding
	host string
}

func makeSample(t *testing.T, platform string) sample {
	t.Helper()
	x := sample{h: http.Header{}, q: url.Values{}}
	h := x.h
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	file := keyFile(t, credential)
	x.b = Binding{Platform: platform, Room: "room", Task: "task", Owner: "owner", Role: "assistant", Model: "basic", AppID: "app", SecretFile: file, TokenFile: file, VerifyFile: file, Team: "tenant", GraphVersion: "v22.0"}
	b := &x.b
	switch platform {
	case "messenger", "whatsapp":
		x.host = "graph.facebook.com"
		x.raw = []byte(`{"entry":[{"id":"app","messaging":[{"sender":{"id":"room"},"message":{"mid":"event","text":"hello"}}],"changes":[{"value":{"metadata":{"phone_number_id":"app"},"messages":[{"from":"room","id":"event","type":"text","text":{"body":"hello"}}]}}]}]}`)
		h.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac256(credential, x.raw)))
	case "line":
		x.host = "api.line.me"
		x.raw = []byte(`{"destination":"app","events":[{"type":"message","webhookEventId":"event","source":{"type":"user","userId":"room"},"message":{"type":"text","text":"hello"}}]}`)
		h.Set("X-Line-Signature", base64.StdEncoding.EncodeToString(mac256(credential, x.raw)))
	case "dingtalk":
		x.host = "api.dingtalk.com"
		x.raw = []byte(`{"msgId":"event","senderId":"staff","conversationId":"room","conversationType":"2","isInAtList":true,"robotCode":"app","msgtype":"text","text":{"content":"hello"}}`)
		b.Group = true
		b.Mention = "@help"
		ts += "000"
		h.Set("timestamp", ts)
		h.Set("sign", base64.StdEncoding.EncodeToString(mac256(credential, []byte(ts+"\n"+credential))))
	case "feishu":
		x.host = "open.feishu.cn"
		data := []byte(`{"header":{"app_id":"app","token":"local-test-credential-1234567890","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"person"}},"message":{"message_id":"event","message_type":"text","chat_id":"room","chat_type":"p2p","content":"{\"text\":\"hello\"}"}}}`)
		key := sha256.Sum256([]byte(credential))
		iv := make([]byte, 16)
		x.raw = operations.Encode(object{"encrypt": base64.StdEncoding.EncodeToString(append(iv, encrypt(key[:], iv, data, 16)...))})
		h.Set("X-Lark-Request-Nonce", "nonce")
		h.Set("X-Lark-Request-Timestamp", ts)
		digest := sha256.Sum256(append([]byte(ts+"nonce"+credential), x.raw...))
		h.Set("X-Lark-Signature", hex.EncodeToString(digest[:]))
	case "wechat", "wecom":
		x.host = "api.weixin.qq.com"
		if platform == "wecom" {
			x.host = "qyapi.weixin.qq.com"
		}
		b.AgentID = "42"
		key := []byte(credential)[:32]
		b.AESFile = keyFile(t, base64.RawStdEncoding.EncodeToString(key))
		body := []byte("<xml><FromUserName>room</FromUserName><Content>hello</Content><MsgType>text</MsgType><MsgId>event</MsgId><AgentID>42</AgentID></xml>")
		msg := make([]byte, 20)
		binary.BigEndian.PutUint32(msg[16:], uint32(len(body)))
		msg = append(append(msg, body...), []byte(b.AppID)...)
		encrypted := base64.StdEncoding.EncodeToString(encrypt(key, key[:16], msg, 32))
		parts := []string{credential, ts, "nonce", encrypted}
		sort.Strings(parts)
		sig := sha1.Sum([]byte(strings.Join(parts, "")))
		x.q.Set("msg_signature", hex.EncodeToString(sig[:]))
		x.q.Set("timestamp", ts)
		x.q.Set("nonce", "nonce")
		x.q.Set("echostr", encrypted)
		x.raw = []byte("<xml><Encrypt>" + encrypted + "</Encrypt></xml>")
	case "discord", "qq":
		seed := ed25519.NewKeyFromSeed([]byte(credential)[:32])
		if platform == "discord" {
			x.host = "discord.com"
			b.SecretFile = keyFile(t, hex.EncodeToString(seed.Public().(ed25519.PublicKey)))
			x.raw = []byte(`{"type":2,"application_id":"app","id":"event","token":"mock-interaction-token","channel_id":"room","user":{"id":"person"},"data":{"name":"ask","options":[{"value":"hello"}]}}`)
		} else {
			x.host = "api.sgroup.qq.com"
			x.raw = []byte(`{"op":0,"t":"C2C_MESSAGE_CREATE","d":{"id":"event","content":"hello","author":{"user_openid":"room"}}}`)
		}
		h.Set("X-Signature-Timestamp", ts)
		h.Set("X-Signature-Ed25519", hex.EncodeToString(ed25519.Sign(seed, append([]byte(ts), x.raw...))))
	case "teams":
		x.host = "smba.trafficmanager.net"
		b.ServiceURL = "https://smba.trafficmanager.net/amer/"
		key, e := rsa.GenerateKey(rand.Reader, 2048)
		if e != nil {
			t.Fatal(e)
		}
		enc := base64.RawURLEncoding.EncodeToString
		b.SecretFile = keyFile(t, string(operations.Encode(object{"keys": []object{{"kid": "001", "kty": "RSA", "n": enc(key.N.Bytes()), "e": "AQAB", "endorsements": []string{"msteams"}}}})))
		payload := object{"iss": "https://api.botframework.com", "aud": "app", "exp": time.Now().Unix() + 180, "serviceurl": b.ServiceURL}
		input := enc([]byte(`{"alg":"RS256","kid":"001"}`)) + "." + enc(operations.Encode(payload))
		digest := sha256.Sum256([]byte(input))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		h.Set("Authorization", "Bearer "+input+"."+enc(sig))
		x.raw = []byte(`{"id":"event","type":"message","text":"hello","from":{"id":"person"},"channelId":"msteams","serviceUrl":"https://smba.trafficmanager.net/amer/","recipient":{"id":"28:app"},"channelData":{"tenant":{"id":"tenant"}},"conversation":{"id":"room","conversationType":"personal"}}`)
	}
	return x
}
func TestNativeChannels(t *testing.T) {
	for _, platform := range []string{"wechat", "wecom", "qq", "dingtalk", "feishu", "discord", "line", "messenger", "whatsapp", "teams"} {
		t.Run(platform, func(t *testing.T) {
			ctx := t.Context()
			sample := makeSample(t, platform)
			repo := botStore(t)
			active := plans.DefaultFree()
			active.Group = true
			active.Rooms = 1
			repo.ConfigurePlans(ctx, plans.Policy{Free: active})
			cfg := config{Live: true, Models: map[string]Model{"basic": {Driver: "openai", URL: "https://test.invalid/chat", Name: "bot", TokenFile: sample.b.TokenFile}}, Bots: map[string]Binding{"native": sample.b}}
			s, err := New(repo, string(operations.Encode(cfg)))
			if err != nil {
				t.Fatal(err)
			}
			sent, calls := 0, 0
			s.client.Transport = intercept(func(r *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(r.Body)
				if !json.Valid(body) {
					t.Fatal("bad JSON")
				}
				if r.URL.Host == "test.invalid" {
					calls++
					if !bytes.Contains(body, []byte("hello")) {
						t.Fatal("lost user message")
					}
					return response(`{"choices":[{"message":{"content":"outbound"}}],"usage":{"prompt_tokens":20,"completion_tokens":5}}`)
				}
				if r.URL.Host != sample.host || !bytes.Contains(body, []byte("outbound")) {
					t.Fatal("wrong delivery")
				}
				sent++
				return response(`{"code":0}`)
			})
			if _, err = s.Hook(ctx, "native", "POST", http.Header{}, url.Values{}, sample.raw); err == nil {
				t.Fatal("unauthenticated request")
			}
			if platform == "wechat" || platform == "wecom" {
				if _, e := s.Hook(ctx, "native", "GET", nil, sample.q, nil); e != nil {
					t.Fatal(e)
				}
			}
			if platform == "messenger" || platform == "whatsapp" {
				ch, e := s.Hook(ctx, "native", "GET", nil, url.Values{"hub.verify_token": {credential}, "hub.mode": {"subscribe"}, "hub.challenge": {"123"}}, nil)
				if e != nil || ch != "123" {
					t.Fatal(ch, e)
				}
			}
			for range 2 {
				if _, err = s.Hook(ctx, "native", "POST", sample.h, sample.q, sample.raw); err != nil {
					t.Fatal(err)
				}
				if err = s.Tick(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if calls != 1 || sent != 1 {
				t.Fatal(calls, sent)
			}
			v, e := repo.PlanStatus(ctx, "owner", "org")
			if e != nil || v.Replies != 1 || v.Tokens != 25 {
				t.Fatal("wrong metering", v, e)
			}
			rows, _ := repo.ListBotTurns(ctx, "task", 2)
			if len(rows) != 1 || bytes.Contains(rows[0].Data, []byte("mock-interaction-token")) {
				t.Fatal("interaction key leak")
			}
		})
	}
}
func TestManagedBindingAndChallenges(t *testing.T) {
	ctx := context.Background()
	repo := botStore(t)
	sample := makeSample(t, "line")
	sample.b.Managed = true
	s, e := New(repo, string(operations.Encode(config{Studio: true, Live: true, Models: map[string]Model{"basic": {Driver: "openai", TokenFile: sample.b.TokenFile, URL: "https://test.invalid/chat", Name: "bot"}}, Bots: map[string]Binding{"endpoint": sample.b}})))
	if e != nil {
		t.Fatal(e)
	}
	task, _ := repo.GetTask(ctx, "task")
	if _, e = s.Hook(ctx, "endpoint", "POST", sample.h, sample.q, sample.raw); e != plans.ErrBot {
		t.Fatal("unpublished")
	}
	p := Profile{ID: "helper", Name: "help", Role: "assistant", Published: true, Channel: "endpoint", Models: []string{"basic"}}
	if e = s.Edit(ctx, task, Edit{Profile: p}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Hook(ctx, "endpoint", "POST", sample.h, sample.q, sample.raw); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Submit(ctx, "helper", "owner", "task", "foo", "hi"); e == nil {
		t.Fatal("bypassed external signature")
	}
	if e = s.Edit(ctx, task, Edit{Version: 1, Delete: true, Profile: p}); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	v, _ := repo.PlanStatus(ctx, "owner", "org")
	if v.Replies != 0 {
		t.Fatal("unpublished bot was billed")
	}
	b := makeSample(t, "qq").b
	s.config.Bots["qq"] = b
	raw := fmt.Sprintf(`{"op":13,"d":{"plain_token":"example","event_ts":"%d"}}`, time.Now().Unix())
	if _, e = s.Hook(ctx, "qq", "POST", nil, nil, []byte(raw)); e != nil {
		t.Fatal(e)
	}
}
