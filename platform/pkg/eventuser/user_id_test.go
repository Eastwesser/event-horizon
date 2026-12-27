package eventuser

import "testing"

func TestIDFromMap(t *testing.T) {
	if got := IDFromMap(map[string]any{"user_uuid": " u1 "}); got != "u1" {
		t.Fatalf("user_uuid: %q", got)
	}
	if got := IDFromMap(map[string]any{"user_id": "a"}); got != "a" {
		t.Fatalf("user_id: %q", got)
	}
	if IDFromMap(map[string]any{"email": "x@y.z"}) != "" {
		t.Fatal("expected empty")
	}
}