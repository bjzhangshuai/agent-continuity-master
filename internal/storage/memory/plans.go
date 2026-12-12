package memory

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

type quota struct {
	day, next                          time.Time
	used, replies, cloud, tokens, cost int64
}

func (s *Store) ConfigurePlans(_ context.Context, p plans.Policy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policy = p
	return nil
}

// Caller holds mu. Never reset capacity or outstanding transfer reservations at midnight.
func (s *Store) limits(account, org string, now time.Time) (protocol.PlanStatus, *quota) {
	scope := plans.Scope(account, org)
	q := s.quotas[scope]
	if q == nil {
		q = &quota{}
		s.quotas[scope] = q
	}
	day := now.UTC().Truncate(24 * time.Hour)
	if !day.Equal(q.day) {
		q.day = day
		q.used = 0
		q.replies = 0
		q.tokens, q.cost = 0, 0
	}
	var grants []protocol.PlanGrant
	for _, d := range s.billingDocuments {
		i := d.Invoice
		if plans.Scope(i.AccountID, i.OrganizationID) != scope || i.TestMode != s.policy.TestMode {
			continue
		}
		if g, ok := plans.Grant(d); ok {
			g.Spent = s.spent[g.InvoiceID]
			grants = append(grants, g)
		}
	}
	v := plans.Resolve(s.policy.Free, grants, now)
	v.Tokens, v.Cost = q.tokens, q.cost
	v.Used, v.Replies, v.Reserved = q.used, q.replies, q.cloud
	return v, q
}

func (s *Store) PlanStatus(_ context.Context, a, o string) (protocol.PlanStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, _ := s.limits(a, o, s.now())
	return v, nil
}

func (s *Store) reserveCloud(a protocol.Artifact) error {
	if !strings.HasPrefix(a.StorageRef, "s3://") {
		return nil
	}
	t := s.tasks[a.TaskID]
	v, q := s.limits(t.AccountID, t.OrganizationID, s.now())
	if a.Size < 0 || a.Size > v.Effective.CloudBytes-q.cloud {
		return plans.ErrCloud
	}
	q.cloud += a.Size
	return nil
}

func (s *Store) ReserveTransfer(_ context.Context, a, o string, n int64) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	v, q := s.limits(a, o, now)
	if now.After(q.next) {
		q.next = now
	}
	q.next = q.next.Add(time.Duration(n) * time.Second / time.Duration(v.Effective.Bandwidth))
	return q.next.Sub(now), nil
}

func (s *Store) ListBotTurns(_ context.Context, task string, limit int) ([]operations.Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []operations.Record{}
	for _, r := range s.operations {
		if r.Kind == "bot" && r.Resource == task && r.Status == "completed" {
			out = append(out, operations.Clone(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	if limit == 0 {
		return out, nil
	}
	return out[:min(len(out), limit)], nil
}
