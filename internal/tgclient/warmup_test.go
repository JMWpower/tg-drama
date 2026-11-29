package tgclient

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWarmupCDNDCsOrder(t *testing.T) {
	var got []int
	dial := func(ctx context.Context, dcID int) error {
		got = append(got, dcID)
		return nil
	}
	warmupCDNDCs(context.Background(), dial, []int{1, 2, 3, 4, 5}, time.Millisecond)
	if len(got) != 5 {
		t.Fatalf("dial called %d times, want 5: %v", len(got), got)
	}
	for i, want := range []int{1, 2, 3, 4, 5} {
		if got[i] != want {
			t.Fatalf("dial order %v, want 1..5", got)
		}
	}
}

func TestWarmupCDNDCsFailureContinues(t *testing.T) {
	var got []int
	dial := func(ctx context.Context, dcID int) error {
		got = append(got, dcID)
		if dcID == 3 {
			return errors.New("boom")
		}
		return nil
	}
	warmupCDNDCs(context.Background(), dial, []int{1, 2, 3, 4, 5}, time.Millisecond)
	if len(got) != 5 {
		t.Fatalf("dial called %d times, want 5 (failure must not stop the rest): %v", len(got), got)
	}
}

func TestWarmupCDNDCsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	dial := func(ctx context.Context, dcID int) error {
		called = true
		return nil
	}
	warmupCDNDCs(ctx, dial, []int{1, 2, 3, 4, 5}, time.Millisecond)
	if called {
		t.Fatal("dial must not be called after ctx is cancelled")
	}
}

func TestWarmupCDNsNilClient(t *testing.T) {
	svc := &Service{}
	svc.warmupCDNs(context.Background())
}
