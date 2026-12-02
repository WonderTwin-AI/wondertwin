package api_test

import (
	"sort"
	"strings"
	"testing"
)

// The spec marks these properties nullable, but Stripe returns them unset as
// [] or as an object of nulls (quirks null-002 and null-003, sandbox captures
// null-001-2026-12-01 and pm-type-hashes-2026-12-01).

func assertNullAddress(t *testing.T, what string, bd map[string]any) {
	t.Helper()
	addr, ok := bd["address"].(map[string]any)
	if !ok {
		t.Errorf("%s: billing_details.address = %v, want an object of nulls", what, bd["address"])
		return
	}
	var keys []string
	for k, v := range addr {
		keys = append(keys, k)
		if v != nil {
			t.Errorf("%s: billing_details.address.%s = %v, want null", what, k, v)
		}
	}
	sort.Strings(keys)
	if got, want := strings.Join(keys, " "), "city country line1 line2 postal_code state"; got != want {
		t.Errorf("%s: billing_details.address keys %q, want %q", what, got, want)
	}
}

func TestNullableReturnedEmpty_InvoiceTaxAndDiscountTotals(t *testing.T) {
	_, tc := setupStripe(t)
	cus := newCustomer(t, tc)

	resp := stripePost(tc, "/v1/invoices?customer="+cus, nil)
	resp.AssertStatus(200)
	inv := resp.JSONMap()
	id := inv["id"].(string)
	got := stripeGet(tc, "/v1/invoices/"+id)
	got.AssertStatus(200)
	list := stripeGet(tc, "/v1/invoices?customer="+cus)
	list.AssertStatus(200)
	data, _ := list.JSONMap()["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("GET /v1/invoices: %d invoices, want 1", len(data))
	}
	for what, m := range map[string]map[string]any{
		"POST /v1/invoices":     inv,
		"GET /v1/invoices/{id}": got.JSONMap(),
		"GET /v1/invoices data": data[0].(map[string]any),
	} {
		assertEmptyArray(t, what, m, "total_discount_amounts")
		assertEmptyArray(t, what, m, "total_taxes")
		// Spec-nullable fields Stripe does return as null stay null.
		for _, k := range []string{"account_tax_ids", "custom_fields"} {
			if v, present := m[k]; !present || v != nil {
				t.Errorf("%s: %s = %v (present %v), want null", what, k, v, present)
			}
		}
	}

	events := stripeGet(tc, "/v1/events?type=invoice.created")
	events.AssertStatus(200)
	found := false
	for _, e := range events.JSONMap()["data"].([]any) {
		obj := e.(map[string]any)["data"].(map[string]any)["object"].(map[string]any)
		if obj["id"] == id {
			found = true
			assertEmptyArray(t, "invoice.created", obj, "total_discount_amounts")
			assertEmptyArray(t, "invoice.created", obj, "total_taxes")
		}
	}
	if !found {
		t.Errorf("no invoice.created event for %s", id)
	}
}

func TestNullableReturnedEmpty_PaymentMethodBillingAddress(t *testing.T) {
	_, tc := setupStripe(t)

	resp := stripePostWithParams(tc, "/v1/payment_methods", map[string]string{
		"type":        "card",
		"card[token]": "tok_visa",
	})
	resp.AssertStatus(200)
	created := resp.JSONMap()
	got := stripeGet(tc, "/v1/payment_methods/"+created["id"].(string))
	got.AssertStatus(200)

	for what, pm := range map[string]map[string]any{"create": created, "retrieve": got.JSONMap()} {
		bd, ok := pm["billing_details"].(map[string]any)
		if !ok {
			t.Fatalf("%s: billing_details = %v", what, pm["billing_details"])
		}
		assertNullAddress(t, what, bd)
		for _, k := range []string{"email", "name", "phone", "tax_id"} {
			if v, present := bd[k]; !present || v != nil {
				t.Errorf("%s: billing_details.%s = %v (present %v), want null", what, k, v, present)
			}
		}
	}
}

func TestNullableReturnedEmpty_ConfirmationTokenPreviewAddress(t *testing.T) {
	_, tc := setupStripe(t)
	seed := seededConfirmationToken()
	preview := seed["confirmation_tokens"].(map[string]any)["ctoken_seeded"].(map[string]any)["payment_method_preview"].(map[string]any)
	delete(preview, "billing_details")
	tc.Post("/admin/state", seed).AssertStatus(200)

	resp := stripeGet(tc, "/v1/confirmation_tokens/ctoken_seeded")
	resp.AssertStatus(200)
	p := resp.JSONMap()["payment_method_preview"].(map[string]any)
	bd, ok := p["billing_details"].(map[string]any)
	if !ok {
		t.Fatalf("preview billing_details = %v", p["billing_details"])
	}
	assertNullAddress(t, "confirmation token preview", bd)
}
