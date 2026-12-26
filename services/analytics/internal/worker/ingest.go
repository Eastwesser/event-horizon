package worker

import (
	"context"
	"sync"

	"github.com/nats-io/nats.go"

	"github.com/Eastwesser/event-horizon/services/analytics/internal/service"
)

type IngestWorker struct {
	js  nats.JetStreamContext
	svc *service.AnalyticsService
}

func NewIngestWorker(js nats.JetStreamContext, svc *service.AnalyticsService) *IngestWorker {
	return &IngestWorker{js: js, svc: svc}
}

// Start runs one JetStream durable consumer goroutine per subject.
func (w *IngestWorker) Start(ctx context.Context) {
	if w.js == nil {
		return
	}
	var wg sync.WaitGroup
	for _, subj := range Subjects {
		s := subj
		wg.Add(1)
		go func() {
			defer wg.Done()
			runSubjectConsumer(ctx, w.js, w.svc, s)
		}()
	}
	wg.Wait()
}