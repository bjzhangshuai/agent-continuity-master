// Package bots handles task-bound social conversations. No client-selected
// credentials, destinations or history outside the configured room are accepted.
package bots

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/internal/storage"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

type Model struct {
	InputPrice  int64    `json:"input_micros_per_1k"`
	OutputPrice int64    `json:"output_micros_per_1k"`
	Domains     []string `json:"domains"`
	Media       []string `json:"media"`
	Driver      string   `json:"driver"`
	URL         string   `json:"url"`
	Name        string   `json:"name"`
	TokenFile   string   `json:"token_file"`
}
type Binding struct {
	ReceiveMedia bool   `json:"receive_media"`
	GraphVersion string `json:"graph_version"`
	profile      *entry
	Managed      bool     `json:"managed"`
	Memory       bool     `json:"memory"`
	Knowledge    bool     `json:"knowledge"`
	Fallback     []string `json:"fallback"`
	AppID        string   `json:"app_id"`
	VerifyFile   string   `json:"verify_file"`
	AESFile      string   `json:"aes_file"`
	ServiceURL   string   `json:"service_url"`
	AgentID      string   `json:"agent_id"`
	Platform     string   `json:"platform"`
	Owner        string   `json:"owner"`
	Task         string   `json:"task"`
	Room         string   `json:"room"`
	Team         string   `json:"team"`
	Group        bool     `json:"group"`
	Mention      string   `json:"mention"`
	Role         string   `json:"role"`
	Model        string   `json:"model"`
	Domain       string   `json:"domain"`
	SecretFile   string   `json:"secret_file"`
	TokenFile    string   `json:"token_file"`
}
type config struct {
	Studio bool               `json:"studio_enabled"`
	Demo   bool               `json:"demo_enabled"`
	Live   bool               `json:"allow_live"`
	Models map[string]Model   `json:"models"`
	Bots   map[string]Binding `json:"bots"`
}
type Service struct {
	Media  func(context.Context, protocol.Artifact) ([]byte, error)
	repo   storage.Store
	config config
	client *http.Client
}
type conversation struct {
	Media       remoteFile       `json:"media,omitzero"`
	PrivateHash string           `json:"private_hash,omitempty"`
	Command     string           `json:"command,omitempty"`
	Revision    int64            `json:"revision"`
	Held        *plans.Budget    `json:"held,omitempty"`
	RemoteID    string           `json:"remote_id,omitempty"`
	ReplyKey    string           `json:"reply_key,omitempty"`
	Turn        protocol.BotTurn `json:"turn"`
	RoomKey     string           `json:"room_key"`
	Org         string           `json:"org"`
	Sender      string           `json:"sender"`
}

var safeID = regexp.MustCompile("^[A-Za-z0-9_.-]{1,64}$")
var ErrConfig = errors.New("invalid bot configuration, binding or credential file")
var ErrIgnored = errors.New("ignored bot update")

func secret(path string) (string, error) {
	v, e := os.ReadFile(path)
	text := strings.TrimSpace(string(v))
	if e != nil || len(text) < 16 || len(text) > 4096 || strings.ContainsAny(text, "\r\n") {
		return "", ErrConfig
	}
	return text, nil
}

