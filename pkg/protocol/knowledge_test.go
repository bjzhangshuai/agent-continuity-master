package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestKnowledgeValidationAndProjection(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	task := Task{ID: "t", AccountID: "owner"}
	root := Event{EventID: "root", TaskID: "t", BranchID: "main", AccountID: "owner", Type: "user.input", ContentType: "application/json", Payload: json.RawMessage(`{"value":1}`)}
	base := KnowledgeRecord{KnowledgeProfile, "report.format", "fact", "confirmed", "JSONL", []string{"root"}, []string{}, ""}
	makeEvent := func(id string, k KnowledgeRecord, parents ...string) Event {
		v := root
		v.Type = KnowledgeRecorded
		v.EventID = id
		v.ParentEventIDs = parents
		v.Payload, _ = json.Marshal(k)
		return v
	}
	old := makeEvent("old", base, "root")
	history := []Event{root, old}
	check := func(e Event, h []Event, ok bool) {
		t.Helper()
		if (ValidateKnowledge(task.AccountID, e, h, now) == nil) != ok {
			t.Fatalf("unexpected validation for %s %s", e.EventID, e.Payload)
		}
	}
	check(root, nil, true)
	check(old, history[:1], true)
	for _, bad := range []func(*KnowledgeRecord){
		func(k *KnowledgeRecord) { k.Key = "Bad" }, func(k *KnowledgeRecord) { k.Profile = "v9" }, func(k *KnowledgeRecord) { k.Text = "   " }, func(k *KnowledgeRecord) { k.Text = strings.Repeat("好", 4097) }, func(k *KnowledgeRecord) { k.Kind = "other" }, func(k *KnowledgeRecord) { k.State = "expired" }, func(k *KnowledgeRecord) { k.State = "withdrawn" }, func(k *KnowledgeRecord) { k.Kind = "assumption" }, func(k *KnowledgeRecord) { k.ValidUntil = "wrong" }, func(k *KnowledgeRecord) { k.Supersedes = nil }, func(k *KnowledgeRecord) { k.Evidence = []string{"root", "root"} }, func(k *KnowledgeRecord) { k.Evidence = []string{"missing"} }, func(k *KnowledgeRecord) { k.Supersedes = []string{"root"} }, func(k *KnowledgeRecord) { k.Supersedes = []string{"future"} }, func(k *KnowledgeRecord) { k.Supersedes = []string{"old"}; k.Key = "other" }, func(k *KnowledgeRecord) { k.Supersedes = []string{"old"}; k.State = "proposed" },
	} {
		k := base
		bad(&k)
		check(makeEvent("bad", k, "old"), history, false)
	}
	for _, prefix := range []string{`"state":"confirmed",`, `"STATE":"proposed",`, `"valid_until":null,`, `"valid_until":"",`, `"unknown":true,`} {
		bad := old
		bad.Payload = json.RawMessage("{" + prefix + string(old.Payload[1:]))
		check(bad, history[:1], false)
	}
	for _, f := range []func(*Event){func(e *Event) { e.TaskID = "x" }, func(e *Event) { e.BranchID = "b" }, func(e *Event) { e.ContentType = "application/vnd.agent-continuity.encrypted+json" }, func(e *Event) { e.Payload = nil }, func(e *Event) { e.ParentEventIDs = []string{"missing"} }} {
		bad := root
		f(&bad)
		check(old, []Event{bad}, false)
	}
	guest := old
	guest.AccountID = "guest"
	check(guest, history[:1], false)
	k := base
	k.State = "proposed"
	k.Kind = "next_action"
	other := makeEvent("other", k, "root")
	other.AccountID = "guest"
	check(other, history, true)
	history = append(history, other)
	view := ProjectKnowledge(task, history, now)
	if len(view.Items) != 2 || view.Items[0].Status != "conflict" || view.Items[1].Status != "conflict" {
		t.Fatal(view)
	}
	k = base
	k.Supersedes = []string{"old", "other"}
	k.ValidUntil = now.Format(time.RFC3339)
	newer := makeEvent("new", k, "old", "other")
	check(newer, history, true)
	check(makeEvent("invalid", k, "old"), history, false)
	h := append(history, newer)
	v := ProjectKnowledge(task, h, now)
	if len(v.Items) != 1 || v.Items[0].Status != "expired" || !reflect.DeepEqual(v.Superseded, []string{"old", "other"}) {
		t.Fatal(v)
	}
	if !reflect.DeepEqual(v, ProjectKnowledge(task, []Event{newer, old, root, other}, now)) {
		t.Fatal("order dependent")
	}
	k.State = "withdrawn"
	check(makeEvent("withdraw", k, "old", "other"), history, false)
	k.ValidUntil = ""
	withdrawn := makeEvent("withdraw", k, "old", "other")
	check(withdrawn, history, true)
	if x := ProjectKnowledge(task, append(history, withdrawn), now); len(x.Items) != 1 || x.Items[0].Status != "withdrawn" {
		t.Fatal(x)
	}
	report := root
	report.Type = KnowledgeApplied
	report.EventID = "receipt"
	report.ParentEventIDs = []string{"old", "other"}
	for _, test := range []struct {
		a, p []string
		ok   bool
	}{
		{[]string{}, []string{}, false}, {nil, []string{"old"}, false}, {[]string{"old"}, []string{}, false}, {[]string{}, []string{"old", "other"}, true}, {[]string{}, []string{"bad"}, false},
	} {
		report.Payload, _ = json.Marshal(KnowledgeReceipt{KnowledgeProfile, test.a, test.p})
		check(report, history, test.ok)
	}
	if x := ProjectKnowledge(task, []Event{guest, report}, now); len(x.Unverified) != 1 || len(x.Receipts) != 1 {
		t.Fatal(x)
	}
}
