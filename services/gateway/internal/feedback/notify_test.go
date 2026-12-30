package feedback

import (
	"strings"
	"testing"
)

func TestFormatWebhookText_ratingOptional(t *testing.T) {
	got := FormatWebhookText("u1", "a@b.c", "bug", 0, "hello")
	if got == "" || !strings.Contains(got, "hello") {
		t.Fatalf("got %q", got)
	}
	rated := FormatWebhookText("u1", "a@b.c", "bug", 4, "hello")
	if !strings.Contains(rated, "rating=4/5") {
		t.Fatalf("got %q", rated)
	}
}