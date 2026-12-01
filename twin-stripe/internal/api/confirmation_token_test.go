package api_test

import (
	"sort"
	"strings"
	"testing"
)

// A confirmation token as Stripe returns it at dahlia, for a card payment
// method with no billing details collected (capture pm-type-hashes p03,
// 2026-12-01), as a seed supplies it.
func seededConfirmationToken() map[string]any {
	return map[string]any{
		"confirmation_tokens": map[string]any{
			"ctoken_seeded": map[string]any{
				"id":         "ctoken_seeded",
				"object":     "confirmation_token",
				"created":    1796144125,
				"expires_at": 1796187325,
				"livemode":   false,
				"payment_method_preview": map[string]any{
					"type": "card",
					"billing_details": map[string]any{
						"address": map[string]any{
							"city": nil, "country": nil, "line1": nil,
							"line2": nil, "postal_code": nil, "state": nil,
						},
					},
					"card": map[string]any{
						"brand": "visa", "last4": "4242", "exp_month": 12,
						"exp_year": 2027, "funding": "credit", "country": "US",
					},
				},
			},
		},
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestConfirmationTokenPreviewIsObject(t *testing.T) {
	_, tc := setupStripe(t)
	tc.Post("/admin/state", seededConfirmationToken()).AssertStatus(200)

	resp := stripeGet(tc, "/v1/confirmation_tokens/ctoken_seeded")
	resp.AssertStatus(200)
	ct := resp.JSONMap()

	// The keys Stripe returns, from the capture.
	want := "created expires_at id livemode mandate_data metadata object payment_intent payment_method_options payment_method_preview return_url setup_future_usage setup_intent shipping use_stripe_sdk"
	if got := strings.Join(keys(ct), " "); got != want {
		t.Errorf("token keys:\n got %s\nwant %s", got, want)
	}
	for _, k := range []string{"mandate_data", "metadata", "payment_intent", "payment_method_options", "return_url", "setup_future_usage", "setup_intent", "shipping"} {
		if ct[k] != nil {
			t.Errorf("%s = %v, want null", k, ct[k])
		}
	}
	if ct["use_stripe_sdk"] != true {
		t.Errorf("use_stripe_sdk = %v, want true", ct["use_stripe_sdk"])
	}

	preview, ok := ct["payment_method_preview"].(map[string]any)
	if !ok {
		t.Fatalf("payment_method_preview = %T %v, want an object", ct["payment_method_preview"], ct["payment_method_preview"])
	}
	wantPreview := "allow_redisplay billing_details card customer customer_account type"
	if got := strings.Join(keys(preview), " "); got != wantPreview {
		t.Errorf("preview keys:\n got %s\nwant %s", got, wantPreview)
	}
	if preview["type"] != "card" || preview["allow_redisplay"] != "unspecified" {
		t.Errorf("type = %v, allow_redisplay = %v", preview["type"], preview["allow_redisplay"])
	}
	if preview["customer"] != nil || preview["customer_account"] != nil {
		t.Errorf("customer = %v, customer_account = %v, want null", preview["customer"], preview["customer_account"])
	}
	card, _ := preview["card"].(map[string]any)
	if card["brand"] != "visa" || card["last4"] != "4242" {
		t.Errorf("card = %v", card)
	}
	bd, _ := preview["billing_details"].(map[string]any)
	wantBD := "address email name phone tax_id"
	if got := strings.Join(keys(bd), " "); got != wantBD {
		t.Errorf("billing_details keys: got %s, want %s", got, wantBD)
	}
	addr, ok := bd["address"].(map[string]any)
	if !ok || len(addr) != 6 || addr["city"] != nil {
		t.Errorf("billing_details.address = %v, want the seeded object of nulls", bd["address"])
	}
}

func TestConfirmationTokenStateRoundTrip(t *testing.T) {
	_, tc := setupStripe(t)
	tc.Post("/admin/state", seededConfirmationToken()).AssertStatus(200)

	state := tc.Get("/admin/state")
	state.AssertStatus(200)
	tc.Post("/admin/reset", nil).AssertStatus(200)
	tc.Post("/admin/state", state.JSONMap()).AssertStatus(200)

	resp := stripeGet(tc, "/v1/confirmation_tokens/ctoken_seeded")
	resp.AssertStatus(200)
	preview, _ := resp.JSONMap()["payment_method_preview"].(map[string]any)
	if card, _ := preview["card"].(map[string]any); card["last4"] != "4242" {
		t.Errorf("preview lost across a state round-trip: %s", resp.Body)
	}
}

func TestConfirmationTokenStringPreviewRefused(t *testing.T) {
	_, tc := setupStripe(t)
	seed := seededConfirmationToken()
	seed["confirmation_tokens"].(map[string]any)["ctoken_seeded"].(map[string]any)["payment_method_preview"] = "pm_card_visa"

	resp := tc.Post("/admin/state", seed)
	resp.AssertStatus(400)
	resp.AssertBodyContains("payment_method_preview")
}

func TestConfirmationTokenPreviewWithoutTypeRefused(t *testing.T) {
	_, tc := setupStripe(t)
	seed := seededConfirmationToken()
	delete(seed["confirmation_tokens"].(map[string]any)["ctoken_seeded"].(map[string]any)["payment_method_preview"].(map[string]any), "type")

	resp := tc.Post("/admin/state", seed)
	resp.AssertStatus(400)
	resp.AssertBodyContains("payment_method_preview.type")
}
