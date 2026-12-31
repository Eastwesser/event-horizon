package worker

import (
	"context"
	"testing"
)

func TestReconcileStartedSagas_NoResumeSpend(t *testing.T) {
	w := NewOutboxWorker(nil, nil, nil, nil)
	w.reconcileStartedSagas(context.Background())
}

func TestOutboxWorker_SetReplayNilSafe(t *testing.T) {
	w := NewOutboxWorker(nil, nil, nil, nil)
	w.SetReplay(nil)
}