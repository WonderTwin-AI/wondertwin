package api_test

import (
	"encoding/json"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

// stripeGoError mirrors the fields stripe-go decodes from an error response
// into *stripe.Error; code is a string there.
type stripeGoError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// A fault injected through the admin API reaches a multi-segment vendor route,
// and its default body decodes the way stripe-go decodes a Stripe error.
func TestInjectedFault(t *testing.T) {
	_, tc := setupStripe(t)
	admin := testutil.NewAdminClient(tc)

	admin.InjectFault("/v1/customers", map[string]any{"status_code": 500}).AssertStatus(200)

	resp := stripePost(tc, "/v1/customers?email=fault@example.com", nil)
	resp.AssertStatus(500)
	var se stripeGoError
	if err := json.Unmarshal(resp.Body, &se); err != nil {
		t.Fatalf("fault body does not decode as a Stripe error: %v; body %s", err, resp.Body)
	}
	if se.Error.Type != "api_error" || se.Error.Message == "" {
		t.Errorf("fault error = %+v, want type api_error with a message", se.Error)
	}

	admin.RemoveFault("/v1/customers").AssertStatus(200)
	stripePost(tc, "/v1/customers?email=fault@example.com", nil).AssertStatus(200)
}
