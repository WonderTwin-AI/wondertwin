package api_test

import (
	"reflect"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

// The event sequences below were observed in the Stripe sandbox at dahlia
// on 2026-12-02 (quirk webhook-002 and its refresh). Each test reads the
// events one action emits, oldest first.

// eventCount is how many events the app emulator holds.
func eventCount(t *testing.T, tc *testutil.TwinClient) int {
	t.Helper()
	return len(allEvents(t, tc))
}

// allEvents returns every event, oldest first.
func allEvents(t *testing.T, tc *testutil.TwinClient) []map[string]any {
	t.Helper()
	data, _ := stripeGet(tc, "/v1/events?limit=100").AssertStatus(200).JSONMap()["data"].([]any)
	out := make([]map[string]any, len(data))
	for i, e := range data {
		out[len(data)-1-i] = e.(map[string]any)
	}
	return out
}

// eventsAfter returns the types of the events emitted after the first
// `before` events, oldest first, and their objects.
func eventsAfter(t *testing.T, tc *testutil.TwinClient, before int) ([]string, []map[string]any) {
	t.Helper()
	evs := allEvents(t, tc)[before:]
	types := make([]string, len(evs))
	objs := make([]map[string]any, len(evs))
	for i, e := range evs {
		types[i] = e["type"].(string)
		objs[i] = e["data"].(map[string]any)["object"].(map[string]any)
	}
	return types, objs
}

func assertEvents(t *testing.T, action string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s emitted %v, want %v", action, got, want)
	}
}

func TestCheckoutSessionCreateEmitsNoEvent(t *testing.T) {
	_, tc := setupStripe(t)
	before := eventCount(t, tc)
	stripePost(tc, "/v1/checkout/sessions?mode=payment&success_url=https://example.com/ok"+
		"&line_items[0][price_data][currency]=usd&line_items[0][price_data][unit_amount]=1000"+
		"&line_items[0][price_data][product_data][name]=Widget&line_items[0][quantity]=1", nil).AssertStatus(200)
	got, _ := eventsAfter(t, tc, before)
	assertEvents(t, "checkout session create", got, nil)
}

func TestPaymentIntentUpdateEmitsNoEvent(t *testing.T) {
	_, tc := setupStripe(t)
	pi := stripePost(tc, "/v1/payment_intents?amount=1500&currency=usd", nil).AssertStatus(200).JSONMap()["id"].(string)
	before := eventCount(t, tc)
	stripePost(tc, "/v1/payment_intents/"+pi+"?description=updated", nil).AssertStatus(200)
	got, _ := eventsAfter(t, tc, before)
	assertEvents(t, "payment intent update", got, nil)
}

func TestTransferEmitsOnlyCreated(t *testing.T) {
	_, tc := setupStripe(t)
	acct := stripePost(tc, "/v1/accounts", nil).AssertStatus(200).JSONMap()["id"].(string)
	before := eventCount(t, tc)
	stripePostWithParams(tc, "/v1/transfers", map[string]string{
		"amount": "5000", "currency": "usd", "destination": acct,
	}).AssertStatus(200)
	got, _ := eventsAfter(t, tc, before)
	assertEvents(t, "transfer create", got, []string{"transfer.created"})
}

func TestRefundEmitsRefundCreatedThenChargeRefunded(t *testing.T) {
	_, tc := setupStripe(t)
	pi := stripePost(tc, "/v1/payment_intents?amount=1500&currency=usd&payment_method=pm_card_visa&confirm=true", nil).
		AssertStatus(200).JSONMap()
	if pi["status"] != "succeeded" {
		t.Fatalf("payment intent status = %v, want succeeded", pi["status"])
	}
	before := eventCount(t, tc)
	refund := stripePost(tc, "/v1/refunds?payment_intent="+pi["id"].(string), nil).AssertStatus(200).JSONMap()
	got, objs := eventsAfter(t, tc, before)
	assertEvents(t, "refund create", got, []string{"refund.created", "charge.refunded"})
	if len(objs) > 0 && (objs[0]["object"] != "refund" || objs[0]["id"] != refund["id"]) {
		t.Errorf("refund.created object = %v %v, want refund %v", objs[0]["object"], objs[0]["id"], refund["id"])
	}
}

func TestInvoicePayEmitsPaidThenPaymentSucceeded(t *testing.T) {
	_, tc := setupStripe(t)
	cus := stripePost(tc, "/v1/customers?name=Payer", nil).AssertStatus(200).JSONMap()["id"].(string)
	stripePost(tc, "/v1/invoiceitems?customer="+cus+"&amount=3000&currency=usd", nil).AssertStatus(200)
	inv := stripePost(tc, "/v1/invoices?customer="+cus+"&pending_invoice_items_behavior=include", nil).AssertStatus(200).JSONMap()["id"].(string)
	stripePost(tc, "/v1/invoices/"+inv+"/finalize", nil).AssertStatus(200)
	before := eventCount(t, tc)
	stripePost(tc, "/v1/invoices/"+inv+"/pay", nil).AssertStatus(200)
	got, objs := eventsAfter(t, tc, before)

	var invoiceEvents []string
	for i, typ := range got {
		if objs[i]["object"] == "invoice" {
			invoiceEvents = append(invoiceEvents, typ)
		}
	}
	assertEvents(t, "invoice pay", invoiceEvents, []string{"invoice.paid", "invoice.payment_succeeded"})
}

func TestSubscriptionFirstInvoiceEmitsPaymentSucceeded(t *testing.T) {
	_, tc := setupStripe(t)
	cus := stripePost(tc, "/v1/customers?name=Subscriber", nil).AssertStatus(200).JSONMap()["id"].(string)
	prod := stripePost(tc, "/v1/products?name=Plan", nil).AssertStatus(200).JSONMap()["id"].(string)
	price := stripePost(tc, "/v1/prices?currency=usd&unit_amount=2000&recurring[interval]=month&product="+prod, nil).
		AssertStatus(200).JSONMap()["id"].(string)
	before := eventCount(t, tc)
	stripePost(tc, "/v1/subscriptions?customer="+cus+"&items[0][price]="+price, nil).AssertStatus(200)
	got, objs := eventsAfter(t, tc, before)

	var invoiceEvents []string
	for i, typ := range got {
		if objs[i]["object"] == "invoice" {
			invoiceEvents = append(invoiceEvents, typ)
		}
	}
	assertEvents(t, "subscription create", invoiceEvents, []string{"invoice.created", "invoice.paid", "invoice.payment_succeeded"})
}

func TestPaymentMethodAttachEmitsAttached(t *testing.T) {
	_, tc := setupStripe(t)
	cus := stripePost(tc, "/v1/customers?name=Holder", nil).AssertStatus(200).JSONMap()["id"].(string)
	pm := stripePost(tc, "/v1/payment_methods?type=card&card[token]=tok_visa", nil).AssertStatus(200).JSONMap()["id"].(string)
	before := eventCount(t, tc)
	stripePost(tc, "/v1/payment_methods/"+pm+"/attach?customer="+cus, nil).AssertStatus(200)
	got, objs := eventsAfter(t, tc, before)
	assertEvents(t, "payment method attach", got, []string{"payment_method.attached"})
	if len(objs) == 1 && objs[0]["customer"] != cus {
		t.Errorf("payment_method.attached customer = %v, want %s", objs[0]["customer"], cus)
	}
}
