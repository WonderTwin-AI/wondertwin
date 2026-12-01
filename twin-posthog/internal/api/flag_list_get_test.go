package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/api"
	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// setupFlagsWithStore starts the emulator and returns the store, so a test can
// soft-delete a flag before the update and delete routes exist.
func setupFlagsWithStore(t *testing.T) (*httptest.Server, *store.MemoryStore) {
	t.Helper()
	memStore := store.New()
	twin := twincore.New(&twincore.Config{Name: "twin-posthog-test"})
	api.NewHandler(memStore, twin.Middleware()).Routes(twin.Router)
	srv := httptest.NewServer(twin.Router)
	t.Cleanup(srv.Close)
	return srv, memStore
}

func getJSON(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(bodyOf(t, resp)), &m)
	return resp.StatusCode, m
}

// TestFlagListGet holds flag list and read against what the vendor answers
// (ph-br-009, ph-br-007, D8): the list is {count, next, previous, results}
// with the full record per flag, without deleted flags and without internal
// survey-targeting flags; a read takes the numeric id, not the key. The
// not-found detail wording, one-page paging and reading a deleted flag are
// INFERENCE.
func TestFlagListGet(t *testing.T) {
	t.Run("empty list answers count 0 and null paging", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		code, m := getJSON(t, srv.URL+flagsPath)
		if code != http.StatusOK {
			t.Fatalf("status %d, want 200", code)
		}
		if m["count"] != float64(0) || m["next"] != nil || m["previous"] != nil {
			t.Errorf("envelope wrong: %v", m)
		}
		if res, ok := m["results"].([]any); !ok || len(res) != 0 {
			t.Errorf("results = %v, want an empty array", m["results"])
		}
	})

	t.Run("list answers full records in id order", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"first","name":"First"}`)
		postFlag(t, srv.URL, `{"key":"second","active":false}`)
		code, m := getJSON(t, srv.URL+flagsPath)
		if code != http.StatusOK {
			t.Fatalf("status %d, want 200", code)
		}
		res, _ := m["results"].([]any)
		if m["count"] != float64(2) || len(res) != 2 {
			t.Fatalf("count=%v results=%d, want 2", m["count"], len(res))
		}
		a, _ := res[0].(map[string]any)
		b, _ := res[1].(map[string]any)
		if a["key"] != "first" || a["id"] != float64(1) || b["key"] != "second" || b["id"] != float64(2) {
			t.Errorf("order or ids wrong: %v, %v", a["key"], b["key"])
		}
		if b["status"] != "INACTIVE" || b["active"] != false {
			t.Errorf("inactive flag record wrong: status=%v active=%v", b["status"], b["active"])
		}
		for _, f := range []string{"created_by", "created_at", "version", "filters", "tags", "experiment_set"} {
			if _, ok := a[f]; !ok {
				t.Errorf("list record lacks field %q", f)
			}
		}
	})

	t.Run("list omits deleted and survey-targeting flags", func(t *testing.T) {
		srv, st := setupFlagsWithStore(t)
		postFlag(t, srv.URL, `{"key":"kept"}`)
		postFlag(t, srv.URL, `{"key":"gone"}`)
		postFlag(t, srv.URL, `{"key":"survey-targeting-abc123"}`)
		if _, ok := st.SoftDeleteFlag(2); !ok {
			t.Fatal("soft delete of flag 2 failed")
		}
		_, m := getJSON(t, srv.URL+flagsPath)
		res, _ := m["results"].([]any)
		if m["count"] != float64(1) || len(res) != 1 {
			t.Fatalf("count=%v results=%d, want 1 (only the kept flag)", m["count"], len(res))
		}
		if a, _ := res[0].(map[string]any); a["key"] != "kept" {
			t.Errorf("listed %v, want kept", a["key"])
		}
	})

	t.Run("get takes the numeric id", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"alpha","name":"Alpha","tags":["x"]}`)
		code, m := getJSON(t, srv.URL+flagsPath+"1/")
		if code != http.StatusOK {
			t.Fatalf("status %d, want 200", code)
		}
		if m["id"] != float64(1) || m["key"] != "alpha" || m["name"] != "Alpha" {
			t.Errorf("record wrong: id=%v key=%v name=%v", m["id"], m["key"], m["name"])
		}
	})

	t.Run("get by key answers the not-found envelope", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"alpha"}`)
		code, m := getJSON(t, srv.URL+flagsPath+"alpha/")
		if code != http.StatusNotFound {
			t.Fatalf("status %d, want 404 (the id is numeric)", code)
		}
		if m["type"] != "invalid_request" || m["code"] != "not_found" {
			t.Errorf("not-found envelope wrong: %v", m)
		}
	})

	t.Run("get of an unknown id answers 404", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		code, m := getJSON(t, srv.URL+flagsPath+"999/")
		if code != http.StatusNotFound || m["code"] != "not_found" {
			t.Errorf("status %d body %v, want 404 not_found", code, m)
		}
	})

	t.Run("get without the trailing slash matches", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		postFlag(t, srv.URL, `{"key":"alpha"}`)
		if code, _ := getJSON(t, srv.URL+strings.TrimSuffix(flagsPath, "/")+"/1"); code != http.StatusOK {
			t.Errorf("status %d, want 200", code)
		}
	})

	t.Run("get of a soft-deleted flag answers the record as deleted", func(t *testing.T) {
		srv, st := setupFlagsWithStore(t)
		postFlag(t, srv.URL, `{"key":"alpha"}`)
		st.SoftDeleteFlag(1)
		code, m := getJSON(t, srv.URL+flagsPath+"1/")
		if code != http.StatusOK || m["deleted"] != true || m["status"] != "DELETED" {
			t.Errorf("status %d deleted=%v status=%v, want 200 deleted DELETED", code, m["deleted"], m["status"])
		}
	})
}
