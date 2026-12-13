package httpapi

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/adapter/generic"
	"github.com/agent-continuity/agent-continuity-master/internal/reconcile"
	"github.com/agent-continuity/agent-continuity-master/pkg/adaptersdk"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

// Legacy drafts remain verifiable but never become confirmed v1 knowledge.
func TestKnowledgeDraftRoundTrip(t *testing.T) {
	f := newFixture(t)
	account, token := f.account("demo-writer")
	a, key := f.device(token, account, "writer")
	b, priv := f.device(token, account, "reader")
	_, outside := f.account("outside")
	call := func(method, path, auth string, body any, want int) []byte {
		t.Helper()
		status, data := f.request(method, path, auth, body, nil)
		if status != want {
			t.Fatalf("%s %s: got %d, expected %d", method, path, status, want)
		}
		return data
	}
	task := decode[protocol.Task](t, call("POST", "/v1/tasks", token, map[string]string{"title": "导出格式", "objective": "交接报表导出规则并补测试"}, 201))
	now := time.Now().UTC().Truncate(time.Millisecond)
	hello := protocol.SyncHelloRequest{ProtocolVersions: []string{"1.0"}, Capabilities: []string{"cursor_pull", "agent-continuity/knowledge/draft-1"}, DeviceID: b.ID, ClientVersion: "fixture", Timestamp: now, Nonce: "demo-reader-nonce-01"}
	if err := protocol.SignPortableSyncHello(&hello, priv); err != nil {
		t.Fatal(err)
	}
	negotiated := decode[protocol.SyncHelloResponse](t, call("POST", "/v1/sync/hello", token, hello, 200))
	if len(negotiated.Capabilities) != 1 || negotiated.Capabilities[0] != "cursor_pull" {
		t.Fatal("draft must not be advertised as a sync capability")
	}
	call("POST", "/v1/sync/hello", token, hello, 409)
	const k = "knowledge.recorded"
	steps := []struct{ id, kind, body string }{
		{"ev_request", "user.input", `{"text":"报表先按 CSV 导出。"}`},
		{"ev_decision", "decision.recorded", `{"choice":"CSV","reason":"初版需求"}`},
		{"ev_old", k, `{"profile":"agent-continuity/knowledge/draft-1","key":"report.format","kind":"constraint","state":"confirmed","text":"按 CSV 导出。","evidence_event_ids":["ev_request","ev_decision"],"supersedes_event_ids":[]}`},
		{"ev_change", "user.input", `{"text":"改用 JSONL，每行一条记录，增加两行样例测试。"}`},
		{"ev_current", k, `{"profile":"agent-continuity/knowledge/draft-1","key":"report.format","kind":"constraint","state":"confirmed","text":"按 JSONL 导出，每行一条记录。","evidence_event_ids":["ev_change"],"supersedes_event_ids":["ev_old"]}`},
		{"ev_progress", "progress.updated", `{"done":"已记录新格式","pending":"增加两行样例测试"}`},
		{"ev_next", k, `{"profile":"agent-continuity/knowledge/draft-1","key":"report.test","kind":"next_action","state":"proposed","text":"用两条记录验证 JSONL 能逐行解析。","evidence_event_ids":["ev_change","ev_progress"],"supersedes_event_ids":[]}`},
	}
	var events []protocol.Event
	for i, step := range steps {
		parents := []string{}
		if i > 0 {
			parents = append(parents, steps[i-1].id)
		}
		at := now.Add(time.Duration(i-len(steps)) * time.Second)
		e := protocol.Event{EventID: step.id, TaskID: task.ID, BranchID: "main", AccountID: account.ID, DeviceID: a.ID, ParentEventIDs: parents,
			LogicalTime: protocol.HLC{WallTimeMS: at.UnixMilli(), Node: a.ID}, DeviceSequence: uint64(i + 1), Type: step.kind, SchemaVersion: protocol.SchemaVersion, ContentType: "application/json", Payload: json.RawMessage(step.body), CreatedAtClient: at, IdempotencyKey: step.id}
		e.ContentDigest = protocol.Digest(e.Payload)
		if err := protocol.SignPortableEvent(&e, key); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	batch := protocol.SyncPushRequest{DeviceID: a.ID, Events: events}
	for attempt := 0; attempt < 2; attempt++ {
		pushed := decode[protocol.SyncPushResponse](t, call("POST", "/v1/sync/push", token, batch, 200))
		if len(pushed.Acknowledgements) != len(events) {
			t.Fatal("incomplete acks")
		}
		for _, ack := range pushed.Acknowledgements {
			if !ack.Accepted || ack.Duplicate != (attempt == 1) {
				t.Fatalf("bad ack: %+v", ack)
			}
		}
	}
	bad := events[4]
	bad.Payload = json.RawMessage(`{"text":"changed"}`)
	bad.ContentDigest = protocol.Digest(bad.Payload)
	call("POST", "/v1/tasks/"+task.ID+"/events", token, bad, 401)
	path := "/v1/tasks/" + task.ID + "/continuity-package?agent=generic"
	call("GET", path, outside, nil, 403)
	raw := call("GET", path, token, nil, 200)
	pack := decode[protocol.ContinuityPackage](t, raw)
	if pack.Task.EventCount != 7 || pack.TargetAgent != "generic" || len(pack.Events) != len(events) || len(pack.Snapshots) != 1 {
		t.Fatal("incomplete handoff")
	}
	snapshot := pack.Snapshots[0]
	if reconcile.VerifySnapshot(snapshot) != nil || len(snapshot.State.Decisions) != 1 || snapshot.State.Decisions[0].EventID != "ev_decision" || len(snapshot.State.Progress) == 0 {
		t.Fatal("unexpected core snapshot")
	}
	pull := protocol.SyncPullRequest{DeviceID: b.ID, Tasks: []protocol.SyncPullCursor{{TaskID: task.ID, IncludePayload: true}}}
	result := decode[protocol.SyncPullResponse](t, call("POST", "/v1/sync/pull", token, pull, 200))
	if len(result.Batches) != 1 || len(result.Batches[0].Events) != len(events) || len(result.Devices) != 1 || result.Devices[0].PublicKey != a.PublicKey {
		t.Fatal("incomplete device sync")
	}
	for _, copy := range [][]protocol.Event{pack.Events, result.Batches[0].Events} {
		for i, e := range copy {
			if e.EventID != events[i].EventID || !bytes.Equal(e.Payload, events[i].Payload) || protocol.ValidateEvent(e, now) != nil || protocol.VerifyEventSignature(e, a.PublicKey) != nil {
				t.Fatalf("lost signed event %d", i)
			}
		}
	}
	restored, err := (generic.Adapter{}).Resume(t.Context(), adaptersdk.ResumeRequest{Task: pack.Task, Events: pack.Events})
	if err != nil || restored.Mode != "rehydrate" || !bytes.Contains([]byte(restored.Instructions), []byte("ev_current")) {
		t.Fatal("generic rehydrate lost evidence")
	}
	if dest := os.Getenv("CONTINUITY_KNOWLEDGE_FIXTURE"); dest != "" {
		// Synthetic accounts only. Export the response and public verification key.
		data, err := json.Marshal(map[string]any{"public_key": a.PublicKey, "package": json.RawMessage(raw)})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(dest, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKnowledgeV1Contract(t *testing.T) {
	f := newFixture(t)
	owner, token := f.account("owner")
	guest, gToken := f.account("editor")
	_, outside := f.account("outsider")
	a, priv := f.device(token, owner, "owner")
	b, bpriv := f.device(gToken, guest, "writer")
	call := func(m, path, auth string, body any, want int) []byte {
		t.Helper()
		code, raw := f.request(m, path, auth, body, nil)
		if code != want {
			t.Fatalf("%s %s: %d want %d %s", m, path, code, want, raw)
		}
		return raw
	}
	task := decode[protocol.Task](t, call("POST", "/v1/tasks", token, map[string]string{"title": "handoff", "objective": "agreement"}, 201))
	if err := f.api.store.PutTaskPermission(t.Context(), protocol.TaskPermission{TaskID: task.ID, AccountID: guest.ID, Permission: protocol.PermissionWrite, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	hello := protocol.SyncHelloRequest{ProtocolVersions: []string{"1.0"}, Capabilities: []string{protocol.KnowledgeCapability, "future"}, DeviceID: b.ID, ClientVersion: "test", Timestamp: now, Nonce: "knowledge-stable-01"}
	if err := protocol.SignPortableSyncHello(&hello, bpriv); err != nil {
		t.Fatal(err)
	}
	caps := decode[protocol.SyncHelloResponse](t, call("POST", "/v1/sync/hello", gToken, hello, 200)).Capabilities
	if len(caps) != 1 || caps[0] != protocol.KnowledgeCapability {
		t.Fatal(caps)
	}
	path := "/v1/tasks/" + task.ID
	call("GET", path+"/knowledge", "", nil, 401)
	call("GET", path+"/knowledge", outside, nil, 403)
	call("GET", path+"/knowledge", token, nil, 200)
	makeEvent := func(id, kind string, seq uint64, parents []string, body any, editor bool) protocol.Event {
		payload, _ := json.Marshal(body)
		e := protocol.Event{TaskID: task.ID, BranchID: "main", EventID: id, Type: kind, ParentEventIDs: parents, DeviceID: a.ID, AccountID: owner.ID, DeviceSequence: seq, SchemaVersion: protocol.SchemaVersion, ContentType: "application/json", LogicalTime: protocol.HLC{WallTimeMS: now.UnixMilli(), Node: a.ID}, Payload: payload, ContentDigest: protocol.Digest(payload), CreatedAtClient: now, IdempotencyKey: id}
		key := priv
		if editor {
			key = bpriv
			e.DeviceID = b.ID
			e.LogicalTime.Node = b.ID
			e.AccountID = guest.ID
		}
		if err := protocol.SignPortableEvent(&e, key); err != nil {
			t.Fatal(err)
		}
		return e
	}
	root := makeEvent("ev_1", "user.input", 1, []string{}, map[string]string{"text": "JSONL"}, false)
	call("POST", path+"/events", token, root, 201)
	k := protocol.KnowledgeRecord{Profile: protocol.KnowledgeProfile, Key: "file.format", Kind: "fact", State: "confirmed", Text: "JSONL", Evidence: []string{"ev_1"}, Supersedes: []string{}}
	bad := makeEvent("ev_bad", protocol.KnowledgeRecorded, 1, []string{root.EventID}, k, true)
	call("POST", path+"/events", gToken, bad, 400)
	acks := decode[protocol.SyncPushResponse](t, call("POST", "/v1/sync/push", gToken, protocol.SyncPushRequest{DeviceID: b.ID, Events: []protocol.Event{bad}}, 200)).Acknowledgements
	if len(acks) != 1 || acks[0].Accepted || acks[0].ErrorCode != "invalid_knowledge" {
		t.Fatal(acks)
	}
	k.State = "proposed"
	proposed := makeEvent("ev_2", protocol.KnowledgeRecorded, 1, []string{root.EventID}, k, true)
	call("POST", path+"/events", gToken, proposed, 201)
	k.State = "confirmed"
	k.Supersedes = []string{"ev_2"}
	ok := makeEvent("ev_3", protocol.KnowledgeRecorded, 2, []string{"ev_2"}, k, false)
	mcp := func(name string, event *protocol.Event) []byte {
		args := map[string]any{"task_id": task.ID}
		if event != nil {
			args["event"] = event
		}
		return call("POST", "/v1/mcp", token, map[string]any{"jsonrpc": "2.0", "method": "tools/call", "id": 1, "params": map[string]any{"name": name, "arguments": args}}, 200)
	}
	if !bytes.Contains(mcp("knowledge.append", &ok), []byte("ev_3")) || !bytes.Contains(mcp("knowledge.get", nil), []byte("confirmed")) {
		t.Fatal("MCP handoff")
	}
	receipt := makeEvent("ev_4", protocol.KnowledgeApplied, 2, []string{"ev_3"}, protocol.KnowledgeReceipt{Profile: protocol.KnowledgeProfile, Applied: []string{"ev_3"}, Pending: []string{}}, true)
	call("POST", path+"/events", gToken, receipt, 201)
	v := decode[protocol.KnowledgeView](t, call("GET", path+"/knowledge", gToken, nil, 200))
	if len(v.Items) != 1 || v.Items[0].Status != "confirmed" || len(v.Receipts) != 1 || v.Receipts[0] != receipt.EventID {
		t.Fatalf("%+v", v)
	}
	raw := call("GET", path+"/continuity-package", gToken, nil, 200)
	if dest := os.Getenv("CONTINUITY_KNOWLEDGE_V1_FIXTURE"); dest != "" {
		if err := os.WriteFile(dest, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
func TestDeploymentLicenseAPI(t *testing.T) {
	f := newFixture(t)
	t.Setenv("CONTINUITY_LICENSE_CONFIG_FILE", "")
	operator := map[string]string{"X-Bootstrap-Token": f.bootstrap}
	if status, _ := f.request("GET", "/v1/license", "", nil, nil); status != 403 {
		t.Fatal(status)
	}
	status, data := f.request("GET", "/v1/license", "", nil, operator)
	if status != 200 || !bytes.Contains(data, []byte(`"edition":"trial"`)) || bytes.Contains(data, []byte("token")) {
		t.Fatal(status)
	}
	for _, test := range []struct {
		file string
		code int
	}{{"", 409}, {t.TempDir() + "/missing", 502}} {
		t.Setenv("CONTINUITY_LICENSE_CONFIG_FILE", test.file)
		if code, _ := f.request("POST", "/v1/license/refresh", "", nil, operator); code != test.code {
			t.Fatal(code)
		}
	}
}
