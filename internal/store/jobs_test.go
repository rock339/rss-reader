package store

import (
	"testing"
	"time"
)

func TestJobLeaseRecoveryRetryAndRequeue(t *testing.T) {
	s, u := testStore(t)
	j, err := s.CreateJob(u.ID, "fulltext", map[string]any{"article_id": "a1"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := s.ClaimNextJob(time.Minute)
	if err != nil || !ok || claimed.ID != j.ID || claimed.Attempts != 1 {
		t.Fatalf("first claim=%+v ok=%v err=%v", claimed, ok, err)
	}
	if _, ok, err := s.ClaimNextJob(time.Minute); err != nil || ok {
		t.Fatalf("leased job claimed twice: ok=%v err=%v", ok, err)
	}
	if _, err := s.db.Exec(`UPDATE jobs SET locked_until=0 WHERE id=?`, j.ID); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err = s.ClaimNextJob(time.Minute)
	if err != nil || !ok || claimed.Attempts != 2 {
		t.Fatalf("expired lease not recovered: %+v ok=%v err=%v", claimed, ok, err)
	}
	if finished, err := s.FinishJob(j.ID, 1, "done", nil, "stale worker"); err != nil || finished {
		t.Fatalf("stale worker finished job: %v %v", finished, err)
	}
	if touched, err := s.TouchJobLease(j.ID, 1, time.Minute); err != nil || touched {
		t.Fatalf("stale worker renewed lease: %v %v", touched, err)
	}
	requeued, err := s.RetryJob(j.ID, claimed.Attempts, "temporary", time.Hour)
	if err != nil || !requeued {
		t.Fatalf("retry: %v %v", requeued, err)
	}
	if _, ok, _ = s.ClaimNextJob(time.Minute); ok {
		t.Fatal("backoff job claimed before run_at")
	}
	if _, err := s.db.Exec(`UPDATE jobs SET run_at=0 WHERE id=?`, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimNextJob(time.Minute); err != nil || !ok {
		t.Fatalf("backoff job not claimable: %v %v", ok, err)
	}
	if err := s.RequeueRunningJobs(); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetJob(u.ID, j.ID)
	if err != nil || got.Status != "queued" {
		t.Fatalf("shutdown requeue status=%s err=%v", got.Status, err)
	}
	claimed, ok, err = s.ClaimNextJob(time.Minute)
	if err != nil || !ok {
		t.Fatalf("requeued job not claimable: %v %v", ok, err)
	}
	if finished, err := s.FinishJob(j.ID, claimed.Attempts, "done", nil, ""); err != nil || !finished {
		t.Fatalf("finish: %v %v", finished, err)
	}
}

func TestJobExhaustedAttemptsBecomeDead(t *testing.T) {
	s, u := testStore(t)
	j, err := s.CreateJob(u.ID, "refresh", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE jobs SET max_attempts=1 WHERE id=?`, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimNextJob(time.Minute); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	requeued, err := s.RetryJob(j.ID, 1, "failed", 0)
	if err != nil || requeued {
		t.Fatalf("exhausted retry=%v err=%v", requeued, err)
	}
	got, err := s.GetJob(u.ID, j.ID)
	if err != nil || got.Status != "dead" || got.FinishedAt == nil {
		t.Fatalf("dead job=%+v err=%v", got, err)
	}
}
