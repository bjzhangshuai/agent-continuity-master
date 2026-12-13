package e2e

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/adapter/codex"
	"github.com/agent-continuity/agent-continuity-master/adapter/generic"
	"github.com/agent-continuity/agent-continuity-master/adapter/mainstream"
	"github.com/agent-continuity/agent-continuity-master/pkg/adaptersdk"
	"github.com/agent-continuity/agent-continuity-master/pkg/client"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func TestKnowledgeJourney(t *testing.T) {
	base, boot := os.Getenv("CONTINUITY_E2E_URL"), os.Getenv("CONTINUITY_E2E_BOOTSTRAP_TOKEN")
	if base == "" || boot == "" {
		t.Skip("local E2E server required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	owner, token := createAccount(t, base, boot, "knowledge-"+time.Now().Format("150405"))
	api := client.New(base, token)
	a, b := registerDevice(t, ctx, api, owner, "writer"), registerDevice(t, ctx, api, owner, "reader")
	task, err := api.CreateTask(ctx, "Knowledge", "transfer evidence", a.device.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := newEvent(t, task, owner, a, []string{}, "user.input", map[string]string{"text": "export"})
	if _, err := api.AppendEvent(ctx, root); err != nil {
		t.Fatal(err)
	}
	record := protocol.KnowledgeRecord{Profile: protocol.KnowledgeProfile, Key: "report.format", Kind: "constraint", State: "confirmed", Text: "old-format-CSV", Evidence: []string{root.EventID}, Supersedes: []string{}}
	draft := newEvent(t, task, owner, a, []string{root.EventID}, protocol.KnowledgeRecorded, record)
	first, err := api.AppendKnowledge(ctx, draft, record, a.private)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := api.AppendKnowledge(ctx, draft, record, a.private); err != nil || !replay.Duplicate {
		t.Fatal("replay", err)
	}
	record.Text = "current-format-JSONL"
	record.Supersedes = []string{first.Event.EventID}
	next := newEvent(t, task, owner, a, record.Supersedes, protocol.KnowledgeRecorded, record)
	call := func(name string, args map[string]any) []byte {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		return request(t, "POST", base+"/v1/mcp", token, data, map[string]string{"Content-Type": "application/json"}, 200)
	}
	if !strings.Contains(string(call("knowledge.append", map[string]any{"task_id": task.ID, "event": next})), next.EventID) {
		t.Fatal("MCP write failed")
	}
	if !strings.Contains(string(call("knowledge.get", map[string]any{"task_id": task.ID})), record.Text) {
		t.Fatal("MCP read failed")
	}
	view, err := api.Knowledge(ctx, task.ID)
	if err != nil || len(view.Items) != 1 || view.Items[0].Status != "confirmed" || view.Items[0].EventID != next.EventID || len(view.Superseded) != 1 || len(view.Receipts) != 0 {
		t.Fatalf("read: %+v %v", view, err)
	}
	pack, err := api.ContinuityPackage(ctx, task.ID, "generic")
	if err != nil || pack.Extensions == nil || pack.Extensions.Knowledge == nil || len(pack.Events) != 3 {
		t.Fatalf("incomplete package: %v", err)
	}
	adapters := []adaptersdk.Adapter{generic.Adapter{}, codex.Adapter{}}
	for _, name := range mainstream.SupportedProviders() {
		adapter, err := mainstream.New(name, t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		adapters = append(adapters, adapter)
	}
	for _, adapter := range adapters {
		result, err := adapter.Resume(ctx, adaptersdk.ResumeRequest{Extensions: pack.Extensions, Events: pack.Events, Task: task, Native: &adaptersdk.NativeSession{Provider: "codex", SessionRef: "prior"}})
		if err != nil || result.Mode != "rehydrate" || !strings.Contains(result.Instructions, record.Text) || strings.Contains(result.Instructions, "old-format-CSV") {
			t.Fatalf("%s resume failed: %v", adapter.Name(), err)
		}
	}
	report := newEvent(t, task, owner, b, []string{next.EventID}, protocol.KnowledgeApplied, nil)
	if _, err = api.AppendKnowledge(ctx, report, protocol.KnowledgeReceipt{Applied: []string{first.Event.EventID}}, b.private); err == nil {
		t.Fatal("accepted superseded revision")
	}
	if _, err = api.AppendKnowledge(ctx, report, protocol.KnowledgeReceipt{Applied: []string{next.EventID}}, b.private); err != nil {
		t.Fatal(err)
	}
	view, err = api.Knowledge(ctx, task.ID)
	if err != nil || len(view.Receipts) != 1 || view.Receipts[0] != report.EventID {
		t.Fatal("receipt missing", err)
	}
	t.Logf("PASS: %d adapters, REST, MCP, two devices and one explicit receipt", len(adapters))
}
