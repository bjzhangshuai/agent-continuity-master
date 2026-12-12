package httpapi

import (
	"context"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/billing"
	"github.com/agent-continuity/agent-continuity-master/internal/bots"
	"github.com/agent-continuity/agent-continuity-master/internal/payments"
	"github.com/agent-continuity/agent-continuity-master/internal/tenancy"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func TestPlanTenantPayerIsolation(t *testing.T) {
	f := newFixtureWithOptions(t, WithPayments(payments.NewRegistry(payments.Demo{}), billing.DemoPriceBook(), "http://127.0.0.1:18080"))
	groupOwner, gt := f.account("parent")
	childOwner, ct := f.account("child")
	viewer, vt := f.account("viewer")
	f.api.platformAdmins = map[string]bool{groupOwner.ID: true}
	group := portalOrg(t, f, gt, "plan-group", "", groupOwner.ID)
	child := portalOrg(t, f, gt, "plan-child", group.ID, childOwner.ID)
	portalMember(t, f, ct, child.ID, viewer.ID, "viewer")
	b := decode[protocol.BillingAccount](t, portalWant(t, f, "POST", "/v1/portal/tenants/"+child.ID+"/billing-account", ct, map[string]string{"currency": "CNY"}, 201))
	mandate := decode[tenancy.Mandate](t, portalWant(t, f, "POST", "/v1/portal/mandates", ct, map[string]string{"tenant_id": child.ID, "payer_tenant_id": group.ID}, 201))
	portalWant(t, f, "POST", "/v1/portal/mandates/"+mandate.ID+"/accept", gt, nil, 200)
	order := protocol.PlanOrder{PlanID: "sync-100", Quantity: 1, OrganizationID: child.ID, BillingAccountID: b.ID, Version: "demo-v2"}
	const orders = "/v1/billing/plan-orders"
	for _, token := range []string{gt, vt} {
		portalWant(t, f, "POST", orders, token, order, 403)
	}
	planStatus := func(token, id string) protocol.PlanStatus {
		v := decode[protocol.PlansResponse](t, portalWant(t, f, "GET", "/v1/billing/plans?organization_id="+id, token, nil, 200))
		return v.Status
	}
	portalWant(t, f, "GET", "/v1/billing/plans?organization_id="+child.ID, gt, nil, 403)
	order.Version = "stale"
	portalWant(t, f, "POST", orders, ct, order, 400)
	order.Version = "demo-v2"
	order.PlanID = "cloud-10"
	portalWant(t, f, "POST", orders, ct, order, 400)
	order.PlanID = "sync-100"
	d := decode[protocol.BillingDocument](t, portalWant(t, f, "POST", orders, ct, order, 201))
	if d.Invoice.PayerOrganizationID != group.ID || d.Invoice.PaymentMandateID != mandate.ID || d.Invoice.AmountMinor != 900 || planStatus(ct, child.ID).Effective.DailyMessages != 10 {
		t.Fatal("incorrect scope or granted before payment")
	}
	order.PlanID = "sync-1000"
	portalWant(t, f, "POST", orders, ct, order, 409)
	path := "/v1/billing/invoices/" + d.Invoice.ID + "/payments"
	p := decode[struct {
		Payment protocol.BillingPayment `json:"payment"`
	}](t, portalWant(t, f, "POST", path, gt, map[string]string{"provider": "demo"}, 201))
	portalWant(t, f, "POST", path+"/"+p.Payment.ID+"/simulate", gt, map[string]string{"outcome": "succeeded"}, 200)
	if planStatus(ct, child.ID).Effective.DailyMessages != 100 || planStatus(gt, group.ID).Effective.DailyMessages != 10 || planStatus(ct, "").Effective.DailyMessages != 10 {
		t.Fatal("rights must follow the consuming tenant")
	}
}

func TestBotAPIAndTransferGuard(t *testing.T) {
	f := newFixtureWithOptions(t, func(s *Server) {
		b, e := bots.New(s.store, `{"demo_enabled":true}`)
		if e != nil {
			t.Fatal(e)
		}
		WithBots(b)(s)
	})
	_, token := f.account("bot-owner")
	task := decode[protocol.Task](t, portalWant(t, f, "POST", "/v1/tasks", token, map[string]string{"title": "bot", "objective": "test"}, 201))
	base := "/v1/tasks/" + task.ID
	msg := map[string]string{"text": "hello"}
	portalWant(t, f, "POST", base+"/bots/expert/messages", token, msg, 403)
	turn := decode[protocol.BotTurn](t, portalWant(t, f, "POST", base+"/bots/companion/messages", token, msg, 202))
	ctx := context.Background()
	if e := f.api.bots.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	out := decode[protocol.BotTurn](t, portalWant(t, f, "GET", base+"/bot-turns/"+turn.ID, token, nil, 200))
	if out.Reply == "" || out.Status != "completed" {
		t.Fatal(out)
	}
	msg["text"] = "different"
	portalWant(t, f, "POST", base+"/bots/companion/messages", token, msg, 409)
	pack := decode[protocol.ContinuityPackage](t, portalWant(t, f, "GET", base+"/continuity-package", token, nil, 200))
	if len(pack.BotTurns) != 1 {
		t.Fatal(pack.BotTurns)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if e := (transfer{ctx: c, store: f.api.store, account: "test"}).wait(65536); e != context.Canceled {
		t.Fatal(e)
	}
	started := time.Now()
	if e := (transfer{ctx: ctx, store: f.api.store, account: "other"}).wait(32768); e != nil || time.Since(started) < 55*time.Millisecond {
		t.Fatal("transfer not limited", e)
	}
}

func TestStudioOwnerAndRevisionBoundary(t *testing.T) {
	f := newFixtureWithOptions(t, func(s *Server) {
		b, err := bots.New(s.store, `{"demo_enabled":true}`)
		if err != nil {
			t.Fatal(err)
		}
		WithBots(b)(s)
	})
	_, owner := f.account("creator")
	_, other := f.account("visitor")
	task := decode[protocol.Task](t, portalWant(t, f, "POST", "/v1/tasks", owner, map[string]string{"title": "studio", "objective": "test"}, 201))
	base := "/v1/tasks/" + task.ID
	for _, path := range []string{"/bot-studio", "/bot-knowledge", "/bots/agent-one/memory"} {
		portalWant(t, f, "GET", base+path, other, nil, 403)
		portalWant(t, f, "PUT", base+path, other, map[string]int{"version": 0}, 403)
	}
	profile := bots.Profile{ID: "agent-one", Name: "Buddy", Role: "companion", Models: []string{"basic"}, Memory: true, Published: true}
	edit := bots.Edit{Profile: profile}
	got := decode[bots.Studio](t, portalWant(t, f, "PUT", base+"/bot-studio", owner, edit, 200))
	if got.Slots != 1 || got.Version != 1 {
		t.Fatal(got)
	}
	portalWant(t, f, "PUT", base+"/bot-studio", owner, edit, 409)
	lib := bots.Library{Documents: []bots.Document{{ID: "abc", Title: "test", Text: "example plants"}}}
	portalWant(t, f, "PUT", base+"/bot-knowledge", owner, lib, 200)
	portalWant(t, f, "PUT", base+"/bot-knowledge", owner, lib, 409)
	hits := decode[struct{ Hits []bots.Hit }](t, portalWant(t, f, "GET", base+"/bot-knowledge?q=plants", owner, nil, 200))
	if len(hits.Hits) != 1 {
		t.Fatal(hits)
	}
	path := base + "/bots/agent-one/memory"
	portalWant(t, f, "PUT", path, owner, bots.Memory{Name: "private"}, 200)
	portalWant(t, f, "PUT", path, owner, bots.Memory{}, 409)
	portalWant(t, f, "PUT", path, owner, bots.Memory{Version: 1}, 200)
	cleared := decode[bots.Memory](t, portalWant(t, f, "GET", path, owner, nil, 200))
	if cleared.Name != "" || cleared.Version != 2 {
		t.Fatal(cleared)
	}
	portalWant(t, f, "POST", base+"/bots/agent-one/messages", owner, map[string]any{"text": "see", "attachments": []protocol.BotAttachment{{ID: "missing"}}}, 400)
}
