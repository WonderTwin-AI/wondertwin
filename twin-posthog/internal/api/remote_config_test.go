package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/api"
	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

func rcGet(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(bodyOf(t, resp)), &m)
	return resp.StatusCode, m
}

// rcSetupWithStore starts the emulator and returns the store, so a test can
// soft-delete a flag before the update and delete routes exist.
func rcSetupWithStore(t *testing.T) (*httptest.Server, *store.MemoryStore) {
	t.Helper()
	memStore := store.New()
	twin := twincore.New(&twincore.Config{Name: "twin-posthog-test"})
	api.NewHandler(memStore, twin.Middleware()).Routes(twin.Router)
	srv := httptest.NewServer(twin.Router)
	t.Cleanup(srv.Close)
	return srv, memStore
}

// TestRemoteConfig holds the browser SDK's boot configuration (D6, ph-br-012,
// observed 2026-11-16): GET /array/{token}/config answers 200 JSON with
// analytics.endpoint "/i/v0/e/", supportedCompression and hasFeatureFlags.
// The remaining keys, the compression list and the hasFeatureFlags rule are
// INFERENCE: the probed body was cut and the full key set was not captured.
func TestRemoteConfig(t *testing.T) {
	t.Run("answers 200 JSON for any token", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		code, m := rcGet(t, srv.URL+"/array/phc_anything/config")
		if code != http.StatusOK {
			t.Fatalf("status %d, want 200", code)
		}
		if m["token"] != "phc_anything" {
			t.Errorf("token = %v, want the path token", m["token"])
		}
	})

	t.Run("points the SDK at the capture path posthog-js uses", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, m := rcGet(t, srv.URL+"/array/t/config")
		an, _ := m["analytics"].(map[string]any)
		if an["endpoint"] != "/i/v0/e/" {
			t.Errorf("analytics.endpoint = %v, want /i/v0/e/", an["endpoint"])
		}
	})

	t.Run("lists only compression the capture routes decode", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, m := rcGet(t, srv.URL+"/array/t/config")
		list, _ := m["supportedCompression"].([]any)
		if len(list) != 2 || list[0] != "gzip" || list[1] != "gzip-js" {
			t.Errorf("supportedCompression = %v, want [gzip gzip-js]", list)
		}
	})

	t.Run("carries the keys posthog-js reads at boot", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		_, m := rcGet(t, srv.URL+"/array/t/config")
		for _, k := range []string{"hasFeatureFlags", "autocapture_opt_out", "sessionRecording", "surveys",
			"siteApps", "heatmaps", "capturePerformance", "autocaptureExceptions", "defaultIdentifiedOnly",
			"elementsChainAsString"} {
			if _, ok := m[k]; !ok {
				t.Errorf("config lacks %q", k)
			}
		}
		if sa, ok := m["siteApps"].([]any); !ok || len(sa) != 0 {
			t.Errorf("siteApps = %v, want an empty array", m["siteApps"])
		}
	})

	t.Run("hasFeatureFlags follows the flag store", func(t *testing.T) {
		srv, st := rcSetupWithStore(t)
		_, m := rcGet(t, srv.URL+"/array/t/config")
		if m["hasFeatureFlags"] != false {
			t.Errorf("hasFeatureFlags = %v with no flags, want false", m["hasFeatureFlags"])
		}
		postFlag(t, srv.URL, `{"key":"alpha"}`)
		_, m = rcGet(t, srv.URL+"/array/t/config")
		if m["hasFeatureFlags"] != true {
			t.Errorf("hasFeatureFlags = %v with a flag, want true", m["hasFeatureFlags"])
		}
		st.SoftDeleteFlag(1)
		_, m = rcGet(t, srv.URL+"/array/t/config")
		if m["hasFeatureFlags"] != false {
			t.Errorf("hasFeatureFlags = %v after the only flag is deleted, want false", m["hasFeatureFlags"])
		}
	})

	t.Run("trailing slash and a missing token", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		if code, _ := rcGet(t, srv.URL+"/array/t/config/"); code != http.StatusOK {
			t.Errorf("trailing slash: status %d, want 200", code)
		}
		if code, _ := rcGet(t, srv.URL+"/array//config"); code == http.StatusOK {
			t.Errorf("an empty token answered 200")
		}
	})
}
