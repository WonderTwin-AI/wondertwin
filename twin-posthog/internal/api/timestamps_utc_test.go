package api_test

import (
	"strings"
	"testing"
	"time"
)

// TestTimestampsAreUTC holds the emulator's own timestamps to UTC whatever
// zone the host is in, so /admin/events and /admin/persons read the same on
// every machine. A timestamp a client sends is kept exactly as sent.
func TestTimestampsAreUTC(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("host", -8*60*60)
	defer func() { time.Local = saved }()

	_, tc := setupPostHog(t)
	tc.Post("/batch", map[string]any{"api_key": "phc_k", "batch": []map[string]any{
		{"event": "$identify", "distinct_id": "u1", "properties": map[string]any{"$set": map[string]any{"plan": "pro"}}},
		{"event": "sent", "distinct_id": "u1", "timestamp": "2026-11-17T10:00:00-05:00"},
	}}).AssertStatus(200)

	events := tc.Get("/admin/events?distinct_id=u1").JSONMap()["events"].([]any)
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	for _, raw := range events {
		evt := raw.(map[string]any)
		received, _ := evt["received_at"].(string)
		if !strings.HasSuffix(received, "Z") {
			t.Errorf("event %v: received_at = %q, want UTC (Z)", evt["event"], received)
		}
		ts, _ := evt["timestamp"].(string)
		switch evt["event"] {
		case "sent":
			if ts != "2026-11-17T10:00:00-05:00" {
				t.Errorf("a client timestamp must be kept as sent, got %q", ts)
			}
		default:
			if !strings.HasSuffix(ts, "Z") {
				t.Errorf("event %v: timestamp = %q, want UTC (Z)", evt["event"], ts)
			}
		}
	}

	persons := tc.Get("/admin/persons?distinct_id=u1").JSONMap()["persons"].([]any)
	if len(persons) != 1 {
		t.Fatalf("got %d persons, want 1", len(persons))
	}
	created, _ := persons[0].(map[string]any)["created_at"].(string)
	if !strings.HasSuffix(created, "Z") {
		t.Errorf("person created_at = %q, want UTC (Z)", created)
	}
}
