package plans

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func TestCatalogAndBenefits(t *testing.T) {
	rates := map[string][]protocol.BillingRate{"USD": nil, "EUR": nil, "CNY": nil}
	c, _ := Parse("", true, rates)
	raw, _ := json.Marshal(c)
	if _, e := Parse(string(raw), true, rates); e != nil {
		t.Fatal(e)
	}
	live, e := Parse("", false, rates)
	if e != nil || len(live.Offers) != 0 || live.Free.DailyMessages != 10 {
		t.Fatal("demo leaked into live")
	}
	for _, s := range []string{`{}`, `{"version":"v","free":{"daily_messages":-1}}`, `{"version":"v","free":{"bytes_per_second":0}}`, `{"version":"v","offers":[{"id":"invalid"}]}`, `{} {}`, `{"x":1}`, `{"version":"v","free":{"bot_roles":["bogus"]}}`, `{"version":"v","free":{"bot_models":[""]}}`} {
		if _, e := Parse(s, true, rates); e == nil {
			t.Fatal("accepted", s)
		}
	}
	c.Offers = append(c.Offers, c.Offers[0])
	raw, _ = json.Marshal(c)
	if _, e := Parse(string(raw), true, rates); e == nil {
		t.Fatal("duplicate id")
	}
	now := time.Now().UTC()
	var grants []protocol.PlanGrant
	for _, o := range c.Offers[:len(c.Offers)-1] {
		grants = append(grants, protocol.PlanGrant{InvoiceID: o.ID, Benefits: o.Benefits, Starts: now, Ends: now.Add(time.Hour)})
	}
	v := Resolve(c.Free, grants, now)
	if v.Effective.DailyMessages != 1090 || v.Effective.Bandwidth != 20<<20 || v.Effective.CloudBytes != (110<<30)+(64<<20) || v.Effective.Credits != 1 || v.Effective.DailyReplies != 597 {
		t.Fatalf("aggregation %+v", v.Effective)
	}
	if k, e := Credit(v); k != "" || e != nil {
		t.Fatal(k, e)
	}
	v.Used = 1090
	if k, e := Credit(v); k != "message" || e != nil {
		t.Fatal(k, e)
	}
	bot := BotUse{Group: true, Role: "expert", Model: "specialist"}
	if e := CheckBot(v, bot); e != nil {
		t.Fatal(e)
	}
	v.Replies = 597
	if !errors.Is(CheckBot(v, bot), ErrReplies) {
		t.Fatal("unlimited bot")
	}
	v = Resolve(c.Free, grants, now.Add(time.Hour))
	if len(v.Grants) > 0 || !errors.Is(CheckBot(v, bot), ErrBot) {
		t.Fatal("expired grants")
	}
	v.Used = 10
	if _, e := Credit(v); e != ErrMessages {
		t.Fatal(e)
	}
}

func TestReceiptAndRefundGate(t *testing.T) {
	now := time.Now()
	d := protocol.BillingDocument{Invoice: protocol.BillingInvoice{ID: "i", Status: "paid", SourceKind: "plan", AmountMinor: 50, TestMode: true, Currency: "CNY", Plan: &protocol.Plan{ID: "one", Days: 2}},
		Payments: []protocol.BillingPayment{{ID: "p", AmountMinor: 50, Currency: "CNY", Status: "succeeded", Environment: "simulation", Provider: "demo", ProviderTransactionID: "x"}},
		Receipts: []protocol.PaymentReceipt{{InvoiceID: "i", PaymentID: "p", PaidAt: now, Provider: "demo", AmountMinor: 50, Currency: "CNY", Environment: "simulation", ProviderTransactionID: "x"}}}
	if g, ok := Grant(d); !ok || !g.Ends.Equal(now.Add(48*time.Hour)) {
		t.Fatal(g)
	}
	d.Invoice.TestMode = false
	if _, ok := Grant(d); ok {
		t.Fatal("test receipt granted live services")
	}
	d.Invoice.TestMode = true
	for _, state := range []string{"requested", "pending", "approved", "succeeded", "rejected", "failed"} {
		d.Refunds = []protocol.BillingRefund{{Status: state}}
		if _, ok := Grant(d); ok != (state == "failed" || state == "rejected") {
			t.Fatal(state)
		}
	}
	d.Payments[0].Status = "pending"
	if _, ok := Grant(d); ok {
		t.Fatal("unconfirmed receipt")
	}
}
