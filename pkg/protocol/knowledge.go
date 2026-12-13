package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	KnowledgeProfile    = "agent-continuity/knowledge/1"
	KnowledgeCapability = "knowledge_v1"
	KnowledgeRecorded   = "knowledge.recorded"
	KnowledgeApplied    = "knowledge.applied"
)

var ErrKnowledge = errors.New("invalid knowledge revision or references")
var knowledgeKey = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,95}$`)

type KnowledgeRecord struct {
	Profile    string   `json:"profile"`
	Key        string   `json:"key"`
	Kind       string   `json:"kind"`
	State      string   `json:"state"`
	Text       string   `json:"text"`
	Evidence   []string `json:"evidence_event_ids"`
	Supersedes []string `json:"supersedes_event_ids"`
	ValidUntil string   `json:"valid_until,omitempty"`
}

// A receipt reports an explicit host action. Reading a package never creates one.
type KnowledgeReceipt struct {
	Profile string   `json:"profile"`
	Applied []string `json:"applied_event_ids"`
	Pending []string `json:"pending_event_ids"`
}
type KnowledgeItem struct {
	KnowledgeRecord
	EventID   string `json:"event_id"`
	BranchID  string `json:"branch_id"`
	AccountID string `json:"account_id"`
	DeviceID  string `json:"device_id"`
	Status    string `json:"status"`
}
type KnowledgeView struct {
	Profile     string          `json:"profile"`
	TaskID      string          `json:"task_id"`
	GeneratedAt time.Time       `json:"generated_at"`
	Items       []KnowledgeItem `json:"items"`
	Superseded  []string        `json:"superseded_event_ids,omitempty"`
	Unverified  []string        `json:"unverified_event_ids,omitempty"`
	Receipts    []string        `json:"receipt_event_ids,omitempty"`
}

func IsKnowledge(e Event) bool { return e.Type == KnowledgeRecorded || e.Type == KnowledgeApplied }

// The payload is flat. Reject duplicate keys and case aliases that other JSON
// decoders might interpret differently, including null for optional strings.
func strictFields(raw []byte, dst any, fields ...string) bool {
	if !utf8.Valid(raw) || json.Unmarshal(raw, dst) != nil {
		return false
	}
	allowed := make(map[string]bool)
	for _, f := range fields {
		allowed[f] = true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, _ := dec.Token(); tok != json.Delim('{') {
		return false
	}
	for dec.More() {
		k, _ := dec.Token()
		key, _ := k.(string)
		var val json.RawMessage
		if !allowed[key] || dec.Decode(&val) != nil || bytes.Equal(val, []byte("null")) {
			return false
		}
		delete(allowed, key)
	}
	return true
}

func refs(ids []string) bool {
	if ids == nil || len(ids) > 32 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func record(e Event) (KnowledgeRecord, bool) {
	var k KnowledgeRecord
	if e.Type != KnowledgeRecorded || e.ContentType != "application/json" || !strictFields(e.Payload, &k, "profile", "key", "kind", "state", "text", "evidence_event_ids", "supersedes_event_ids", "valid_until") ||
		k.Profile != KnowledgeProfile || !knowledgeKey.MatchString(k.Key) || strings.TrimSpace(k.Text) == "" || utf8.RuneCountInString(k.Text) > 4096 ||
		!refs(k.Evidence) || len(k.Evidence) == 0 || !refs(k.Supersedes) {
		return k, false
	}
	switch k.Kind {
	case "fact", "constraint", "decision":
	case "assumption", "open_question", "next_action":
		if k.State == "confirmed" {
			return k, false
		}
	default:
		return k, false
	}
	if k.ValidUntil != "" {
		if _, err := time.Parse(time.RFC3339Nano, k.ValidUntil); err != nil || !strings.HasSuffix(k.ValidUntil, "Z") {
			return k, false
		}
	} else {
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(e.Payload, &raw)
		if raw["valid_until"] != nil {
			return k, false
		}
	}
	switch k.State {
	case "confirmed":
		return k, true
	case "proposed":
		return k, len(k.Supersedes) == 0
	case "withdrawn":
		return k, len(k.Supersedes) > 0 && k.ValidUntil == ""
	}
	return k, false
}

// ValidateKnowledge is called after device verification, inside the task's
// append lock, and after duplicate detection. Non-knowledge events pay no cost.
func ValidateKnowledge(owner string, e Event, history []Event, now time.Time) error {
	if !IsKnowledge(e) {
		return nil
	}
	if e.Type == KnowledgeRecorded {
		var h struct {
			Profile string `json:"profile"`
		}
		if json.Unmarshal(e.Payload, &h) == nil && h.Profile == "agent-continuity/knowledge/draft-1" {
			return nil
		}
	}
	index := make(map[string]*Event, len(history))
	for i := range history {
		v := &history[i]
		if v.TaskID == e.TaskID {
			index[v.EventID] = v
		}
	}
	// Walk only causal predecessors, never unrelated heads or another branch.
	ancestors := map[string]*Event{}
	stack := append([]string(nil), e.ParentEventIDs...)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if ancestors[id] != nil {
			continue
		}
		v := index[id]
		if v == nil || id == e.EventID {
			return ErrKnowledge
		}
		if v.BranchID != e.BranchID {
			continue
		}
		ancestors[id] = v
		stack = append(stack, v.ParentEventIDs...)
	}
	if e.Type == KnowledgeApplied {
		var r KnowledgeReceipt
		if e.ContentType != "application/json" || !strictFields(e.Payload, &r, "profile", "applied_event_ids", "pending_event_ids") || r.Profile != KnowledgeProfile || !refs(r.Applied) || !refs(r.Pending) || len(r.Applied)+len(r.Pending) == 0 {
			return ErrKnowledge
		}
		statuses := map[string]string{}
		for _, item := range ProjectKnowledge(Task{ID: e.TaskID, AccountID: owner}, history, now).Items {
			statuses[item.EventID] = item.Status
		}
		for _, id := range r.Applied {
			if ancestors[id] == nil || statuses[id] != "confirmed" {
				return ErrKnowledge
			}
		}
		for _, id := range r.Pending {
			if ancestors[id] == nil || (statuses[id] != "proposed" && statuses[id] != "conflict") {
				return ErrKnowledge
			}
		}
		return nil
	}
	k, ok := record(e)
	if !ok || (k.State != "proposed" && e.AccountID != owner) {
		return ErrKnowledge
	}
	for _, id := range k.Evidence {
		v := ancestors[id]
		if v == nil || v.ContentType == "application/vnd.agent-continuity.encrypted+json" || len(v.Payload) == 0 || string(v.Payload) == "null" {
			return ErrKnowledge
		}
	}
	for _, id := range k.Supersedes {
		v := ancestors[id]
		if v == nil {
			return ErrKnowledge
		}
		old, valid := record(*v)
		if !valid || old.Key != k.Key {
			return ErrKnowledge
		}
	}
	return nil
}

// ProjectKnowledge consumes accepted, authenticated task history. It is not
// a signature verifier for untrusted imports. A replacement stays effective
// even after its own expiry. Arrival and client timestamps never break ties.
func ProjectKnowledge(task Task, history []Event, now time.Time) KnowledgeView {
	view := KnowledgeView{Profile: KnowledgeProfile, TaskID: task.ID, GeneratedAt: now.UTC(), Items: []KnowledgeItem{}}
	type topic struct{ branch, key string }
	replaced := map[string]bool{}
	counts := map[topic]int{}
	for _, e := range history {
		if !IsKnowledge(e) || e.TaskID != task.ID {
			continue
		}
		if e.Type == KnowledgeApplied {
			view.Receipts = append(view.Receipts, e.EventID)
			continue
		}
		k, ok := record(e)
		if !ok || (k.State != "proposed" && e.AccountID != task.AccountID) {
			view.Unverified = append(view.Unverified, e.EventID)
			continue
		}
		for _, id := range k.Supersedes {
			replaced[id] = true
		}
		view.Items = append(view.Items, KnowledgeItem{KnowledgeRecord: k, EventID: e.EventID, BranchID: e.BranchID, AccountID: e.AccountID, DeviceID: e.DeviceID, Status: k.State})
	}
	active := view.Items[:0]
	for _, item := range view.Items {
		if replaced[item.EventID] {
			view.Superseded = append(view.Superseded, item.EventID)
			continue
		}
		if until, err := time.Parse(time.RFC3339Nano, item.ValidUntil); err == nil && !now.Before(until) {
			item.Status = "expired"
		}
		counts[topic{item.BranchID, item.Key}]++
		active = append(active, item)
	}
	view.Items = active
	for i, item := range view.Items {
		if counts[topic{item.BranchID, item.Key}] > 1 {
			view.Items[i].Status = "conflict"
		}
	}
	sort.Slice(view.Items, func(i, j int) bool { return view.Items[i].EventID < view.Items[j].EventID })
	sort.Strings(view.Superseded)
	sort.Strings(view.Unverified)
	sort.Strings(view.Receipts)
	return view
}
