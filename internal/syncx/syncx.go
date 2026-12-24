// Package syncx provides lightweight, zero-dependency stdlib implementations
// of weighted semaphores and bounded error groups so cine-harness2go builds
// and tests completely offline with zero external Go module dependencies.
package syncx

import (
	"context"
	"sync"
)

// Weighted is a counting semaphore supporting context-aware acquisition.
type Weighted struct {
	sem chan struct{}
}

// NewWeighted constructs a semaphore with capacity n (clamped to >= 1).
func NewWeighted(n int64) *Weighted {
	if n < 1 {
		n = 1
	}
	return &Weighted{sem: make(chan struct{}, int(n))}
}

// Acquire acquires n slots from the semaphore or returns ctx.Err() if canceled.
func (w *Weighted) Acquire(ctx context.Context, n int64) error {
	if n <= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acquired := int64(0)
	for acquired < n {
		select {
		case <-ctx.Done():
			w.Release(acquired)
			return ctx.Err()
		case w.sem <- struct{}{}:
			acquired++
		}
	}
	return nil
}

// Release releases n previously acquired slots.
func (w *Weighted) Release(n int64) {
	for range n {
		select {
		case <-w.sem:
		default:
			panic("syncx: release of unacquired semaphore slot")
		}
	}
}

// Group runs a collection of goroutines returning errors, optionally bounded
// by SetLimit and canceling a derived context on the first non-nil error.
type Group struct {
	cancel func()
	wg     sync.WaitGroup
	sem    chan struct{}

	errOnce sync.Once
	err     error
}

// WithContext returns a new Group and a derived context canceled the first
// time a function passed to Go returns a non-nil error or Wait returns.
func WithContext(ctx context.Context) (*Group, context.Context) {
	cctx, cancel := context.WithCancel(ctx)
	return &Group{cancel: cancel}, cctx
}

// SetLimit bounds the number of active goroutines in the group. A negative
// value removes any limit; SetLimit must not be called while goroutines are active.
func (g *Group) SetLimit(n int) {
	if n < 0 {
		g.sem = nil
		return
	}
	if len(g.sem) != 0 {
		panic("syncx: SetLimit called while goroutines are active")
	}
	g.sem = make(chan struct{}, n)
}

// Go calls f in a new goroutine, blocking first if SetLimit is reached.
func (g *Group) Go(f func() error) {
	if g.sem != nil {
		g.sem <- struct{}{}
	}
	g.wg.Add(1)
	go func() {
		defer g.done()
		if err := f(); err != nil {
			g.errOnce.Do(func() {
				g.err = err
				if g.cancel != nil {
					g.cancel()
				}
			})
		}
	}()
}

// Wait blocks until all goroutines started with Go have returned and returns
// the first non-nil error (if any).
func (g *Group) Wait() error {
	g.wg.Wait()
	if g.cancel != nil {
		g.cancel()
	}
	return g.err
}

func (g *Group) done() {
	if g.sem != nil {
		<-g.sem
	}
	g.wg.Done()
}
