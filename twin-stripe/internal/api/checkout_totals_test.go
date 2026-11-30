package api_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

// A session without automatic tax, as the pinned dahlia spec describes it:
// automatic_tax is required, with enabled false and the rest null, and the
// totals carry the lines' amounts with no discount, shipping or tax.
var (
	offAutomaticTax = map[string]any{
		"address_collection_precision": nil, "enabled": false, "liability": nil, "provider": nil, "status": nil,
	}
	untaxedTotals = map[string]any{"amount_discount": float64(0), "amount_shipping": float64(0), "amount_tax": float64(0)}
)

func assertUntaxedSession(t *testing.T, what string, cs map[string]any, subtotal float64) {
	t.Helper()
	if !reflect.DeepEqual(cs["automatic_tax"], offAutomaticTax) {
		t.Errorf("%s: automatic_tax = %#v, want %v", what, cs["automatic_tax"], offAutomaticTax)
	}
	if v, ok := cs["amount_subtotal"].(float64); !ok || v != subtotal {
		t.Errorf("%s: amount_subtotal = %#v, want %v", what, cs["amount_subtotal"], subtotal)
	}
	if v, ok := cs["amount_total"].(float64); !ok || v != subtotal {
		t.Errorf("%s: amount_total = %#v, want %v", what, cs["amount_total"], subtotal)
	}
	if !reflect.DeepEqual(cs["total_details"], untaxedTotals) {
		t.Errorf("%s: total_details = %#v, want %v", what, cs["total_details"], untaxedTotals)
	}
}

// untaxedCheckout creates a payment session of two lines, 2 x 1000 and
// 1 x 500, so its subtotal is 2500.
func untaxedCheckout(t *testing.T, tc *testutil.TwinClient) map[string]any {
	t.Helper()
	resp := stripePost(tc, "/v1/products?name=Widget", nil)
	resp.AssertStatus(200)
	prod := resp.JSONMap()["id"].(string)
	price := func(amount string) string {
		r := stripePost(tc, "/v1/prices?currency=usd&unit_amount="+amount+"&product="+prod, nil)
		r.AssertStatus(200)
		return r.JSONMap()["id"].(string)
	}
	p1, p2 := price("1000"), price("500")
	resp = stripePost(tc, "/v1/checkout/sessions?mode=payment&success_url=https://example.com/ok"+
		"&line_items[0][price]="+p1+"&line_items[0][quantity]=2&line_items[1][price]="+p2+"&line_items[1][quantity]=1", nil)
	resp.AssertStatus(200)
	return resp.JSONMap()
}

func TestCheckoutTotalsWithoutAutomaticTax(t *testing.T) {
	_, tc := setupStripe(t)
	cs := untaxedCheckout(t, tc)
	id := cs["id"].(string)
	assertUntaxedSession(t, "create", cs, 2500)

	resp := stripeGet(tc, "/v1/checkout/sessions/"+id)
	resp.AssertStatus(200)
	assertUntaxedSession(t, "retrieve", resp.JSONMap(), 2500)

	resp = stripeGet(tc, "/v1/checkout/sessions")
	resp.AssertStatus(200)
	data := resp.JSONMap()["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("list: %d sessions, want 1", len(data))
	}
	assertUntaxedSession(t, "list", data[0].(map[string]any), 2500)

	resp = stripePost(tc, "/v1/checkout/sessions/"+id+"/expire", nil)
	resp.AssertStatus(200)
	assertUntaxedSession(t, "expire", resp.JSONMap(), 2500)
}

// The expanded breakdown of an untaxed session lists no discounts and no taxes.
func TestCheckoutTotalsBreakdownWithoutAutomaticTax(t *testing.T) {
	_, tc := setupStripe(t)
	id := untaxedCheckout(t, tc)["id"].(string)
	resp := stripeGet(tc, "/v1/checkout/sessions/"+id+"?expand[]=total_details.breakdown")
	resp.AssertStatus(200)
	td, ok := resp.JSONMap()["total_details"].(map[string]any)
	if !ok {
		t.Fatalf("total_details = %#v, want an object", resp.JSONMap()["total_details"])
	}
	want := map[string]any{"discounts": []any{}, "taxes": []any{}}
	if !reflect.DeepEqual(td["breakdown"], want) {
		t.Errorf("breakdown = %#v, want %v", td["breakdown"], want)
	}
}

// Events are encoded without the response fill, so the session they carry
// must already hold the totals.
func TestCheckoutTotalsInSessionEvents(t *testing.T) {
	receiver := &webhookReceiver{}
	_, tc := setupStripeWithWebhooks(t, receiver)
	cs := untaxedCheckout(t, tc)
	stripePost(tc, "/admin/checkout/sessions/"+cs["id"].(string)+"/complete", nil).AssertStatus(200)

	seen := map[string]bool{}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(seen) < 2 {
		for i := 0; i < receiver.count(); i++ {
			ev, _ := receiver.get(i)
			typ, _ := ev["type"].(string)
			if (typ != "checkout.session.created" && typ != "checkout.session.completed") || seen[typ] {
				continue
			}
			seen[typ] = true
			obj := ev["data"].(map[string]any)["object"].(map[string]any)
			assertUntaxedSession(t, typ, obj, 2500)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(seen) < 2 {
		t.Fatalf("session events received: %v, want created and completed", seen)
	}
}
