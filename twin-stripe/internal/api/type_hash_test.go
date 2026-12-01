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

// A payment method of a type the emulator does not model still carries its
// own type hash, completed with the unset values, and no other type's hash.
func TestPaymentMethodOfUnmodelledTypeCarriesItsOwnHash(t *testing.T) {
	_, tc := setupStripe(t)

	resp := stripePostWithParams(tc, "/v1/payment_methods", map[string]string{
		"type": "sepa_debit",
	})
	resp.AssertStatus(200)
	created := resp.JSONMap()
	got := stripeGet(tc, "/v1/payment_methods/"+created["id"].(string))
	got.AssertStatus(200)

	for name, pm := range map[string]map[string]any{"create": created, "retrieve": got.JSONMap()} {
		hash, ok := pm["sepa_debit"].(map[string]any)
		if !ok {
			t.Fatalf("%s: sepa_debit hash missing: %v", name, pm["sepa_debit"])
		}
		if v, present := hash["last4"]; !present || v != nil {
			t.Errorf("%s: sepa_debit.last4 = %v (present %v), want null", name, v, present)
		}
		for _, other := range []string{"card", "acss_debit", "us_bank_account", "ideal"} {
			if v, present := pm[other]; present {
				t.Errorf("%s: sepa_debit payment method carries %s = %v", name, other, v)
			}
		}
	}
}
