package api

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

type row struct {
	SID string `json:"sid"`
}

func rows(n int) []row {
	out := make([]row, n)
	for i := range out {
		out[i] = row{SID: "SM" + strconv.Itoa(1000+i)}
	}
	return out
}

func sidOf(r row) string { return r.SID }

func roundTrip(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPage2010(t *testing.T) {
	path := "/2010-04-01/Accounts/ACx/Messages.json"

	t.Run("first page of three", func(t *testing.T) {
		r := httptest.NewRequest("GET", path+"?PageSize=2&To=%2B1555", nil)
		got := roundTrip(t, page2010(r, "messages", rows(5), sidOf))
		if n := len(got["messages"].([]any)); n != 2 {
			t.Fatalf("%d items", n)
		}
		want := map[string]any{
			"uri":               path + "?PageSize=2&Page=0&To=%2B1555",
			"first_page_uri":    path + "?PageSize=2&Page=0&To=%2B1555",
			"next_page_uri":     path + "?PageSize=2&Page=1&PageToken=PASM1001&To=%2B1555",
			"previous_page_uri": nil,
			"page":              float64(0),
			"page_size":         float64(2),
			"start":             float64(0),
			"end":               float64(1),
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s = %v, want %v", k, got[k], v)
			}
		}
	})

	t.Run("last page", func(t *testing.T) {
		r := httptest.NewRequest("GET", path+"?PageSize=2&Page=2", nil)
		got := roundTrip(t, page2010(r, "messages", rows(5), sidOf))
		if n := len(got["messages"].([]any)); n != 1 {
			t.Fatalf("%d items", n)
		}
		if got["next_page_uri"] != nil || got["previous_page_uri"] != path+"?PageSize=2&Page=1" {
			t.Errorf("next %v previous %v", got["next_page_uri"], got["previous_page_uri"])
		}
		if got["start"] != float64(4) || got["end"] != float64(4) {
			t.Errorf("start %v end %v", got["start"], got["end"])
		}
	})

	t.Run("empty list", func(t *testing.T) {
		r := httptest.NewRequest("GET", path, nil)
		got := roundTrip(t, page2010[row](r, "messages", nil, sidOf))
		if items, ok := got["messages"].([]any); !ok || len(items) != 0 {
			t.Fatalf("messages = %v, want []", got["messages"])
		}
		if got["page_size"] != float64(50) || got["start"] != float64(0) || got["end"] != float64(0) || got["next_page_uri"] != nil {
			t.Errorf("empty envelope %v", got)
		}
		if got["uri"] != path+"?PageSize=50&Page=0" {
			t.Errorf("uri %v", got["uri"])
		}
	})

	t.Run("page size is capped and bad values fall back", func(t *testing.T) {
		for q, want := range map[string]int{"PageSize=5000": 1000, "PageSize=1000": 1000, "PageSize=0": 50, "PageSize=-3": 50, "PageSize=abc": 50, "": 50} {
			if got := parsePageParams(mustQuery(t, q)).PageSize; got != want {
				t.Errorf("%q: page size %d, want %d", q, got, want)
			}
		}
		if p := parsePageParams(mustQuery(t, "Page=-1")); p.Page != 0 {
			t.Errorf("negative page %d", p.Page)
		}
	})

	t.Run("a page far past the end is empty rather than a crash", func(t *testing.T) {
		for _, q := range []string{"Page=9223372036854775807&PageSize=2", "Page=10000000000000000&PageSize=1000"} {
			r := httptest.NewRequest("GET", path+"?"+q, nil)
			for name, got := range map[string]map[string]any{
				"2010": page2010(r, "messages", rows(5), sidOf),
				"meta": pageMeta(r, "messages", rows(5), sidOf),
			} {
				if n := len(got["messages"].([]row)); n != 0 {
					t.Errorf("%s %q: %d rows, want none", name, q, n)
				}
			}
		}
	})
}

