package api

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Ingest bodies are read before any project-key check, so both the wire bytes
// and the decompressed output need a ceiling: a few-KB gzip bomb otherwise
// expands to hundreds of MB on an unauthenticated route. PostHog's own capture
// payloads are far below these.
const (
	maxIngestWireBytes    = 5 << 20
	maxIngestDecodedBytes = 20 << 20
)

// errIngestBodyTooLarge is returned when a body exceeds either ceiling. The
// ingest handlers surface it as a 400 with the usual PostHog error envelope.
var errIngestBodyTooLarge = errors.New("request body exceeds the maximum ingest size")

// readCaptureBody reads a PostHog ingest body, transparently handling the
// compression and form-wrapping variants emitted by posthog-js and other SDKs.
// Every ingest endpoint — /capture, /e, /i/v0/e, /batch, /decide and /flags —
// reads its body through here, so all of them accept the same shapes.
//
// Supported shapes:
//   - Raw JSON
//   - Form-encoded "data=<value>" (value may itself be base64+gzip)
//   - ?compression=gzip-js or ?compression=gzip — body (or "data" field) is gzip bytes
//   - ?compression=base64 — body (or "data" field) is base64-encoded JSON
//   - Content-Encoding: gzip — body is gzipped
//   - Unmarked gzip bytes (magic 1f 8b), as posthog-js 1.455.4 sends them
//
// It returns the decoded body and, separately, any api_key posted as a sibling
// form field of data=. The caller needs that key handed back because it is not
// part of the decoded body. A body over either ceiling above is rejected with
// errIngestBodyTooLarge rather than being buffered.
func readCaptureBody(r *http.Request) ([]byte, string, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxIngestWireBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read body: %w", err)
	}
	if len(raw) > maxIngestWireBytes {
		return nil, "", errIngestBodyTooLarge
	}

	// formKey carries an api_key posted as a sibling form field of data=, which
	// is how posthog-js sends it. It would otherwise be discarded here and the
	// request would look keyless to the ingest gate.
	var formKey string
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") ||
		(len(raw) >= 5 && bytes.HasPrefix(raw, []byte("data="))) {
		if values, perr := url.ParseQuery(string(raw)); perr == nil {
			formKey = values.Get("api_key")
			if d := values.Get("data"); d != "" {
				raw = []byte(d)
			}
		}
	}

	compression := r.URL.Query().Get("compression")
	if compression == "" && strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		compression = "gzip"
	}
	// posthog-js 1.455.4 sends gzip-js bodies as text/plain and strips the
	// ?compression= parameter, so unmarked gzip is recognised by its magic
	// bytes (INFERENCE from that SDK's behaviour, not observed on the vendor).
	if compression == "" && looksLikeGzip(raw) {
		compression = "gzip"
	}

	switch compression {
	case "gzip", "gzip-js":
		// posthog-js sends raw gzip bytes; the form-wrapped path may have
		// surfaced a base64-encoded gzip payload — try that first.
		if decoded, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw))); derr == nil && looksLikeGzip(decoded) {
			raw = decoded
		}
		gz, gerr := gzip.NewReader(bytes.NewReader(raw))
		if gerr != nil {
			return nil, "", fmt.Errorf("gzip reader: %w", gerr)
		}
		defer gz.Close()
		out, rerr := io.ReadAll(io.LimitReader(gz, maxIngestDecodedBytes+1))
		if rerr != nil {
			return nil, "", fmt.Errorf("gzip read: %w", rerr)
		}
		if len(out) > maxIngestDecodedBytes {
			return nil, "", errIngestBodyTooLarge
		}
		return out, formKey, nil
	case "base64":
		decoded, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if derr != nil {
			return nil, "", fmt.Errorf("base64 decode: %w", derr)
		}
		return decoded, formKey, nil
	default:
		return raw, formKey, nil
	}
}

func looksLikeGzip(b []byte) bool {
	return len(b) >= 2 && b[0] == 0x1f && b[1] == 0x8b
}

// readCaptureV1Body reads a capture v1 body. The v1 SDKs can send
// Content-Encoding: deflate, which the shared reader does not handle, so
// deflate is decoded here and everything else goes through readCaptureBody.
// Both zlib-wrapped (RFC 1950, what HTTP means by deflate) and raw (RFC 1951)
// streams are accepted, because senders emit both. INFERENCE: the vendor's
// behaviour for deflate was not observed. zstd and br are not decoded and
// fall through to a parse error (a stated divergence).
func readCaptureV1Body(r *http.Request) ([]byte, error) {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "deflate") {
		body, _, err := readCaptureBody(r)
		return body, err
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxIngestWireBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if len(raw) > maxIngestWireBytes {
		return nil, errIngestBodyTooLarge
	}
	var src io.Reader
	if zr, zerr := zlib.NewReader(bytes.NewReader(raw)); zerr == nil {
		defer zr.Close()
		src = zr
	} else {
		src = flate.NewReader(bytes.NewReader(raw))
	}
	out, err := io.ReadAll(io.LimitReader(src, maxIngestDecodedBytes+1))
	if err != nil {
		return nil, fmt.Errorf("deflate read: %w", err)
	}
	if len(out) > maxIngestDecodedBytes {
		return nil, errIngestBodyTooLarge
	}
	return out, nil
}
