// Package api implements the PostHog-compatible HTTP API handlers for the twin.
package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// Handler holds all API handler state.
type Handler struct {
	store *store.MemoryStore
	mw    *twincore.Middleware
}

// corsAllowHeaders is the preflight allow list for the headers posthog-js and
// the PostHog SDKs send: the project key header the ingest routes read, the
// body-encoding header, and the four PostHog-* headers capture v1 uses. The
// list comes from the SDK sources (INFERENCE); the vendor's own preflight
// answer was not captured (divergences.json states this at closure).
const corsAllowHeaders = "Accept, Authorization, Content-Type, Content-Encoding, " +
	"X-PostHog-Api-Key, PostHog-Sdk-Info, PostHog-Attempt, PostHog-Request-Id, PostHog-Request-Timestamp"

// NewHandler creates a new API handler.
func NewHandler(s *store.MemoryStore, mw *twincore.Middleware) *Handler {
	mw.CORSAllowHeaders = corsAllowHeaders
	return &Handler{store: s, mw: mw}
}

// Routes mounts the PostHog API routes and admin extras.
func (h *Handler) Routes(r chi.Router) {
	// PostHog ingest routes. /capture, /e, /i/v0/e, /batch, /decide and /flags require a
	// non-empty project key — any of the sources resolveAPIKey checks — and
	// answer 401 without one: /capture, /e, /i/v0/e and /batch with the capture
	// service's text/plain body (ingest_errors.go), /decide and /flags with
	// noKeyError's JSON object. Any key is accepted: this twin has no
	// project registry, so the check is admission only. /i/v1/analytics/events
	// (capture v1) instead takes a Bearer token and answers 401 with its own
	// JSON error (capture_v1.go). The flag definitions routes are not gated
	// by a project key: they take a bearer and ?token= (FlagDefinitions).
	r.Group(func(r chi.Router) {
		r.Use(h.mw.FaultInjection)

		r.Post("/capture", h.CaptureEvent)
		r.Post("/capture/", h.CaptureEvent)
		r.Post("/batch", h.BatchCapture)
		r.Post("/batch/", h.BatchCapture)
		r.Post("/e", h.CaptureEvent) // JS SDK alternative endpoint
		r.Post("/e/", h.CaptureEvent)
		// posthog-js's current default capture path: same handler, validation
		// and rejection bodies as /e/ (ph-ee-007, ph-ee-014).
		r.Post("/i/v0/e", h.CaptureEvent)
		r.Post("/i/v0/e/", h.CaptureEvent)
		r.Post("/i/v1/analytics/events", h.CaptureV1) // capture v1, opt-in
		r.Post("/i/v1/analytics/events/", h.CaptureV1)
		r.Post("/decide/", h.Decide) // Feature flag evaluation
		r.Post("/decide", h.Decide)
		r.Post("/flags", h.Flags) // Feature flags v2
		r.Post("/flags/", h.Flags)
		// Local evaluation: the poll the SDKs make for flag definitions. The
		// credential is a bearer, checked in FlagDefinitions, not a project key.
		r.Get("/flags/definitions", h.FlagDefinitions)
		r.Get("/flags/definitions/", h.FlagDefinitions)
		r.Get("/api/feature_flag/local_evaluation", h.FlagDefinitions)
		r.Get("/api/feature_flag/local_evaluation/", h.FlagDefinitions)
	})

	// Feature Flag Management API
	r.Route("/api/projects/{project_id}/feature_flags", func(r chi.Router) {
		r.Use(h.mw.FaultInjection)

		r.Get("/", h.ListFeatureFlags)
		r.Post("/", h.CreateFeatureFlag)
		r.Get("/{flag_id}", h.GetFeatureFlag)
		r.Get("/{flag_id}/", h.GetFeatureFlag)
		r.Put("/{flag_id}", h.ReplaceFeatureFlag)
		r.Put("/{flag_id}/", h.ReplaceFeatureFlag)
		r.Patch("/{flag_id}", h.UpdateFeatureFlag)
		r.Patch("/{flag_id}/", h.UpdateFeatureFlag)
		r.Delete("/{flag_id}", h.DeleteFeatureFlag)
		r.Delete("/{flag_id}/", h.DeleteFeatureFlag)
		r.Get("/{flag_id}/remote_config", h.FlagRemoteConfig)
		r.Get("/{flag_id}/remote_config/", h.FlagRemoteConfig)
	})

	// Browser SDK remote config, served from the ingestion host.
	r.Group(func(r chi.Router) {
		r.Use(h.mw.FaultInjection)

		r.Get("/array/{token}/config", h.RemoteConfig)
		r.Get("/array/{token}/config/", h.RemoteConfig)
	})

	// Early Access Features
	r.Get("/api/early_access_features", h.ListEarlyAccessFeatures)
	r.Get("/api/early_access_features/", h.ListEarlyAccessFeatures)

	// Admin extras (no auth required)
	r.Get("/admin/events", h.AdminListEvents)
	r.Post("/admin/seed", h.AdminSeed)
	r.Post("/admin/feature-flags", h.AdminSetFeatureFlags)
	r.Get("/admin/feature-flags", h.AdminGetFeatureFlags)
	r.Get("/admin/persons", h.AdminListPersons)
	r.Get("/admin/aliases", h.AdminListAliases)
	r.Get("/admin/groups", h.AdminListGroups)
}

// apiKeyFromRequest extracts the PostHog project key from the places PostHog
// accepts one outside the request body: the X-PostHog-Api-Key header, the
// Authorization header, and the ?api_key query param.
func apiKeyFromRequest(r *http.Request) string {
	if key := r.Header.Get("X-PostHog-Api-Key"); key != "" {
		return key
	}
	if auth := r.Header.Get("Authorization"); auth != "" {
		return auth
	}
	if key := r.URL.Query().Get("api_key"); key != "" {
		return key
	}
	return ""
}

// noKeyError writes PostHog's response to a missing project key.
func noKeyError(w http.ResponseWriter) {
	twincore.JSON(w, http.StatusUnauthorized, map[string]any{
		"type":   "authentication_error",
		"code":   "invalid_api_key",
		"detail": "Project API key invalid. You can find your project API key in PostHog project settings.",
	})
}
