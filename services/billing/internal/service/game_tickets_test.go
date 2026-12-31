package service

import "testing"

func TestClampGameTickets(t *testing.T) {
	if got := ClampGameTickets("hanoi", 99); got != 20 {
		t.Fatalf("hanoi cap: %d", got)
	}
	if got := ClampGameTickets("flappy", 12); got != 12 {
		t.Fatalf("flappy passthrough: %d", got)
	}
	if got := ClampGameTickets("nope", 10); got != 0 {
		t.Fatalf("unknown game: %d", got)
	}
}
