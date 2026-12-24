package syncx

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestWeightedAcquireReleaseAndCancel(t *testing.T) {
	t.Parallel()

	sem := NewWeighted(2)
	if err := sem.Acquire(context.Background(), 2); err != nil {
		t.Fatalf("Acquire(2): %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := sem.Acquire(ctx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}

	sem.Release(1)
	if err := sem.Acquire(context.Background(), 1); err != nil {
		t.Fatalf("Acquire after Release: %v", err)
	}
	sem.Release(2)
}

func TestGroupLimitAndFirstErrorCancels(t *testing.T) {
	t.Parallel()

	g, gctx := WithContext(context.Background())
	g.SetLimit(2)

	var active, maxSeen atomic.Int32
	boom := errors.New("boom")

	for i := range 6 {
		g.Go(func() error {
			cur := active.Add(1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer active.Add(-1)
			time.Sleep(15 * time.Millisecond)
			if i == 2 {
				return boom
			}
			return nil
		})
	}

	if err := g.Wait(); !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if maxSeen.Load() > 2 {
		t.Fatalf("concurrency exceeded limit 2: max=%d", maxSeen.Load())
	}
	if gctx.Err() == nil {
		t.Fatalf("expected derived context to be canceled")
	}
}
