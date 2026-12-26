package service

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Eastwesser/event-horizon/contracts/events"
	"github.com/Eastwesser/event-horizon/platform/pkg/kafka"
)

func TestHandle_IgnoredTopic(t *testing.T) {
	n := NewNotifier(slog.Default(), "", "")
	if err := n.Handle(context.Background(), kafka.Message{Topic: "unrelated"}); err != nil {
		t.Fatalf("ignored topic: %v", err)
	}
}

func TestHandle_PurchasePaid_NoTelegram(t *testing.T) {
	n := NewNotifier(slog.Default(), "", "")
	body, err := events.PurchasePaid{
		EventUUID:    "e1",
		PurchaseUUID: "p1",
		UserUUID:     "u1",
		ItemUUID:     "i1",
		Price:        10,
	}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Handle(context.Background(), kafka.Message{
		Topic: kafka.TopicPurchasePaid,
		Value: body,
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
}

func TestHandle_PurchasePaid_BadJSON(t *testing.T) {
	n := NewNotifier(slog.Default(), "", "")
	err := n.Handle(context.Background(), kafka.Message{
		Topic: kafka.TopicPurchasePaid,
		Value: []byte("not-json"),
	})
	if err != nil {
		t.Fatalf("poison payload should ack without retry: %v", err)
	}
}

func TestNotify_TelegramExponentialBackoff(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := NewNotifier(slog.Default(), "tok", "chat")
	n.telegramBase = srv.URL
	n.client = srv.Client()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := n.notify(ctx, "hello"); err != nil {
		t.Fatalf("notify: %v hits=%d", err, hits.Load())
	}
	if hits.Load() < 3 {
		t.Fatalf("expected retries, hits=%d", hits.Load())
	}
}
