package worker

import (
	"context"
	"encoding/json"
	"log"
	"strings"

	"github.com/nats-io/nats.go"

	"github.com/Eastwesser/event-horizon/platform/pkg/eventuser"
	"github.com/Eastwesser/event-horizon/services/history/internal/service"
)

func historyDurable(subject string) string {
	// Keep legacy durable names (dots → underscores) so JetStream state is not duplicated.
	return "history-" + strings.ReplaceAll(subject, ".", "_")
}

func runSubjectConsumer(ctx context.Context, js nats.JetStreamContext, svc *service.HistoryService, subject string) {
	durable := historyDurable(subject)
	_, err := js.Subscribe(subject, func(msg *nats.Msg) {
		var raw map[string]any
		userID := ""
		if err := json.Unmarshal(msg.Data, &raw); err == nil {
			userID = eventuser.IDFromMap(raw)
		}
		eventType := subject
		if subject == "event.user.registered" {
			eventType = "user.registered"
		}
		if _, err := svc.RecordEvent(context.Background(), userID, eventType, string(msg.Data)); err != nil {
			log.Printf("history ingest %s: %v", subject, err)
			_ = msg.Nak()
			return
		}
		_ = msg.Ack()
	}, nats.Durable(durable), nats.ManualAck())
	if err != nil {
		log.Printf("history subscribe %s: %v", subject, err)
		return
	}
	log.Printf("history consuming NATS subject=%s durable=%s", subject, durable)
	<-ctx.Done()
}