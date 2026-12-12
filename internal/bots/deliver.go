package bots

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
)

func (s *Service) deliver(ctx context.Context, b Binding, m conversation, text string) error {
	token, e := secret(b.TokenFile)
	if e != nil {
		return e
	}
	method := "POST"
	var endpoint string
	var body any
	auth := "Bearer " + token
	head := map[string]string{}
	room := url.PathEscape(b.Room)
	switch b.Platform {
	case "line":
		endpoint = "https://api.line.me/v2/bot/message/push"
		body = object{"to": b.Room, "messages": []object{{"type": "text", "text": text}}}
	case "whatsapp":
		endpoint = "https://graph.facebook.com/" + b.GraphVersion + "/" + url.PathEscape(b.AppID) + "/messages"
		body = object{"messaging_product": "whatsapp", "to": b.Room, "type": "text", "text": object{"body": text, "preview_url": false}}
	case "messenger":
		endpoint = "https://graph.facebook.com/" + b.GraphVersion + "/" + url.PathEscape(b.AppID) + "/messages"
		body = object{"recipient": object{"id": b.Room}, "messaging_type": "RESPONSE", "message": object{"text": clip(text, 1900)}}
	case "discord":
		key, e := openToken(token, m.RemoteID, m.ReplyKey)
		if e != nil {
			return e
		}
		method = "PATCH"
		auth = ""
		endpoint = "https://discord.com/api/v10/webhooks/" + url.PathEscape(b.AppID) + "/" + url.PathEscape(key) + "/messages/@original"
		body = object{"content": clip(text, 1900), "allowed_mentions": object{"parse": []string{}}}
	case "teams":
		endpoint = strings.TrimSuffix(b.ServiceURL, "/") + "/v3/conversations/" + room + "/activities/" + url.PathEscape(m.RemoteID)
		body = object{"type": "message", "text": text, "textFormat": "plain", "replyToId": m.RemoteID}
	case "feishu":
		endpoint = "https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=chat_id"
		body = object{"receive_id": b.Room, "msg_type": "text", "content": string(operations.Encode(object{"text": text}))}
	case "qq":
		auth = "QQBot " + token
		head["X-Union-Appid"] = b.AppID
		kind := "users"
		if b.Group {
			kind = "groups"
		}
		endpoint = "https://api.sgroup.qq.com/v2/" + kind + "/" + room + "/messages"
		body = object{"content": clip(text, 1500), "msg_type": 0, "msg_id": m.RemoteID, "msg_seq": 1}
	case "wechat":
		auth = ""
		endpoint = "https://api.weixin.qq.com/cgi-bin/message/custom/send?access_token=" + url.QueryEscape(token)
		body = object{"touser": b.Room, "msgtype": "text", "text": object{"content": clip(text, 500)}}
	case "wecom":
		id, e := strconv.ParseInt(b.AgentID, 10, 64)
		if e != nil {
			return errProvider
		}
		auth = ""
		endpoint = "https://qyapi.weixin.qq.com/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
		body = object{"touser": b.Room, "agentid": id, "msgtype": "text", "text": object{"content": clip(text, 500)}}
	case "dingtalk":
		auth = ""
		head["x-acs-dingtalk-access-token"] = token
		v := object{"robotCode": b.AppID, "msgKey": "sampleText", "msgParam": string(operations.Encode(object{"content": text}))}
		if b.Group {
			endpoint = "https://api.dingtalk.com/v1.0/robot/groupMessages/send"
			v["openConversationId"] = b.Room
		} else {
			endpoint = "https://api.dingtalk.com/v1.0/robot/oToMessages/batchSend"
			v["userIds"] = []string{b.Room}
		}
		body = v
	default:
		return errProvider
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(operations.Encode(body)))
	if e != nil {
		return errProvider
	}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	res, e := s.client.Do(req)
	if e != nil {
		return errProvider
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return errProvider
	}
	data, e := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if e != nil {
		return errProvider
	}
	var rc struct {
		Code        any
		ErrCode     int
		Error       any
		InvalidUser string
	}
	if len(data) > 0 && json.Unmarshal(data, &rc) != nil {
		return errProvider
	}
	if rc.Error != nil || rc.ErrCode != 0 || rc.InvalidUser != "" || rc.Code != nil && rc.Code != float64(0) && rc.Code != "0" {
		return errProvider
	}
	return nil
}
func clip(s string, n int) string { r := []rune(s); return string(r[:min(n, len(r))]) }
