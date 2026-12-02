package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// RemoteConfig handles GET /array/{token}/config, the browser SDK's boot
// configuration (D6, ph-br-012). The vendor answers 200 JSON for any project
// token; this emulator holds one project and accepts any non-empty token in
// the path.
//
// Observed 2026-11-16 (ph-br-012, obs-br-012): 200 JSON with
// analytics.endpoint "/i/v0/e/", autocapture and capture settings,
// supportedCompression, hasFeatureFlags, surveys and siteApps. The probed
// body was cut at 1500 characters, so the full key set was not captured. The
// emulator serves the keys posthog-js reads at boot (remote-config.ts) with
// documented defaults for the rest. Those values, and the compression list
// (the two the capture routes decode), are INFERENCE; the difference from
// the vendor body is stated in divergences.json at closure.
//
// The analytics endpoint is a path, so the browser SDK keeps posting to the
// host it loaded the config from and no absolute URL is built here.
func (h *Handler) RemoteConfig(w http.ResponseWriter, r *http.Request) {
	if tokenFromPath(r) == "" {
		// INFERENCE: the vendor's answer to an empty token was not observed.
		w.WriteHeader(http.StatusNotFound)
		return
	}
	twincore.JSON(w, http.StatusOK, map[string]any{
		"token":                 tokenFromPath(r),
		"supportedCompression":  []string{"gzip", "gzip-js"},
		"hasFeatureFlags":       h.hasFeatureFlags(),
		"captureDeadClicks":     false,
		"capturePerformance":    false,
		"autocapture_opt_out":   false,
		"autocaptureExceptions": false,
		"analytics":             map[string]any{"endpoint": "/i/v0/e/"},
		"elementsChainAsString": true,
		"sessionRecording":      false,
		"heatmaps":              false,
		"surveys":               false,
		"defaultIdentifiedOnly": true,
		"siteApps":              []any{},
	})
}

// hasFeatureFlags is true when the project holds a flag that is not deleted.
// INFERENCE: the vendor's rule for hasFeatureFlags was not observed.
func (h *Handler) hasFeatureFlags() bool {
	for _, f := range h.store.GetFeatureFlags() {
		if !f.Deleted {
			return true
		}
	}
	return false
}

func tokenFromPath(r *http.Request) string { return chi.URLParam(r, "token") }
