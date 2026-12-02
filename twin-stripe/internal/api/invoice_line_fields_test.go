package api_test

import (
	"testing"
)

// Every invoice line Stripe returns names its invoice and carries subtotal
// and livemode (capture tax-2026-11-15 t15, quirk lifecycle-011).
func assertLineFields(t *testing.T, label string, inv map[string]any) {
	t.Helper()
	data := inv["lines"].(map[string]any)["data"].([]any)
	if len(data) == 0 {
		t.Fatalf("%s: no lines", label)
	}
	for i, d := range data {
		l := d.(map[string]any)
		if l["invoice"] != inv["id"] {
			t.Errorf("%s line %d: invoice = %v, want %v", label, i, l["invoice"], inv["id"])
		}
		if l["subtotal"] != l["amount"] {
			t.Errorf("%s line %d: subtotal = %v, want the amount %v", label, i, l["subtotal"], l["amount"])
		}
		if l["livemode"] != false {
			t.Errorf("%s line %d: livemode = %v, want false", label, i, l["livemode"])
		}
	}
}

func TestInvoiceItemLineFields(t *testing.T) {
	_, tc := setupStripe(t)
	cus := stripePost(tc, "/v1/customers?name=Lines", nil).AssertStatus(200).JSONMap()["id"].(string)
	inv := stripePost(tc, "/v1/invoices?customer="+cus, nil).AssertStatus(200).JSONMap()["id"].(string)
	stripePost(tc, "/v1/invoiceitems?customer="+cus+"&amount=46800&currency=usd&invoice="+inv, nil).AssertStatus(200)

	assertLineFields(t, "draft", stripeGet(tc, "/v1/invoices/"+inv).AssertStatus(200).JSONMap())
	assertLineFields(t, "finalized", stripePost(tc, "/v1/invoices/"+inv+"/finalize", nil).AssertStatus(200).JSONMap())
}

func TestSubscriptionAndProrationLineFields(t *testing.T) {
	_, tc := setupStripe(t)
	prod := stripePost(tc, "/v1/products?name=Plan", nil).AssertStatus(200).JSONMap()["id"].(string)
	price := func(amount string) string {
		return stripePost(tc, "/v1/prices?unit_amount="+amount+"&currency=usd&recurring[interval]=month&product="+prod, nil).
			AssertStatus(200).JSONMap()["id"].(string)
	}
	cheap, dear := price("1000"), price("3000")
	cus := stripePost(tc, "/v1/customers?name=Subscriber", nil).AssertStatus(200).JSONMap()["id"].(string)

	sub := stripePost(tc, "/v1/subscriptions?customer="+cus+"&items[0][price]="+cheap+"&expand[0]=latest_invoice", nil).
		AssertStatus(200).JSONMap()
	assertLineFields(t, "subscription invoice", sub["latest_invoice"].(map[string]any))

	tc.Post("/admin/time/advance", map[string]any{"duration": "360h"})
	upgraded := stripePost(tc, "/v1/subscriptions/"+sub["id"].(string)+"?items[0][price]="+dear+"&expand[0]=latest_invoice", nil).
		AssertStatus(200).JSONMap()
	assertLineFields(t, "proration invoice", upgraded["latest_invoice"].(map[string]any))
}