func New(repo storage.Store, raw string) (*Service, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var c config
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF || c.Demo == c.Live {
		return nil, ErrConfig
	}
	if c.Demo {
		if len(c.Models)+len(c.Bots) != 0 {
			return nil, ErrConfig
		}
		c.Bots = map[string]Binding{"assistant": {Platform: "api", Role: "assistant", Model: "basic"}, "companion": {Platform: "api", Role: "companion", Model: "basic", Memory: true}, "group": {Platform: "api", Role: "assistant", Model: "basic", Group: true}, "expert": {Platform: "api", Role: "expert", Model: "specialist", Domain: "software engineering"}}
		c.Models = map[string]Model{"basic": {Driver: "demo", InputPrice: 1000, OutputPrice: 2000}, "specialist": {Driver: "demo", InputPrice: 1000, OutputPrice: 2000}}
	} else {
		if len(c.Models) == 0 || len(c.Bots) == 0 && !c.Studio {
			return nil, ErrConfig
		}
		for k, m := range c.Models {
			u, e := url.Parse(m.URL)
			if !safeID.MatchString(k) || !slices.Contains([]string{"openai", "anthropic", "gemini"}, m.Driver) || min(m.InputPrice, m.OutputPrice) < 0 || max(m.InputPrice, m.OutputPrice) > 1e9 || m.Name == "" || e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return nil, ErrConfig
			}
			if _, e := secret(m.TokenFile); e != nil {
				return nil, e
			}
		}
		rooms := map[string]string{}
		for k, b := range c.Bots {
			if !safeID.MatchString(k) || !slices.Contains([]string{"assistant", "companion", "expert"}, b.Role) || b.Role == "expert" && strings.TrimSpace(b.Domain) == "" || c.Models[b.Model].Name == "" || b.Task == "" || b.Owner == "" {
				return nil, ErrConfig
			}
			if len(b.Fallback) > 4 || b.Memory && b.Group {
				return nil, ErrConfig
			}
			for _, model := range b.Fallback {
				if c.Models[model].Name == "" {
					return nil, ErrConfig
				}
			}
			if b.Managed && !c.Studio {
				return nil, ErrConfig
			}
			if b.Platform == "api" {
				continue
			}
			if !validChannel(b) {
				return nil, ErrConfig
			}
			room := roomKey(b)
			if prev := rooms[b.Task]; prev != "" && prev != room {
				return nil, ErrConfig
			}
			rooms[b.Task] = room
			if _, e := secret(b.TokenFile); e != nil {
				return nil, e
			}
			if b.Platform == "teams" {
				if _, e := os.Stat(b.SecretFile); e != nil {
					return nil, ErrConfig
				}
				continue
			}
			if _, e := secret(b.SecretFile); e != nil {
				return nil, e
			}
		}
	}
	return &Service{repo: repo, config: c, client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (s *Service) Live() bool { return s != nil && s.config.Live }

// Routes exposes only capabilities of bots bound to this billing scope.
// Task ownership is authoritative even when a parent tenant pays the bill.
type Routes []plans.BotUse

func (s *Service) Routes(ctx context.Context, owner, org string) (Routes, error) {
	if s == nil {
		return nil, nil
	}
	var routes Routes
	if len(s.config.Bots) == 0 || s.config.Demo || s.config.Studio {
		for alias := range s.config.Models {
			for _, role := range []string{"assistant", "companion", "expert"} {
				routes = append(routes, plans.BotUse{Role: role, Model: alias})
			}
		}
	}
	for _, b := range s.config.Bots {
		if !s.config.Demo {
			if org == "" && b.Owner != owner {
				continue
			}
			t, err := s.repo.GetTask(ctx, b.Task)
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if t.AccountID != b.Owner || t.OrganizationID != org {
				continue
			}
		}
		routes = append(routes, plans.BotUse{Role: b.Role, Model: b.Model, Group: b.Group})
	}
	return routes, nil
}

func (routes Routes) Supports(v protocol.Benefits) bool {
	for _, route := range routes {
		if plans.AllowsBot(v, route) {
			return true
		}
	}
	return false
}

func roomKey(b Binding) string { return operations.ID("room", b.Platform, b.Team+"\x00"+b.Room) }
func (s *Service) Submit(ctx context.Context, bot, owner, task, key, text string) (protocol.BotTurn, error) {
	return s.SubmitMedia(ctx, bot, owner, task, key, text, nil)
}
func (s *Service) SubmitMedia(ctx context.Context, bot, owner, task, key, text string, files []protocol.BotAttachment) (protocol.BotTurn, error) {
	t, e := s.task(ctx, owner, task)
	if e != nil {
		return protocol.BotTurn{}, e
	}
	b, e := s.resolve(ctx, t, bot)
	if e != nil {
		return protocol.BotTurn{}, e
	}
	if b.Platform != "api" {
		return protocol.BotTurn{}, storage.ErrUnauthorized
	}
	if _, e := s.attachments(ctx, t, files, false); e != nil {
		return protocol.BotTurn{}, e
	}
	return s.enqueue(ctx, bot, b, key, owner, text, files, "", remoteFile{})
}
func (s *Service) incoming(ctx context.Context, bot string, b Binding, key, sender, text, replyKey string, remote remoteFile) error {
	t, e := s.task(ctx, b.Owner, b.Task)
	if e != nil {
		return e
	}
	b, e = s.resolve(ctx, t, bot)
	if e != nil {
		return e
	}
	_, e = s.enqueue(ctx, bot, b, key, sender, text, nil, replyKey, remote)
	return e
}
func (s *Service) enqueue(ctx context.Context, bot string, b Binding, key, sender, text string, files []protocol.BotAttachment, replyKey string, remote remoteFile) (protocol.BotTurn, error) {
	var zero protocol.BotTurn
	text = strings.TrimSpace(text)
	if key == "" || len(key) > 200 || sender == "" || text == "" || len(text) > 8192 || strings.ContainsAny(text+key, "\x00") {
		return zero, operations.ErrInvalid
	}
	task, e := s.repo.GetTask(ctx, b.Task)
	if e != nil {
		return zero, e
	}
	if task.AccountID != b.Owner {
		return zero, storage.ErrUnauthorized
	}
	now := time.Now().UTC()
	id := operations.ID("bot", b.Task, bot+"\x00"+roomKey(b)+"\x00"+key)
	t := protocol.BotTurn{Attachments: files, ID: id, Bot: bot, Role: b.Role, Model: b.Model, Group: b.Group, Text: text, Status: "queued", CreatedAt: now}
	msg := conversation{Media: remote, RemoteID: key, ReplyKey: replyKey, Revision: b.revision(), Turn: t, Org: task.OrganizationID, RoomKey: roomKey(b), Sender: operations.ID("sender", b.Task, sender)}
	if b.Platform == "api" {
		msg.RemoteID = ""
	}
	if b.personalEnabled() && memoryCommand(text) {
		// Keep the command only until the worker claims it. Its contents
		// must never enter BotTurn, a rehydration package or model history.
		msg.PrivateHash = operations.ID("private", id, text)
		msg.Command = text
		t.Text = "[memory update]"
		msg.Turn = t
	}
	r := operations.Record{Kind: "bot", ID: id, Owner: b.Owner, Status: "queued", Due: now, Resource: b.Task, Data: operations.Encode(msg), Bot: &plans.BotUse{Account: b.Owner, Org: task.OrganizationID, Group: b.Group, Role: b.Role, Model: b.Model}}
	e = s.repo.SaveOperation(ctx, r, 0, nil)
	if errors.Is(e, operations.ErrConflict) {
		old, err := s.repo.GetOperation(ctx, "bot", id)
		if err != nil {
			return zero, err
		}
		var prev conversation
		if old.Owner != b.Owner || old.Resource != b.Task || json.Unmarshal(old.Data, &prev) != nil || prev.Sender != msg.Sender || prev.PrivateHash != msg.PrivateHash || prev.Turn.Text != t.Text || prev.Media != remote || !slices.Equal(files, prev.Turn.Attachments) {
			return zero, operations.ErrConflict
		}
		return prev.Turn, nil
	}
	return t, e
}

func (s *Service) Get(ctx context.Context, owner, task, id string) (protocol.BotTurn, error) {
	r, e := s.repo.GetOperation(ctx, "bot", id)
	if e != nil || r.Owner != owner || r.Resource != task {
		return protocol.BotTurn{}, storage.ErrNotFound
	}
	var msg conversation
	e = json.Unmarshal(r.Data, &msg)
	return msg.Turn, e
}

func History(ctx context.Context, repo storage.Store, task, bot, room string, limit int) ([]protocol.BotTurn, error) {
	rows, e := repo.ListBotTurns(ctx, task, limit)
	if e != nil {
		return nil, e
	}
	var out []protocol.BotTurn
	for _, r := range rows {
		var m conversation
		if err := json.Unmarshal(r.Data, &m); err != nil {
			return nil, err
		}
		if m.PrivateHash != "" {
			continue
		}
		if bot == "" || m.Turn.Bot == bot && m.RoomKey == room {
			out = append(out, m.Turn)
		}
	}
	slices.Reverse(out)
	return out, nil
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.Tick(ctx)
		}
	}
}

func (s *Service) Tick(ctx context.Context) error {
	rows, e := s.repo.DueOperations(ctx, "bot", time.Now(), 16)
	if e != nil {
		return e
	}
	for _, r := range rows {
		if e = s.process(ctx, r); e != nil && !errors.Is(e, operations.ErrConflict) {
			return e
		}
	}
	return nil
}
