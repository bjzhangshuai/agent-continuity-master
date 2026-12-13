package memory

import (
	"errors"
	"github.com/agent-continuity/agent-continuity-master/internal/license"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
	"testing"
	"time"
)

func TestCommunityAndTrial(t *testing.T) {
	s, key, task, device := fixture(t)
	ctx := t.Context()
	i, _ := s.Installation(ctx)
	now := i.Started.Add(license.Trial - time.Second)
	s.now = func() time.Time { return now }
	if err := s.StoreLicense(ctx, "forged"); !errors.Is(err, license.ErrInvalid) {
		t.Fatal(err)
	}
	a := signedEvent(t, key, task, device, "first", 1, []string{})
	b := signedEvent(t, key, task, device, "second", 2, []string{"first"})
	for _, ev := range []protocol.Event{a, b} {
		if _, err := s.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	now = i.Started.Add(license.Trial)
	if r, err := s.AppendEvent(ctx, b); err != nil || !r.Duplicate {
		t.Fatal("duplicate blocked", err)
	}
	before, err := s.PlanStatus(ctx, task.AccountID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AppendEvent(ctx, signedEvent(t, key, task, device, "third", 3, []string{"second"})); !errors.Is(err, license.ErrRequired) {
		t.Fatal(err)
	}
	after, _ := s.PlanStatus(ctx, task.AccountID, "")
	if before.Used != after.Used {
		t.Fatal("rejected event billed")
	}
	saved, _ := s.GetTask(ctx, task.ID)
	if saved.EventCount != 2 {
		t.Fatal(saved.EventCount)
	}
	if history, err := s.ListEvents(ctx, task.ID, 0, 100, true); err != nil || len(history) != 2 {
		t.Fatal("history unavailable")
	}
	task.ID = "community"
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvent(ctx, signedEvent(t, key, task, device, "trial-one", 1, []string{})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvent(ctx, signedEvent(t, key, task, device, "trial-two", 2, []string{"trial-one"})); !errors.Is(err, license.ErrRequired) {
		t.Fatal(err)
	}
}
