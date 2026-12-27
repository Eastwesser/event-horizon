package worker

import (
	"context"
	"encoding/json"
	"log"
	"strings"

	"github.com/nats-io/nats.go"

	"github.com/Eastwesser/event-horizon/platform/pkg/eventuser"
	"github.com/Eastwesser/event-horizon/services/analytics/internal/service"
)

func durableName(prefix, subject string) string {
	return prefix + "-" + strings.ReplaceAll(subject, ".", "-")
}

func runSubjectConsumer(ctx context.Context, js nats.JetStreamContext, svc *service.AnalyticsService, subject string) {
	durable := durableName("analytics", subject)
	_, err := js.Subscribe(subject, func(msg *nats.Msg) {
		userID := ""
		var raw map[string]any
		if err := json.Unmarshal(msg.Data, &raw); err == nil {
			userID = eventuser.IDFromMap(raw)
		}
		if err := svc.RecordEvent(context.Background(), userID, subject, string(msg.Data)); err != nil {
			log.Printf("analytics ingest %s: %v", subject, err)
			_ = msg.Nak()
			return
		}
		_ = msg.Ack()
	}, nats.Durable(durable), nats.ManualAck())
	if err != nil {
		log.Printf("analytics subscribe %s: %v", subject, err)
		return
	}
	log.Printf("analytics consuming NATS subject=%s durable=%s", subject, durable)
	<-ctx.Done()
}