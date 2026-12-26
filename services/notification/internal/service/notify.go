package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Eastwesser/event-horizon/contracts/events"
	"github.com/Eastwesser/event-horizon/platform/pkg/kafka"
)

var telegramRetryDelays = []time.Duration{0, time.Second, 3 * time.Second, 8 * time.Second}

type Notifier struct {
	log          *slog.Logger
	token        string
	chatID       string
	client       *http.Client
	telegramBase string // empty → https://api.telegram.org (tests override)
}

func NewNotifier(log *slog.Logger, token, chatID string) *Notifier {
	return &Notifier{
		log:    log,
		token:  token,
		chatID: chatID,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (n *Notifier) Handle(ctx context.Context, msg kafka.Message) error {
	switch msg.Topic {
	case kafka.TopicPurchasePaid:
		e, err := events.UnmarshalPurchasePaid(msg.Value)
		if err != nil {
			n.log.Warn("purchase notify poison payload, skipping", "topic", msg.Topic, "err", err)
			return nil
		}
		return n.notify(ctx, fmt.Sprintf("PurchasePaid: user=%s item=%s price=%d purchase=%s",
			e.UserUUID, e.ItemUUID, e.Price, e.PurchaseUUID))
	case kafka.TopicPurchaseFulfilled:
		e, err := events.UnmarshalPurchaseFulfilled(msg.Value)
		if err != nil {
			n.log.Warn("purchase notify poison payload, skipping", "topic", msg.Topic, "err", err)
			return nil
		}
		return n.notify(ctx, fmt.Sprintf("PurchaseFulfilled: user=%s item=%s purchase=%s",
			e.UserUUID, e.ItemUUID, e.PurchaseUUID))
	default:
		n.log.Info("ignored topic", "topic", msg.Topic)
		return nil
	}
}

func (n *Notifier) telegramSendURL() string {
	base := n.telegramBase
	if base == "" {
		base = "https://api.telegram.org"
	}
	return base + "/bot" + n.token + "/sendMessage"
}

func (n *Notifier) notify(ctx context.Context, text string) error {
	n.log.Info("notification", "text", text)
	if n.token == "" || n.chatID == "" {
		return nil
	}
	payload, _ := json.Marshal(map[string]string{
		"chat_id": n.chatID,
		"text":    text,
	})
	url := n.telegramSendURL()

	var lastErr error
	for attempt, wait := range telegramRetryDelays {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		status, err := n.postTelegram(ctx, url, payload)
		if err != nil {
			lastErr = err
			n.log.Warn("telegram send failed", "attempt", attempt+1, "err", err)
			continue
		}
		if status < 300 {
			return nil
		}
		lastErr = fmt.Errorf("telegram status %d", status)
		if status < 500 && status != http.StatusTooManyRequests {
			return lastErr
		}
		n.log.Warn("telegram retryable status", "attempt", attempt+1, "status", status)
	}
	return lastErr
}

func (n *Notifier) postTelegram(ctx context.Context, url string, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}
