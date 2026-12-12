package e2e

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/pkg/client"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func TestPlanJourney(t *testing.T) {
	base, boot := os.Getenv("CONTINUITY_E2E_URL"), os.Getenv("CONTINUITY_E2E_BOOTSTRAP_TOKEN")
	if base == "" || boot == "" {
		t.Skip("local E2E server required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	owner, token := createAccount(t, base, boot, "plans-"+time.Now().Format("150405"))
	api := client.New(base, token)
	status := func() protocol.PlansResponse {
		v, e := api.Plans(ctx, "")
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	v := status()
	if !v.TestMode || v.Catalog.Version != "demo-v2" || len(v.Catalog.Offers) == 0 {
		t.Skip("requires demo catalog")
	}
	device := registerDevice(t, ctx, api, owner, "plan-device")
	task, e := api.CreateTask(ctx, "Plan test", "Exercise metered continuity", device.device.ID)
	if e != nil {
		t.Fatal(e)
	}
	var a protocol.BillingAccount
	if e = api.Do(ctx, "POST", "/v1/billing/accounts", map[string]string{"plan": "pro", "currency": "CNY"}, &a); e != nil {
		t.Fatal(e)
	}
	if status().Status.Effective.DailyMessages != 10 {
		t.Fatal("legacy label granted a paid plan")
	}
	var events []protocol.Event
	parents := []string{}
	for i := 0; i < 11; i++ {
		ev := newEvent(t, task, owner, device, parents, "agent.output", map[string]int{"message": i})
		events = append(events, ev)
		parents = []string{ev.EventID}
	}
	push := protocol.SyncPushRequest{DeviceID: device.device.ID, Events: events}
	for i := 0; i < 2; i++ {
		res, e := api.SyncPush(ctx, push)
		if e != nil || len(res.Acknowledgements) != 11 {
			t.Fatalf("sync %v %v", res, e)
		}
		for j, ack := range res.Acknowledgements {
			if j < 10 && (!ack.Accepted || ack.Duplicate != (i == 1)) || j == 10 && (ack.Accepted || ack.ErrorCode != "message_quota_exceeded") {
				t.Fatalf("sync ack %d %+v", j, ack)
			}
		}
	}
	if status().Status.Used != 10 {
		t.Fatal("duplicate billed")
	}
	order := func(id string, q int64) (string, string) {
		t.Helper()
		in := protocol.PlanOrder{PlanID: id, Version: v.Catalog.Version, BillingAccountID: a.ID, Quantity: q}
		before := len(status().Status.Grants)
		d, e := api.OrderPlan(ctx, in, "buy-plan-"+id)
		if e != nil {
			t.Fatal(e)
		}
		again, e := api.OrderPlan(ctx, in, "buy-plan-"+id)
		if e != nil || d.Invoice.ID != again.Invoice.ID || len(status().Status.Grants) != before {
			t.Fatalf("order idempotency %s %v", id, e)
		}
		p, e := api.CreatePayment(ctx, d.Invoice.ID, "demo", "pay-plan-"+id)
		if e != nil {
			t.Fatal(e)
		}
		path := "/v1/billing/invoices/" + d.Invoice.ID + "/payments/" + p.Payment.ID + "/simulate"
		var paid protocol.BillingDocument
		if e = api.Do(ctx, "POST", path, map[string]string{"outcome": "succeeded"}, &paid); e != nil || paid.Invoice.Status != "paid" {
			t.Fatalf("simulation %s %v", id, e)
		}
		if len(status().Status.Grants) != before+1 {
			t.Fatalf("grant missing %s", id)
		}
		return d.Invoice.ID, p.Payment.ID
	}
	order("message", 2)
	if _, e = api.AppendEvent(ctx, events[10]); e != nil || status().Status.Effective.Credits != 1 {
		t.Fatalf("credit %v", e)
	}
	inv, pay := order("sync-100", 1)
	if status().Status.Effective.DailyMessages != 100 {
		t.Fatal("upgrade missing")
	}
	if _, e = api.RequestRefund(ctx, inv, pay, 900, "test cancellation", "cancel-sync-plan"); e != nil {
		t.Fatal(e)
	}
	if status().Status.Effective.DailyMessages != 10 {
		t.Fatal("refund did not suspend")
	}
	order("speed-5", 1)
	if status().Status.Effective.Bandwidth != 5<<20 {
		t.Fatal("speed entitlement missing")
	}
	if v.Cloud {
		order("cloud-10", 1)
		body, _ := json.Marshal(map[string]string{"artifact_id": "pkg", "version_id": "v1", "content_base64": "SGVsbG8=", "content_type": "text/plain", "filename": "plan.txt"})
		for range 2 {
			request(t, "POST", base+"/v1/tasks/"+task.ID+"/contents", token, body, map[string]string{"Content-Type": "application/json"}, 201)
		}
		st := status().Status
		if st.Reserved != 5 || st.Effective.CloudBytes != (64<<20)+(10<<30) {
			t.Fatalf("storage %+v", st)
		}
	}
	if v.Bots {
		if _, e = api.SubmitBot(ctx, task.ID, "expert", "hello", "test-expert"); e == nil {
			t.Fatal("unpaid expert allowed")
		}
		order("bot-expert", 1)
		order("bot-slots", 1)
		order("group-slots", 1)
		order("bot-tokens", 1)
		order("bot-budget", 1)
		granted := status().Status.Effective
		if granted.Bots != 25 || granted.Rooms != 20 || granted.Tokens != 4030000 || granted.Cost != 40100000 {
			t.Fatal("resource packages", granted)
		}
		for _, bot := range []string{"expert", "group", "companion"} {
			turn, e := api.SubmitBot(ctx, task.ID, bot, "hello", "message-"+bot)
			if e != nil {
				t.Fatal(e)
			}
			retry, e := api.SubmitBot(ctx, task.ID, bot, "hello", "message-"+bot)
			if e != nil || turn.ID != retry.ID {
				t.Fatal("retry", e)
			}
			for i := 0; i < 40 && turn.Status != "completed"; i++ {
				time.Sleep(150 * time.Millisecond)
				turn, e = api.BotTurn(ctx, task.ID, turn.ID)
				if e != nil {
					t.Fatal(e)
				}
			}
			if turn.Reply == "" {
				t.Fatalf("no reply %+v", turn)
			}
		}
		pack, e := api.ContinuityPackage(ctx, task.ID, "generic")
		if e != nil || len(pack.BotTurns) != 3 || status().Status.Replies != 3 {
			t.Fatalf("bot continuation %d %v", len(pack.BotTurns), e)
		}
		path := "/v1/tasks/" + task.ID
		var response map[string]any
		for i, id := range []string{"database", "lead"} {
			peer := []string{}
			if i == 1 {
				peer = []string{"database"}
			}
			profile := map[string]any{"id": id, "name": id, "role": "expert", "group": true, "domain": "database", "models": []string{"specialist"}, "team": peer, "published": true, "knowledge": true}
			if err := api.Do(ctx, "PUT", path+"/bot-studio", map[string]any{"version": i, "profile": profile}, &response); err != nil {
				t.Fatal(err)
			}
		}
		lib := map[string]any{"version": 0, "documents": []map[string]string{{"id": "doc", "title": "Operations", "text": "Bluebird maintenance window is Monday."}}}
		if err := api.Do(ctx, "PUT", path+"/bot-knowledge", lib, &response); err != nil {
			t.Fatal(err)
		}
		var files []protocol.BotAttachment
		if v.Cloud {
			files = []protocol.BotAttachment{{ID: "pkg", Version: "v1"}}
		}
		turn, err := api.SubmitBotMedia(ctx, task.ID, "lead", "Bluebird maintenance window", "ask-team", files)
		if err != nil {
			t.Fatal(err)
		}
		for range 50 {
			time.Sleep(120 * time.Millisecond)
			turn, err = api.BotTurn(ctx, task.ID, turn.ID)
			if err != nil {
				t.Fatal(err)
			}
			if turn.Status == "completed" || turn.Status == "failed" {
				break
			}
		}
		used := status().Status
		if len(turn.Participants) != 1 || len(turn.Usage) != 2 || turn.Status != "completed" || len(turn.Sources) != 1 || used.Replies != 4 || used.Tokens == 0 || used.Cost == 0 {
			t.Fatalf("team result %+v usage %+v", turn, used)
		}
		t.Logf("published team, private retrieval, %d media, %d calls, %d tokens, %d micro-CNY", len(files), len(turn.Usage), used.Tokens, used.Cost)
	}
	t.Logf("paid sync, credit, refund, bandwidth, cloud=%t bots=%t", v.Cloud, v.Bots)
}
