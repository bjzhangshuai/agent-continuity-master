package billing_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agent-continuity/agent-continuity-master/internal/billing"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func TestPlanSnapshotAndSuspension(t *testing.T) {
	s, b, from, to := fixture(t)
	c := plans.Demo()
	ctx := billing.WithActor(context.Background(), "buyer")
	q := protocol.PlanOrder{PlanID: "message", Version: c.Version, Quantity: 12, BillingAccountID: b.ID}
	d, e := s.IssuePlan(ctx, b, c, q, "order-message")
	if e != nil {
		t.Fatal(e)
	}
	if d.Invoice.AmountMinor != 12 || d.Invoice.Plan.Benefits.Credits != 12 {
		t.Fatal("wrong price")
	}
	q.Quantity = 13
	if _, e = s.IssuePlan(ctx, b, c, q, "order-message"); !errors.Is(e, billing.ErrConflict) {
		t.Fatal("changed quantity", e)
	}
	q.Quantity = 12
	c.Offers[0].Benefits.Credits = 2
	if _, e = s.IssuePlan(ctx, b, c, q, "order-message"); !errors.Is(e, billing.ErrConflict) {
		t.Fatal("snapshot mismatch", e)
	}
	if _, e = s.Issue(ctx, b, from, to, "usage-independent"); e != nil {
		t.Fatal(e)
	}
	inv := d.Invoice.ID
	_, pid, e := s.CreatePayment(ctx, b.AccountID, inv, "demo", "payment-12")
	if e != nil {
		t.Fatal(e)
	}
	paid, e := s.Simulate(ctx, b.AccountID, inv, pid, "succeeded")
	if e != nil {
		t.Fatal(e)
	}
	g, ok := plans.Grant(paid)
	if !ok || g.Benefits.Credits != 12 {
		t.Fatal("grant changed")
	}
	if _, e = s.RequestRefund(ctx, b.AccountID, inv, pid, 1, "partial", "refund-one"); !errors.Is(e, billing.ErrInvalid) {
		t.Fatal(e)
	}
	hold, e := s.RequestRefund(ctx, b.AccountID, inv, pid, 12, "unused", "refund-all")
	if e != nil {
		t.Fatal(e)
	}
	if _, ok = plans.Grant(hold); ok {
		t.Fatal("refunding package active")
	}
	restored, e := s.DecideRefund(ctx, b.AccountID, inv, hold.Refunds[0].ID, "rejected", "retained")
	if e != nil {
		t.Fatal(e)
	}
	if again, ok := plans.Grant(restored); !ok || !again.Ends.Equal(g.Ends) {
		t.Fatal("changed expiry")
	}
}

func TestNoDoubleChargeForCoveredUsage(t *testing.T) {
	totals := []protocol.UsageTotal{{Metric: "sync.message", Unit: "message", Quantity: 10}, {Metric: "bot.reply", Unit: "reply", Quantity: 2}, {Metric: "storage.retained.byte_hours", Unit: "byte_hour", Quantity: 1024, Included: 1000}}
	rates := []protocol.BillingRate{{Metric: "storage.retained.byte_hours", Unit: "byte_hour", UnitPriceMinor: 1, UnitSize: 1}}
	lines, total, e := billing.Calculate(totals, rates)
	if e != nil || total != 24 || len(lines) != 3 {
		t.Fatal(total, lines, e)
	}
}
