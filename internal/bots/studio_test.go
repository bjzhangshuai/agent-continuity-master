package bots

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/internal/storage"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func demo(t *testing.T) (*Service, protocol.Task) {
	t.Helper()
	store := botStore(t)
	s, e := New(store, `{"demo_enabled":true}`)
	if e != nil {
		t.Fatal(e)
	}
	task, _ := store.GetTask(t.Context(), "task")
	return s, task
}
func finish(t *testing.T, s *Service, turn protocol.BotTurn) protocol.BotTurn {
	t.Helper()
	ctx := t.Context()
	if e := s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	out, e := s.Get(ctx, "owner", "task", turn.ID)
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func TestStudioKnowledgeTeamAndQuota(t *testing.T) {
	ctx := t.Context()
	s, task := demo(t)
	p := Profile{ID: "sql", Name: "DB", Models: []string{"basic"}, Role: "assistant", Published: true}
	if err := s.Edit(ctx, task, Edit{Profile: p}); err != nil {
		t.Fatal(err)
	}
	other, _ := s.repo.GetTask(ctx, "other")
	v, e := s.Studio(ctx, other)
	if e != nil || len(v.Profiles) != 0 || v.Slots != 1 || v.Version != 1 {
		t.Fatal("cross task", v, e)
	}
	if e = s.Edit(ctx, task, Edit{Profile: p}); e != operations.ErrConflict {
		t.Fatal("stale edit")
	}
	if e = s.Edit(ctx, other, Edit{Version: 1, Profile: p}); e != plans.ErrBot {
		t.Fatal("slot shared across org", e)
	}
	p.Group = true
	if e = s.Edit(ctx, task, Edit{Version: 1, Profile: p}); e != plans.ErrBot {
		t.Fatal(e)
	}
	f := plans.DefaultFree()
	f.Group = true
	f.Bots = 4
	f.Rooms = 1
	f.Roles = append(f.Roles, "expert")
	s.repo.ConfigurePlans(ctx, plans.Policy{Free: f})
	p.Role = "expert"
	p.Domain = "databases"
	if e = s.Edit(ctx, task, Edit{Version: 1, Profile: p}); e != nil {
		t.Fatal(e)
	}
	lead := Profile{ID: "host", Name: "Manager", Models: []string{"basic"}, Role: "assistant", Group: true, Team: []string{"sql"}, Published: true, Knowledge: true}
	if e = s.Edit(ctx, task, Edit{Version: 2, Profile: lead}); e != nil {
		t.Fatal(e)
	}
	if e = s.Edit(ctx, task, Edit{Version: 3, Delete: true, Profile: p}); e != operations.ErrConflict {
		t.Fatal("dangling team", e)
	}
	if e = s.Edit(ctx, other, Edit{Version: 3, Profile: p}); e != plans.ErrBot {
		t.Fatal("group capacity", e)
	}
	lib, err := s.Library(ctx, task, &Library{Documents: []Document{{"a", "客户分区", "深圳地区由南方组处理。"}, {"b", "Software", "A postgres cluster stores data."}}})
	if err != nil || len(lib.Search("深圳地区", 2)) != 1 || len(lib.Search("Postgres", 3)) != 1 {
		t.Fatal(lib, err)
	}
	if _, err = s.Library(ctx, task, &Library{}); err != operations.ErrConflict {
		t.Fatal("stale knowledge")
	}
	if v, _ := s.Library(ctx, other, nil); len(v.Documents) != 0 {
		t.Fatal("knowledge leak")
	}
	if _, e = s.Submit(ctx, "host", "owner", "other", "1", "深圳地区"); e != storage.ErrUnauthorized {
		t.Fatal("cross-task", e)
	}
	turn, e := s.Submit(ctx, "host", "owner", "task", "1", "深圳地区")
	if e != nil {
		t.Fatal(e)
	}
	out := finish(t, s, turn)
	if len(out.Participants) != 1 || len(out.Usage) != 2 || len(out.Sources) != 1 || !strings.Contains(out.Reply, "南方组") {
		t.Fatalf("team %+v", out)
	}
	v, e = s.Studio(ctx, task)
	if e != nil || v.Groups != 1 || v.Status.Replies != 1 || v.Status.Cost == 0 || v.Status.Tokens == 0 {
		t.Fatal(v, e)
	}
	f.Tokens = v.Status.Tokens + 1
	s.repo.ConfigurePlans(ctx, plans.Policy{Free: f})
	turn, e = s.Submit(ctx, "host", "owner", "task", "2", "a")
	if e != nil {
		t.Fatal(e)
	}
	if fail := finish(t, s, turn); fail.Reason != "model_budget_exceeded" {
		t.Fatal(fail)
	}
	v2, _ := s.Studio(ctx, task)
	if v2.Status.Replies != 1 || v2.Status.Tokens != v.Status.Tokens || v2.Status.Cost != v.Status.Cost {
		t.Fatal("budget leak")
	}
	f.Bots = 1
	s.repo.ConfigurePlans(ctx, plans.Policy{Free: f})
	if _, e = s.Submit(ctx, "host", "owner", "task", "3", "a"); e != plans.ErrBot {
		t.Fatal("downgrade")
	}
	if e = s.Edit(ctx, task, Edit{Version: 3, Profile: lead, Delete: true}); e != nil {
		t.Fatal(e)
	}
}
func TestPrivateMemory(t *testing.T) {
	s, task := demo(t)
	ctx := t.Context()
	for i, input := range []string{"/remember cobalt", "hello", "/forget"} {
		turn, e := s.Submit(ctx, "companion", "owner", "task", input, input)
		if e != nil {
			t.Fatal(e)
		}
		answer := finish(t, s, turn)
		if answer.Status != "completed" {
			t.Fatal(answer)
		}
		if i == 1 {
			if !strings.Contains(answer.Reply, "已读取") {
				t.Fatal(answer)
			}
			m, e := s.Memory(ctx, task, "companion", operations.ID("sender", "task", "owner"), nil)
			if e != nil || m.Notes != "cobalt" {
				t.Fatal(m, e)
			}
			other, _ := s.Memory(ctx, task, "companion", "stranger", nil)
			if other.Notes != "" {
				t.Fatal("memory leak")
			}
		}
	}
	m, _ := s.Memory(ctx, task, "companion", operations.ID("sender", "task", "owner"), nil)
	if m.Notes != "" || m.Version != 2 {
		t.Fatal("forget failed", m)
	}
	h, err := History(ctx, s.repo, task.ID, "", "", 0)
	if err != nil || len(h) != 1 || h[0].Text != "hello" {
		t.Fatal("private command in rehydrate", h, err)
	}
	replay, err := s.Submit(ctx, "companion", "owner", "task", "/remember cobalt", "/remember cobalt")
	if err != nil || replay.Text != "[memory update]" {
		t.Fatal(replay, err)
	}
	row, _ := s.repo.GetOperation(ctx, "bot", replay.ID)
	if strings.Contains(string(row.Data), "cobalt") {
		t.Fatal("command persisted")
	}
	if _, err = s.Submit(ctx, "companion", "owner", "task", "/remember cobalt", "/remember changed"); err != operations.ErrConflict {
		t.Fatal("private key reuse", err)
	}
	if data, _, _ := s.personal(ctx, task, conversation{Turn: protocol.BotTurn{Bot: "companion"}, Sender: operations.ID("sender", "task", "owner")}); data != "" {
		t.Fatal(data)
	}
}
func keyFile(t *testing.T, value string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}
func TestGatewayRoutesFallbackAndMedia(t *testing.T) {
	s, task := demo(t)
	ctx := t.Context()
	credential := keyFile(t, "local-provider-test-key")
	model := func(d string) Model {
		return Model{Driver: d, Name: d, URL: "https://" + d + ".invalid/v1", TokenFile: credential, InputPrice: 1000, OutputPrice: 5000, Media: []string{"image", "audio", "video", "pdf"}}
	}
	first := model("openai")
	first.Domains = []string{"postgres"}
	second := model("gemini")
	second.InputPrice = 100
	s.config.Models = map[string]Model{"basic": first, "backup": second}
	f := plans.DefaultFree()
	f.Models = append(f.Models, "backup")
	s.repo.ConfigurePlans(ctx, plans.Policy{Free: f})
	p := Profile{ID: "multi", Name: "router", Domain: "postgres", Models: []string{"backup", "basic"}, Published: true, Role: "assistant"}
	if e := s.Edit(ctx, task, Edit{Profile: p}); e != nil {
		t.Fatal(e)
	}
	payload := []byte("mock binary")
	s.Media = func(context.Context, protocol.Artifact) ([]byte, error) { return payload, nil }
	var files []protocol.BotAttachment
	for name, ct := range map[string]string{"audio": "audio/wav", "video": "video/mp4", "photo": "image/jpeg", "pdf": "application/pdf"} {
		a := protocol.Artifact{TaskID: task.ID, AccountID: task.AccountID, ID: name, VersionID: "1", Size: int64(len(payload)), ContentType: ct, ContentHash: protocol.Digest(payload)}
		if e := s.repo.PutArtifact(ctx, a); e != nil {
			t.Fatal(e)
		}
		files = append(files, protocol.BotAttachment{ID: name, Version: "1"})
	}
	if _, e := s.SubmitMedia(ctx, p.ID, task.AccountID, task.ID, "bad", "hello", []protocol.BotAttachment{{ID: "photo", Version: "2"}}); e != storage.ErrUnauthorized {
		t.Fatal("changed version", e)
	}
	var calls []string
	s.client.Transport = intercept(func(r *http.Request) (*http.Response, error) {
		var req object
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Fatal(e)
		}
		calls = append(calls, r.URL.Host)
		if r.URL.Host == "openai.invalid" {
			return nil, errors.New("unavailable")
		}
		if r.Header.Get("x-goog-api-key") == "" || req["contents"] == nil {
			t.Fatal("gemini body")
		}
		if len(calls) == 3 && strings.Count(string(operations.Encode(req)), "inline_data") != 4 {
			t.Fatal("multimodal encoding")
		}
		return response(`{"candidates":[{"content":{"parts":[{"thought":true,"text":"hidden"},{"text":"final"}]}}],"usageMetadata":{"promptTokenCount":100,"totalTokenCount":110}}`)
	})
	for i := range 2 {
		var refs []protocol.BotAttachment
		if i == 1 {
			refs = files
		}
		turn, e := s.SubmitMedia(ctx, p.ID, task.AccountID, task.ID, string(rune('a'+i)), "question", refs)
		if e != nil {
			t.Fatal(e)
		}
		out := finish(t, s, turn)
		if out.Model != "backup" || out.Reply != "final" || len(out.Usage) != 1 || out.Usage[0].Cost != 60 || out.Usage[0].Estimated {
			t.Fatal(out)
		}
	}
	if strings.Join(calls, ",") != "openai.invalid,gemini.invalid,gemini.invalid" {
		t.Fatal(calls)
	}
	v, _ := s.Studio(ctx, task)
	if v.Status.Cost != 120 || v.Status.Tokens != 220 {
		t.Fatal(v.Status)
	}
	f.Cost = 121
	s.repo.ConfigurePlans(ctx, plans.Policy{Free: f})
	turn, e := s.Submit(ctx, p.ID, task.AccountID, task.ID, "budget", "postgres")
	if e != nil {
		t.Fatal(e)
	}
	if out := finish(t, s, turn); out.Reason != "model_budget_exceeded" || len(calls) != 3 {
		t.Fatal("cost guard", out, calls)
	}
}

func TestExampleRegistry(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/examples/bots.example.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	data := strings.ReplaceAll(string(raw), "/run/bots/", dir+"/")
	var cfg config
	if err = json.Unmarshal([]byte(data), &cfg); err != nil {
		t.Fatal(err)
	}
	fill := func(path string) {
		if path != "" {
			if err := os.WriteFile(path, []byte(strings.Repeat("A", 43)), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, m := range cfg.Models {
		fill(m.TokenFile)
	}
	channels := map[string]bool{}
	for _, b := range cfg.Bots {
		fill(b.SecretFile)
		fill(b.TokenFile)
		fill(b.AESFile)
		fill(b.VerifyFile)
		if b.Managed {
			channels[b.Platform] = true
		}
	}
	if _, err = New(botStore(t), data); err != nil || len(channels) != 12 || len(cfg.Models) != 3 {
		t.Fatal("sample registry", err, channels)
	}
}
