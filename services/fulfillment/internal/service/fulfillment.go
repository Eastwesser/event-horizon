package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"

	"github.com/Eastwesser/event-horizon/contracts/events"
	"github.com/Eastwesser/event-horizon/platform/pkg/kafka"
	"github.com/Eastwesser/event-horizon/platform/pkg/metrics"
)

// FulfillmentService consumes PurchasePaid, waits, produces PurchaseFulfilled.
// Publishes to NATS JetStream when js is set; Kafka producer kept for optional heavy path.
type FulfillmentService struct {
	out   kafka.Producer
	js    nats.JetStreamContext
	log   *slog.Logger
	delay time.Duration
	store *JobStore
	wms   *WMS
}

func New(out kafka.Producer, log *slog.Logger, delay time.Duration) *FulfillmentService {
	if delay <= 0 {
		delay = 10 * time.Second
	}
	store, _ := OpenJobStore("")
	return &FulfillmentService{out: out, log: log, delay: delay, store: store, wms: NewWMS(delay)}
}

func (s *FulfillmentService) SetJetStream(js nats.JetStreamContext) {
	s.js = js
}

func (s *FulfillmentService) SetStore(store *JobStore) {
	if store != nil {
		s.store = store
	}
}

func (s *FulfillmentService) HandlePurchasePaid(ctx context.Context, msg kafka.Message) error {
	paid, err := events.UnmarshalPurchasePaid(msg.Value)
	if err != nil {
		return err
	}
	if paid.PurchaseUUID == "" {
		return nil
	}
	if job, ok := s.store.Get(paid.PurchaseUUID); ok && job.State == "fulfilled" {
		s.log.Info("purchase already fulfilled; skip", "purchase", paid.PurchaseUUID)
		return nil
	}
	if err := s.store.Put(Job{
		PurchaseUUID: paid.PurchaseUUID,
		UserUUID:     paid.UserUUID,
		ItemUUID:     paid.ItemUUID,
		State:        "assembling",
	}); err != nil {
		return err
	}
	s.log.Info("purchase paid received; assembling", "purchase", paid.PurchaseUUID, "delay", s.delay)
	start := time.Now()
	if err := s.wms.Assemble(ctx, paid.PurchaseUUID); err != nil {
		return err
	}
	metrics.ObserveAssembly(time.Since(start).Seconds())
	if err := s.publishFulfilled(ctx, paid.PurchaseUUID, paid.UserUUID, paid.ItemUUID); err != nil {
		return err
	}
	return s.store.Put(Job{
		PurchaseUUID: paid.PurchaseUUID,
		UserUUID:     paid.UserUUID,
		ItemUUID:     paid.ItemUUID,
		State:        "fulfilled",
	})
}

// ResumePending republishes jobs that were assembling when the process died.
func (s *FulfillmentService) ResumePending(ctx context.Context) {
	for _, job := range s.store.Pending() {
		s.log.Info("resume fulfillment job", "purchase", job.PurchaseUUID, "state", job.State)
		if err := s.wms.Assemble(ctx, job.PurchaseUUID); err != nil {
			s.log.Error("resume assemble", "purchase", job.PurchaseUUID, "err", err)
			continue
		}
		if err := s.publishFulfilled(ctx, job.PurchaseUUID, job.UserUUID, job.ItemUUID); err != nil {
			s.log.Error("resume publish", "purchase", job.PurchaseUUID, "err", err)
			continue
		}
		_ = s.store.Put(Job{
			PurchaseUUID: job.PurchaseUUID,
			UserUUID:     job.UserUUID,
			ItemUUID:     job.ItemUUID,
			State:        "fulfilled",
		})
	}
}

func (s *FulfillmentService) publishFulfilled(ctx context.Context, purchase, user, item string) error {
	out := events.PurchaseFulfilled{
		EventUUID:    uuid.NewString(),
		PurchaseUUID: purchase,
		UserUUID:     user,
		ItemUUID:     item,
	}
	body, err := out.Marshal()
	if err != nil {
		return err
	}
	if s.js != nil {
		if _, err := s.js.Publish(kafka.TopicPurchaseFulfilled, body); err != nil {
			s.log.Error("nats publish purchase.fulfilled", "err", err)
			return err
		}
		metrics.PurchasesFulfilledTotal.Inc()
		s.log.Info("purchase fulfilled published", "purchase", out.PurchaseUUID)
		return nil
	}
	if s.out != nil {
		if err := s.out.Send(ctx, []byte(out.PurchaseUUID), body); err != nil {
			return err
		}
	}
	metrics.PurchasesFulfilledTotal.Inc()
	s.log.Info("purchase fulfilled published", "purchase", out.PurchaseUUID)
	return nil
}
