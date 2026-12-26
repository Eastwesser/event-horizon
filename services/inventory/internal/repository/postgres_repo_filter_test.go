package repository

import (
	"strings"
	"testing"
)

func TestToPostgresFilter_ColumnNamesFixed(t *testing.T) {
	conds, args, _ := toPostgresFilter(map[string]interface{}{
		"author_id": "a1",
		"type":      "card",
		"query":     "feya",
	})
	joined := strings.Join(conds, " AND ")
	for _, col := range []string{"author_id", "type", "name", "description", "deleted_at"} {
		if !strings.Contains(joined, col) {
			t.Fatalf("expected fixed column %q in conditions: %s", col, joined)
		}
	}
	if len(args) != 3 {
		t.Fatalf("args len=%d want 3", len(args))
	}
	if args[2] != "%feya%" {
		t.Fatalf("search arg=%v", args[2])
	}
}

func TestToPostgresFilter_NoUserKeysInSQL(t *testing.T) {
	conds, _, _ := toPostgresFilter(map[string]interface{}{
		"author_id": "'; DROP TABLE inventory_items; --",
	})
	if len(conds) != 2 {
		t.Fatalf("conds=%v", conds)
	}
	for _, c := range conds {
		if strings.Contains(c, "DROP") {
			t.Fatalf("user value leaked into SQL fragment: %s", c)
		}
	}
}