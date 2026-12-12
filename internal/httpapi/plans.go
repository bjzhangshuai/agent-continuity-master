package httpapi

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/billing"
	"github.com/agent-continuity/agent-continuity-master/internal/bots"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/internal/storage"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func WithPlans(c protocol.PlanCatalog, directS3 bool) Option {
	return func(s *Server) { s.catalog = c; s.directS3 = directS3 }
}

func (s *Server) availablePlans(routes bots.Routes) protocol.PlanCatalog {
	c := s.catalog
	c.Offers = []protocol.Plan{}
	supported := map[string]bool{}
	for _, provider := range s.billing.Providers.List() {
		if provider.Enabled && (provider.Environment != "live") == s.billing.PriceBook.TestMode {
			for _, currency := range provider.Currencies {
				if _, ok := s.billing.PriceBook.Currencies[currency]; ok {
					supported[currency] = true
				}
			}
		}
	}
	for _, o := range s.catalog.Offers {
		if o.Benefits.CloudBytes > 0 && s.archive == nil && !s.directS3 {
			continue
		}
		if (o.Benefits.Bots+o.Benefits.Rooms+o.Benefits.Tokens+o.Benefits.Cost > 0 && len(routes) == 0) || o.Benefits.DailyReplies > 0 && !routes.Supports(o.Benefits) {
			continue
		}
		prices := map[string]int64{}
		for currency, price := range o.Prices {
			if supported[currency] {
				prices[currency] = price
			}
		}
		if len(prices) > 0 {
			o.Prices = prices
			c.Offers = append(c.Offers, o)
		}
	}
	return c
}

func (s *Server) listPlans(w http.ResponseWriter, r *http.Request) {
	c, ok := s.authorizeScope(w, r, "billing:read")
	if !ok {
		return
	}
	org := r.URL.Query().Get("organization_id")
	if org != "" && !tenantFinanceRole(s.tenantRole(r, c, org), false) {
		writeStorageError(w, storage.ErrUnauthorized)
		return
	}
	v, e := s.store.PlanStatus(r.Context(), c.AccountID, org)
	if e != nil {
		writeStorageError(w, e)
		return
	}
	routes, e := s.bots.Routes(r.Context(), c.AccountID, org)
	if e != nil {
		writeStorageError(w, e)
		return
	}
	writeJSON(w, 200, protocol.PlansResponse{Catalog: s.availablePlans(routes), Status: v, TestMode: s.billing.PriceBook.TestMode, Cloud: s.archive != nil || s.directS3, Bots: len(routes) > 0})
}

func (s *Server) orderPlan(w http.ResponseWriter, r *http.Request) {
	c, ok := s.authorizeScope(w, r, "billing:write")
	if !ok {
		return
	}
	var in protocol.PlanOrder
	if !s.decodeJSON(w, r, &in) {
		return
	}
	var b protocol.BillingAccount
	if org := in.OrganizationID; org != "" {
		if !tenantFinanceRole(s.tenantRole(r, c, org), true) {
			writeStorageError(w, storage.ErrUnauthorized)
			return
		}
		account, e := s.store.GetTenantBillingAccount(r.Context(), org)
		if e != nil {
			writeStorageError(w, e)
			return
		}
		b = account
	} else {
		accounts, e := s.store.ListBillingAccounts(r.Context(), c.AccountID)
		if e != nil {
			writeStorageError(w, e)
			return
		}
		for _, a := range accounts {
			if a.AccountID == c.AccountID && a.OrganizationID == "" && a.ID == in.BillingAccountID {
				b = a
				break
			}
		}
	}
	if b.ID == "" || b.ID != in.BillingAccountID {
		billingError(w, billing.ErrNotFound)
		return
	}
	if e := s.applyPayer(r, &b); e != nil {
		writeStorageError(w, e)
		return
	}
	routes, e := s.bots.Routes(r.Context(), c.AccountID, in.OrganizationID)
	if e != nil {
		writeStorageError(w, e)
		return
	}
	d, e := s.billing.IssuePlan(billing.WithActor(r.Context(), c.AccountID), b, s.availablePlans(routes), in, r.Header.Get("Idempotency-Key"))
	if e != nil {
		billingError(w, e)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

// Reserve before releasing data. The schedule is shared across streams, devices
// and PostgreSQL replicas of the API. Never hold a database connection while sleeping.
type transferControllerKey struct{}

type transfer struct {
	ctx          context.Context
	store        storage.Store
	account, org string
	w            http.ResponseWriter
}

func (s *Server) taskTransfer(r *http.Request, task string) (transfer, error) {
	t, e := s.store.GetTask(r.Context(), task)
	return transfer{ctx: r.Context(), store: s.store, account: t.AccountID, org: t.OrganizationID}, e
}

func (t transfer) wait(bytes int64) error {
	for bytes > 0 {
		n := min(bytes, int64(128<<10))
		d, err := t.store.ReserveTransfer(t.ctx, t.account, t.org, n)
		if err != nil {
			return err
		}
		if t.w != nil {
			ctrl := http.NewResponseController(t.w)
			_ = ctrl.SetWriteDeadline(time.Now().Add(d + 60*time.Second))
			_ = ctrl.SetReadDeadline(time.Now().Add(d + 30*time.Second))
		}
		if d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-timer.C:
			case <-t.ctx.Done():
				timer.Stop()
				return t.ctx.Err()
			}
		}
		bytes -= n
	}
	return nil
}

func (s *Server) pace(r *http.Request, task string, value any) error {
	t, e := s.taskTransfer(r, task)
	if e != nil {
		return e
	}
	t.w, _ = r.Context().Value(transferControllerKey{}).(http.ResponseWriter)
	return t.wait(int64(len(mustJSON(value))))
}

type pacedBody struct {
	body io.ReadCloser
	t    transfer
}

func (b pacedBody) Read(p []byte) (int, error) {
	n, e := b.body.Read(p)
	if n > 0 {
		if err := b.t.wait(int64(n)); err != nil {
			return 0, err
		}
	}
	return n, e
}

func (b pacedBody) Close() error { return b.body.Close() }
func (s *Server) paceUpload(w http.ResponseWriter, r *http.Request, task string) bool {
	t, e := s.taskTransfer(r, task)
	if e != nil {
		writeStorageError(w, e)
		return false
	}
	t.w = w
	r.Body = pacedBody{r.Body, t}
	return true
}

type pacedWriter struct {
	http.ResponseWriter
	t transfer
}

func (p pacedWriter) Write(b []byte) (int, error) {
	if e := p.t.wait(int64(len(b))); e != nil {
		return 0, e
	}
	return p.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) checkSpace(w http.ResponseWriter, r *http.Request, size int64, artifact, version string) bool {
	if size <= 0 || s.archive == nil && !s.directS3 {
		return true
	}
	id := r.PathValue("taskID")
	t, e := s.store.GetTask(r.Context(), id)
	if e != nil {
		writeStorageError(w, e)
		return false
	}
	v, e := s.store.PlanStatus(r.Context(), t.AccountID, t.OrganizationID)
	if e != nil {
		writeStorageError(w, e)
		return false
	}
	if size <= v.Effective.CloudBytes-v.Reserved {
		return true
	}
	// An already committed immutable version can be retried at full capacity.
	if a, e := s.store.GetArtifact(r.Context(), id, artifact); e == nil && a.VersionID == version && a.Size == size {
		return true
	}
	writeStorageError(w, plans.ErrCloud)
	return false
}
