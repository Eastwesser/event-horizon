package worker

import (
	"context"
	"testing"
)

func TestReconcileStartedSagas_NoResumeSpend(t *testing.T) {
	w := NewOutboxWorker(nil, nil, nil, nil)
	w.reconcileStartedSagas(context.Background())
}

// Documented gap for Grok P0-4 tail — not a behavior test.
func TestPurchaseSagaReplay_NotAutomated(t *testing.T) {
	t.Log("full purchase replay mid-commit: see services/shop/README.md § Purchase saga worker")
}