//go:build device_e2e

package e2e

import (
	"github.com/agent-continuity/agent-continuity-master/pkg/client"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
	"os"
	"testing"
)

// Run by the opt-in six-language Rancher Desktop journey only.
func TestSDKKnowledgeRelay(t *testing.T) {
	id := os.Getenv("ACP_LIVE_TASK")
	if id == "" {
		t.Skip("requires CONTINUITY_ALL_SDKS=1 device fixture")
	}
	api := client.New(os.Getenv("ACP_LIVE_URL"), os.Getenv("ACP_LIVE_TOKEN"))
	ctx := t.Context()
	pack, err := api.ContinuityPackage(ctx, id, "generic")
	if err != nil {
		t.Fatal(err)
	}
	v := pack.Extensions.Knowledge
	if len(pack.Events) != 10 || len(v.Receipts) != 4 || len(v.Items) != 4 {
		t.Fatalf("unexpected handoff: %d events, %d receipts, %d items", len(pack.Events), len(v.Receipts), len(v.Items))
	}
	var applied, pending []string
	for _, item := range v.Items {
		switch item.Status {
		case "confirmed":
			if item.Key != "report.format" || item.Text != "JSONL" {
				t.Fatal(item)
			}
			applied = append(applied, item.EventID)
		case "proposed":
			pending = append(pending, item.EventID)
		default:
			t.Fatal(item)
		}
	}
	if len(applied) != 1 || len(pending) != 3 {
		t.Fatal("lost candidate review")
	}
	owner := protocol.Account{ID: os.Getenv("ACP_LIVE_ACCOUNT")}
	dev := registerDevice(t, ctx, api, owner, "Go final reviewer")
	r := newEvent(t, pack.Task, owner, dev, pack.Task.HeadEventIDs, protocol.KnowledgeApplied, nil)
	if _, err = api.AppendKnowledge(ctx, r, protocol.KnowledgeReceipt{Applied: applied, Pending: pending}, dev.private); err != nil {
		t.Fatal(err)
	}
	final, err := api.Knowledge(ctx, id)
	if err != nil || len(final.Receipts) != 5 {
		t.Fatal("missing final receipt", err)
	}
	t.Log("PASS: six device SDKs, one confirmed constraint, three proposals and five explicit receipts")
}
