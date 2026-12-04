package store

import (
	"encoding/json"
	"fmt"
	"time"
)

// Twilio dates differ by product (env-002). The 2010 API sends RFC 2822 with a
// numeric zone; Messaging v1 and Verify v2 send ISO 8601 in UTC with a Z suffix.
// Stores keep real instants and these types format them at the JSON edge.
const (
	rfc2822Layout = "Mon, 02 Jan 2006 15:04:05 +0000"
	isoLayout     = "2006-01-02T15:04:05Z"
)

// parseLayouts are the layouts a seed or snapshot may carry.
var parseLayouts = []string{rfc2822Layout, time.RFC1123Z, isoLayout, time.RFC3339, time.RFC3339Nano}

func parseTwilioTime(b []byte) (time.Time, error) {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return time.Time{}, err
	}
	for _, layout := range parseLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognised date %q", s)
}

// RFC2822Time marshals as 'Sun, 15 Nov 2026 17:53:09 +0000' (2010 API).
type RFC2822Time struct{ time.Time }

// RFC2822 wraps an instant for the 2010 API.
func RFC2822(t time.Time) RFC2822Time { return RFC2822Time{t.UTC()} }

func (t RFC2822Time) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.UTC().Format(rfc2822Layout))
}

func (t *RFC2822Time) UnmarshalJSON(b []byte) error {
	v, err := parseTwilioTime(b)
	t.Time = v
	return err
}

// ISOTime marshals as '2026-11-16T17:50:22Z' (Messaging v1, Verify v2).
type ISOTime struct{ time.Time }

// ISO wraps an instant for Messaging v1 and Verify v2.
func ISO(t time.Time) ISOTime { return ISOTime{t.UTC()} }

func (t ISOTime) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.UTC().Format(isoLayout))
}

func (t *ISOTime) UnmarshalJSON(b []byte) error {
	v, err := parseTwilioTime(b)
	t.Time = v
	return err
}
