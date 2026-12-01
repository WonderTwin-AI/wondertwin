package api_test

import "testing"

// Stripe returns only the hash named by a payment method's type: a card
// payment method has card and none of the other type hashes (capture
// pm-type-hashes, 2026-12-01).
func TestPaymentMethodCarriesOnlyItsTypeHash(t *testing.T) {
	_, tc := setupStripe(t)

	resp := stripePostWithParams(tc, "/v1/payment_methods", map[string]string{
		"type":        "card",
		"card[token]": "tok_visa",
	})
	resp.AssertStatus(200)
	created := resp.JSONMap()
	got := stripeGet(tc, "/v1/payment_methods/"+created["id"].(string))
	got.AssertStatus(200)

	for name, pm := range map[string]map[string]any{"create": created, "retrieve": got.JSONMap()} {
		if _, ok := pm["card"].(map[string]any); !ok {
			t.Errorf("%s: card hash missing: %v", name, pm["card"])
		}
		for _, other := range []string{"acss_debit", "sepa_debit", "us_bank_account", "ideal", "klarna", "link", "paypal"} {
			if v, present := pm[other]; present {
				t.Errorf("%s: card payment method carries %s = %v", name, other, v)
			}
		}
		if _, ok := pm["billing_details"].(map[string]any); !ok {
			t.Errorf("%s: billing_details not filled: %v", name, pm["billing_details"])
		}
	}
}