func mustQuery(t *testing.T, s string) url.Values {
	t.Helper()
	q, err := url.ParseQuery(s)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestPageMeta(t *testing.T) {
	r := httptest.NewRequest("GET", "http://twilio.localhost.localstack.cloud:4566/v2/Services?PageSize=2", nil)
	got := roundTrip(t, pageMeta(r, "services", rows(3), sidOf))

	if n := len(got["services"].([]any)); n != 2 {
		t.Fatalf("%d items", n)
	}
	for _, k := range []string{"start", "end", "uri", "first_page_uri", "next_page_uri", "page", "page_size"} {
		if _, ok := got[k]; ok {
			t.Errorf("top-level %q present: the v1 and v2 envelope has only meta", k)
		}
	}
	origin := "http://twilio.localhost.localstack.cloud:4566/v2/Services?"
	want := map[string]any{
		"first_page_url":    origin + "PageSize=2&Page=0",
		"previous_page_url": nil,
		"next_page_url":     origin + "PageSize=2&Page=1&PageToken=PTSM1001",
		"key":               "services",
		"page":              float64(0),
		"page_size":         float64(2),
		"url":               origin + "PageSize=2&Page=0",
	}
	meta := got["meta"].(map[string]any)
	if len(meta) != len(want) {
		t.Errorf("meta has %d keys, want %d: %v", len(meta), len(want), meta)
	}
	for k, v := range want {
		if meta[k] != v {
			t.Errorf("meta.%s = %v, want %v", k, meta[k], v)
		}
	}

	t.Run("default size and forwarded origin", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/v1/Services", nil)
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "emu.example:4566")
		got := roundTrip(t, pageMeta[row](r, "services", nil, sidOf))
		meta := got["meta"].(map[string]any)
		if meta["page_size"] != float64(50) || meta["first_page_url"] != "https://emu.example:4566/v1/Services?PageSize=50&Page=0" {
			t.Errorf("meta %v", meta)
		}
		if items, ok := got["services"].([]any); !ok || len(items) != 0 {
			t.Errorf("services = %v, want []", got["services"])
		}
	})

	t.Run("second page links back", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/v2/Services?PageSize=2&Page=1", nil)
		meta := roundTrip(t, pageMeta(r, "services", rows(3), sidOf))["meta"].(map[string]any)
		if meta["next_page_url"] != nil || meta["previous_page_url"] != "http://example.com/v2/Services?PageSize=2&Page=0" {
			t.Errorf("meta %v", meta)
		}
	})
}

func TestDateSentFilter(t *testing.T) {
	at := time.Date(2026, 11, 16, 17, 50, 22, 0, time.UTC)
	cases := []struct {
		name  string
		query string
		want  bool
	}{
		{"no filter", "", true},
		{"same day", "DateSent=2026-11-16", true},
		{"other day", "DateSent=2026-11-15", false},
		{"exact second", "DateSent=2026-11-16T17:50:22Z", true},
		{"other second", "DateSent=2026-11-16T17:50:23Z", false},
		{"before, same day is included", "DateSent%3C=2026-11-16", true},
		{"before, earlier day excludes", "DateSent%3C=2026-11-15", false},
		{"before, later date-time", "DateSent%3C=2026-11-16T18:00:00Z", true},
		{"before, earlier date-time", "DateSent%3C=2026-11-16T17:00:00Z", false},
		{"after, same day is included", "DateSent%3E=2026-11-16", true},
		{"after, later day excludes", "DateSent%3E=2026-11-17", false},
		{"after, earlier date-time", "DateSent%3E=2026-11-16T17:00:00Z", true},
		{"after, later date-time", "DateSent%3E=2026-11-16T18:00:00Z", false},
		{"window", "DateSent%3E=2026-11-01&DateSent%3C=2026-11-30", true},
		{"outside window", "DateSent%3E=2026-11-17&DateSent%3C=2026-11-30", false},
		{"invalid value is ignored", "DateSent=not-a-date", true},
		{"offset date-time", "DateSent=2026-11-16T18:50:22%2B01:00", true},
	}
	for _, c := range cases {
		if got := parseDateSentFilter(mustQuery(t, c.query)).match(at); got != c.want {
			t.Errorf("%s (%s): match = %v, want %v", c.name, c.query, got, c.want)
		}
	}
}
