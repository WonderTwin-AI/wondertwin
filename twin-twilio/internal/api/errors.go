package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// apiVersion is the only 2010-style API version the emulator serves.
const apiVersion = "2010-04-01"

// versionSegment matches a date-shaped first path segment such as 2010-04-01.
var versionSegment = regexp.MustCompile(`^/(\d{4}-\d{2}-\d{2})(/|$)`)

// Authentication messages, as observed on 2026-11-16 (auth-002, captures a01 and q12).
const (
	msgNoCredentials = "Authentication Error - No credentials provided"
	msgAuthenticate  = "Authenticate"
)

// twilioError writes Twilio's error envelope: {code, message, more_info, status}
// with more_info pointing at the error's documentation page, plus the
// X-Twilio-Error-Code header (env-001). The standard response headers come from
// the envelope middleware.
func twilioError(w http.ResponseWriter, status int, code int, message string) {
	data, _ := json.Marshal(map[string]any{
		"code":      code,
		"message":   message,
		"more_info": fmt.Sprintf("https://www.twilio.com/docs/errors/%d", code),
		"status":    status,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Twilio-Error-Code", strconv.Itoa(code))
	w.WriteHeader(status)
	w.Write(data)
}

// problemNotFound writes the application/problem+json 404 Twilio answers for an
// unknown API version (env-004, capture a04).
func problemNotFound(w http.ResponseWriter, path string) {
	data, _ := json.Marshal(map[string]any{
		"type":     "https://www.twilio.com/docs/api/errors/20404",
		"title":    "Not Found",
		"status":   http.StatusNotFound,
		"detail":   "The requested resource " + path + " was not found",
		"instance": path,
		"code":     20404,
	})
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("X-Twilio-Error-Code", "20404")
	w.WriteHeader(http.StatusNotFound)
	w.Write(data)
}

// notFound answers a path no route serves. Routing is resolved before
// authentication, so this answers 404 even with no credential (env-004).
func (h *Handler) notFound(w http.ResponseWriter, r *http.Request) {
	if m := versionSegment.FindStringSubmatch(r.URL.Path); len(m) == 3 && m[1] != apiVersion {
		problemNotFound(w, r.URL.Path)
		return
	}
	twilioError(w, http.StatusNotFound, 20404, "The requested resource "+r.URL.Path+" was not found")
}

// methodNotAllowed answers a routed path with an unsupported method (env-004).
func (h *Handler) methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	twilioError(w, http.StatusMethodNotAllowed, 20004,
		"The requested resource "+r.URL.Path+" does not support the attempted HTTP method "+r.Method)
}

// envelopeWriter stamps the standard Twilio headers just before the status line.
type envelopeWriter struct {
	http.ResponseWriter
	start   time.Time
	flight  int64
	written bool
}

func (e *envelopeWriter) stamp() {
	if e.written {
		return
	}
	e.written = true
	e.Header().Set("Twilio-Request-Duration", strconv.FormatFloat(time.Since(e.start).Seconds(), 'f', 3, 64))
	e.Header().Set("Twilio-Concurrent-Requests", strconv.FormatInt(e.flight, 10))
}

func (e *envelopeWriter) WriteHeader(code int) {
	e.stamp()
	e.ResponseWriter.WriteHeader(code)
}

func (e *envelopeWriter) Write(b []byte) (int, error) {
	e.stamp()
	return e.ResponseWriter.Write(b)
}

func (e *envelopeWriter) Unwrap() http.ResponseWriter { return e.ResponseWriter }

// envelope sets Twilio-Request-Id, Twilio-Request-Duration and
// Twilio-Concurrent-Requests on every answer (env-001). The request id is
// "RQ" plus 32 hex characters from a counter, so it never draws from the
// seeded random source that drives verification codes.
func (h *Handler) envelope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flight := h.inFlight.Add(1)
		defer h.inFlight.Add(-1)
		w.Header().Set("Twilio-Request-Id", fmt.Sprintf("RQ%032x", h.requestSeq.Add(1)))
		next.ServeHTTP(&envelopeWriter{ResponseWriter: w, start: time.Now(), flight: flight}, r)
	})
}

// basicAuthMiddleware validates Twilio-style HTTP Basic Auth (AccountSID:AuthToken).
// In sim mode, any non-empty credential pair is accepted; the answer for a
// missing or unusable credential is the observed 401 (auth-002).
func (h *Handler) basicAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user == "" || pass == "" {
			msg := msgAuthenticate
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				msg = msgNoCredentials
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="Twilio API"`)
			twilioError(w, http.StatusUnauthorized, 20003, msg)
			return
		}
		next.ServeHTTP(w, r)
	})
}
