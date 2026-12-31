package service

import (
	"context"
	"sync"
	"time"
)

// WMS is a warehouse stub. Assemble is idempotent on purchase UUID.
type WMS struct {
	delay time.Duration
	mu    sync.Mutex
	done  map[string]struct{}
}

func NewWMS(delay time.Duration) *WMS {
	if delay <= 0 {
		delay = 10 * time.Second
	}
	return &WMS{delay: delay, done: make(map[string]struct{})}
}

func (w *WMS) Assemble(ctx context.Context, purchaseUUID string) error {
	w.mu.Lock()
	_, already := w.done[purchaseUUID]
	w.mu.Unlock()
	if already {
		return nil
	}
	timer := time.NewTimer(w.delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	w.mu.Lock()
	w.done[purchaseUUID] = struct{}{}
	w.mu.Unlock()
	return nil
}

func (w *WMS) MarkDone(purchaseUUID string) {
	w.mu.Lock()
	w.done[purchaseUUID] = struct{}{}
	w.mu.Unlock()
}
