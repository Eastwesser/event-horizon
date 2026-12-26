package worker

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/Eastwesser/event-horizon/services/history/internal/service"
)

type IngestWorker struct {
	js  nats.JetStreamContext
	svc *service.HistoryService
}

func NewIngestWorker(js nats.JetStreamContext, svc *service.HistoryService) *IngestWorker {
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

type RetentionWorker struct {
	svc *service.HistoryService
}

func NewRetentionWorker(svc *service.HistoryService) *RetentionWorker {
	return &RetentionWorker{svc: svc}
}

func (w *RetentionWorker) Start(ctx context.Context) {
	t := time.NewTicker(1 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := w.svc.PurgeExpired(ctx)
			if err != nil {
				log.Printf("history retention: %v", err)
			} else if n > 0 {
				log.Printf("history retention: deleted %d rows", n)
			}
		}
	}
}