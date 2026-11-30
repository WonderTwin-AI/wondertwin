package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// Vendor routes have several path segments; the rest of the admin path after
// /admin/fault/ is the endpoint the fault applies to.
func TestFaultRouteMultiSegmentEndpoint(t *testing.T) {
	mw := twincore.NewMiddleware(&twincore.Config{Name: "test"}, nil)
	h := NewHandler(newMockState(), mw, nil)
	r := chi.NewRouter()
	h.Routes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/admin/fault/v1/customers", "application/json",
		strings.NewReader(`{"status_code":500}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /admin/fault/v1/customers = %d, want 200", resp.StatusCode)
	}
	if mw.Faults.Check("/v1/customers") == nil {
		t.Fatalf("fault not registered for /v1/customers; registered: %v", mw.Faults.All())
	}

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/admin/fault/v1/customers", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /admin/fault/v1/customers = %d, want 200", resp.StatusCode)
	}
	if len(mw.Faults.All()) != 0 {
		t.Errorf("fault still registered after DELETE: %v", mw.Faults.All())
	}
}

// A path parameter in the endpoint (an object id) is part of the endpoint.
func TestFaultRouteEndpointWithID(t *testing.T) {
	mw := twincore.NewMiddleware(&twincore.Config{Name: "test"}, nil)
	h := NewHandler(newMockState(), mw, nil)
	r := chi.NewRouter()
	h.Routes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/admin/fault/v1/customers/cus_1", "application/json",
		strings.NewReader(`{"status_code":503}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if mw.Faults.Check("/v1/customers/cus_1") == nil {
		t.Fatalf("fault not registered for /v1/customers/cus_1; registered: %v", mw.Faults.All())
	}
}
