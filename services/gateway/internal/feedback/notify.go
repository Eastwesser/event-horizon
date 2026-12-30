package feedback

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// NotifyWebhook posts a short summary to Slack/Discord-style incoming webhooks (async).
func NotifyWebhook(webhookURL, text string) {
	if webhookURL == "" || text == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		body, _ := json.Marshal(map[string]string{
			"content": text,
			"text":    text,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
		if err != nil {
			slog.Warn("feedback webhook: build request", "err", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 8 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			slog.Warn("feedback webhook: post failed", "err", err)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 {
			slog.Warn("feedback webhook: bad status", "status", resp.StatusCode)
		}
	}()
}

// FormatWebhookText builds a single-line summary for chat notifications.
func FormatWebhookText(userID, email, category string, rating int, message string) string {
	ratingPart := ""
	if rating >= 1 && rating <= 5 {
		ratingPart = fmt.Sprintf(" rating=%d/5", rating)
	}
	cat := category
	if cat == "" {
		cat = "general"
	}
	return fmt.Sprintf("[Event Horizon feedback] user=%s email=%s category=%s%s — %s",
		userID, email, cat, ratingPart, message)
}