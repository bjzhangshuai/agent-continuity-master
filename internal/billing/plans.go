package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/payments"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

// IssuePlan freezes the server-side price and benefits. Order creation never grants access.
func (s *Service) IssuePlan(ctx context.Context, b protocol.BillingAccount, c protocol.PlanCatalog, in protocol.PlanOrder, key string) (protocol.BillingDocument, error) {
	var zero protocol.BillingDocument
	if !validKey(key) || in.Version != c.Version || b.Status != "active" || in.BillingAccountID != b.ID || in.OrganizationID != b.OrganizationID || in.Quantity < 1 || in.Quantity > 100000 {
		return zero, ErrInvalid
	}
	for _, offer := range c.Offers {
		if offer.ID != in.PlanID {
			continue
		}
		price := offer.Prices[b.Currency]
		if price <= 0 || price > MaxAmountMinor/in.Quantity || offer.Benefits.Credits == 0 && in.Quantity != 1 {
			return zero, ErrInvalid
		}
		offer.Benefits.Credits *= in.Quantity
		offer.Prices = map[string]int64{b.Currency: price}
		now := s.now().UTC().Truncate(time.Microsecond)
		id := payments.NewID("inv_")
		i := protocol.BillingInvoice{ID: id, Number: "AC-PLAN-" + id, IssuedBy: Actor(ctx), AccountID: b.AccountID, BillingAccountID: b.ID, OrganizationID: b.OrganizationID, PayerOrganizationID: b.PayerOrganizationID, PaymentMandateID: b.PaymentMandateID, Status: "open", Currency: b.Currency, AmountMinor: price * in.Quantity, TestMode: s.PriceBook.TestMode, CreatedAt: now, DueAt: now.Add(24 * time.Hour), PeriodStart: now, PeriodEnd: now.AddDate(0, 0, offer.Days), SourceKind: "plan", SourceID: offer.ID, Plan: &offer, PriceBook: c.Version, IdempotencyKey: key}
		i.Lines = []protocol.BillingLine{{BillingRate: protocol.BillingRate{Metric: "plan." + offer.ID, Description: fmt.Sprintf("%s · %d days", offer.Name, offer.Days), Unit: "package", UnitSize: 1, UnitPriceMinor: price}, Quantity: in.Quantity, Records: 1, AmountMinor: i.AmountMinor}}
		d := protocol.BillingDocument{Invoice: i, Payments: []protocol.BillingPayment{}, Receipts: []protocol.PaymentReceipt{}}
		addEvent(&d, "", "plan.ordered", "benefits start on confirmed payment", now)
		return s.Repo.CreateBill(ctx, d)
	}
	return zero, ErrInvalid
}
