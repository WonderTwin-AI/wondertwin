package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDateRoundTrip(t *testing.T) {
	at := time.Date(2026, 11, 15, 17, 53, 9, 0, time.FixedZone("x", 3600))
	b, _ := json.Marshal(struct {
		A RFC2822Time `json:"a"`
		B ISOTime     `json:"b"`
	}{RFC2822(at), ISO(at)})
	if want := `{"a":"Sun, 15 Nov 2026 16:53:09 +0000","b":"2026-11-15T16:53:09Z"}`; string(b) != want {
		t.Fatalf("got %s, want %s", b, want)
	}
	var back struct {
		A RFC2822Time `json:"a"`
		B ISOTime     `json:"b"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !back.A.Equal(at) || !back.B.Equal(at) {
		t.Fatalf("round trip lost the instant: %v %v", back.A, back.B)
	}
	// A seed written before the types existed still loads.
	var old ISOTime
	if err := json.Unmarshal([]byte(`"2026-11-15T16:53:09+00:00"`), &old); err != nil || !old.Equal(at) {
		t.Fatalf("RFC 3339 seed: %v %v", old, err)
	}
}
