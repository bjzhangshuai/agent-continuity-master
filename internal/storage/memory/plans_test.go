package memory

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func TestDailyQuotaAtomicSharedAndReset(t *testing.T) {
	s, key, task, device := fixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	task.OrganizationID = "a"
	task.ID = "org-task"
	if e := s.CreateTask(ctx, task); e != nil {
		t.Fatal(e)
	}
	errs := make(chan error, 25)
	for i := 1; i <= 25; i++ {
		ev := signedEvent(t, key, task, device, fmt.Sprintf("event-%d", i), uint64(i), nil)
		go func() { _, e := s.AppendEvent(ctx, ev); errs <- e }()
	}
	accepted := 0
	for range 25 {
		if e := <-errs; e == nil {
			accepted++
		} else if e != plans.ErrMessages {
			t.Fatal(e)
		}
	}
	if accepted != 10 {
		t.Fatalf("accepted %d", accepted)
	}
	for _, tc := range []struct {
		a, o string
		want int64
	}{{"other", "a", 10}, {task.AccountID, "b", 0}, {task.AccountID, "", 0}} {
		if v, _ := s.PlanStatus(ctx, tc.a, tc.o); v.Used != tc.want {
			t.Fatal(tc, v)
		}
	}
	evs, _ := s.ListEvents(ctx, task.ID, 0, 50, true)
	if len(evs) != 10 {
		t.Fatal("events leaked", len(evs))
	}
	if r, e := s.AppendEvent(ctx, evs[0]); e != nil || !r.Duplicate {
		t.Fatal("replay", e)
	}
	now = now.Add(24 * time.Hour)
	if v, _ := s.PlanStatus(ctx, task.AccountID, "a"); v.Used != 0 {
		t.Fatal("midnight", v)
	}
}

func TestStorageAndSharedSpeed(t *testing.T) {
	s, _, task, _ := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	ctx := context.Background()
	f := plans.DefaultFree()
	f.CloudBytes = 5
	s.ConfigurePlans(ctx, plans.Policy{Free: f, TestMode: true})
	a := protocol.Artifact{ID: "a", TaskID: task.ID, VersionID: "v1", Size: 5, StorageRef: "s3://test/obj"}
	for range 2 {
		if e := s.PutArtifact(ctx, a); e != nil {
			t.Fatal(e)
		}
	}
	a.ID = "b"
	if s.PutArtifact(ctx, a) != plans.ErrCloud {
		t.Fatal("excess cloud accepted")
	}
	a.StorageRef = "local"
	if e := s.PutArtifact(ctx, a); e != nil {
		t.Fatal(e)
	}
	if v, _ := s.PlanStatus(ctx, task.AccountID, ""); v.Reserved != 5 {
		t.Fatal(v)
	}
	for i, a := range []string{"a", "b"} {
		d, _ := s.ReserveTransfer(ctx, a, "team", 256<<10)
		if d != time.Duration(i+1)*500*time.Millisecond {
			t.Fatal(d)
		}
	}
	if d, _ := s.ReserveTransfer(ctx, "b", "other", 256<<10); d != 500*time.Millisecond {
		t.Fatal(d)
	}
}
