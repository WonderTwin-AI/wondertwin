package api_test

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"net/http"
	"strings"
	"testing"
)

func zlibBytes(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return b.String()
}

func rawDeflateBytes(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.DefaultCompression)
	if err != nil {
		t.Fatalf("flate writer: %v", err)
	}
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatalf("flate write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("flate close: %v", err)
	}
	return b.String()
}

// TestCaptureV1Deflate holds Content-Encoding: deflate on capture v1 (the
// SDKs can send it). Both the zlib-wrapped and the raw stream are decoded;
// zstd and br are a stated divergence and answer a parse error. Deflate
// handling is INFERENCE: the vendor's behaviour was not observed.
func TestCaptureV1Deflate(t *testing.T) {
	valid := `{"created_at":"` + routeTime + `","batch":[` + v1Event(routeUUID1, "pv") + `]}`
	cases := []struct {
		name       string
		body       string
		encoding   string
		wantStatus int
		wantStored int
	}{
		{"zlib-wrapped deflate", zlibBytes(t, valid), "deflate", http.StatusOK, 1},
		{"raw deflate", rawDeflateBytes(t, valid), "deflate", http.StatusOK, 1},
		{"encoding name is case-insensitive", zlibBytes(t, valid), "Deflate", http.StatusOK, 1},
		{"corrupt deflate", "not deflate bytes", "deflate", http.StatusBadRequest, 0},
		{"empty deflate body", "", "deflate", http.StatusBadRequest, 0},
		{"deflate of a non-batch body", zlibBytes(t, `{"created_at":"` + routeTime + `"}`), "deflate", http.StatusBadRequest, 0},
		{"zstd is not decoded", "\x28\xb5\x2f\xfd", "zstd", http.StatusBadRequest, 0},
		{"br is not decoded", "\x0b\x02\x80", "br", http.StatusBadRequest, 0},
		{"no encoding stays plain JSON", valid, "", http.StatusOK, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := setupPostHog(t)
			resp := postV1(t, srv.URL, tc.body, func(h http.Header) {
				if tc.encoding != "" {
					h.Set("Content-Encoding", tc.encoding)
				}
			})
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, tc.wantStatus, bodyOf(t, resp))
			}
			if got := storedEventCount(t, srv.URL); got != tc.wantStored {
				t.Fatalf("stored %d events, want %d", got, tc.wantStored)
			}
		})
	}

	t.Run("deflate bomb is bounded", func(t *testing.T) {
		srv, _ := setupPostHog(t)
		big := zlibBytes(t, strings.Repeat("a", 21<<20))
		resp := postV1(t, srv.URL, big, func(h http.Header) { h.Set("Content-Encoding", "deflate") })
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status %d, want 400: %s", resp.StatusCode, bodyOf(t, resp))
		}
		if got := storedEventCount(t, srv.URL); got != 0 {
			t.Fatalf("stored %d events, want 0", got)
		}
	})
}
