package api_test

import (
	"testing"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

// Stripe's behaviour these tests hold the app emulator to was observed in
// the sandbox at dahlia on 2026-12-02 (quirk lifecycle-011 and its
// refresh): an item names a draft and joins it, newest line first; a new
// invoice leaves pending items alone unless asked to include them.

func stripeDelete(tc *testutil.TwinClient, path string) *testutil.Response {
	return tc.DoWithHeaders("DELETE", path, nil, map[string]string{
		"Authorization": "Bearer sk_test_sim_123",
	})
}

func draftCustomer(t *testing.T, tc *testutil.TwinClient) string {
	t.Helper()
	return stripePost(tc, "/v1/customers?name=DraftItems", nil).AssertStatus(200).JSONMap()["id"].(string)
}

func newDraft(t *testing.T, tc *testutil.TwinClient, cus, extra string) string {
	t.Helper()
	return stripePost(tc, "/v1/invoices?customer="+cus+extra, nil).AssertStatus(200).JSONMap()["id"].(string)
}

func addItem(t *testing.T, tc *testutil.TwinClient, cus, inv, amount string) string {
	t.Helper()
	path := "/v1/invoiceitems?customer=" + cus + "&currency=usd&amount=" + amount
	if inv != "" {
		path += "&invoice=" + inv
	}
	return stripePost(tc, path, nil).AssertStatus(200).JSONMap()["id"].(string)
}

func lineItems(t *testing.T, inv map[string]any) []string {
	t.Helper()
	var items []string
	for _, l := range inv["lines"].(map[string]any)["data"].([]any) {
		items = append(items, l.(map[string]any)["invoice_item"].(string))
	}
	return items
}

func assertTotals(t *testing.T, label string, inv map[string]any, want float64) {
	t.Helper()
	for _, k := range []string{"subtotal", "total", "amount_due"} {
		if inv[k] != want {
			t.Errorf("%s: %s = %v, want %v", label, k, inv[k], want)
		}
	}
}

func TestInvoiceItemJoinsDraftInvoice(t *testing.T) {
	_, tc := setupStripe(t)
	cus := draftCustomer(t, tc)
	inv := newDraft(t, tc, cus, "")

	a := addItem(t, tc, cus, inv, "2000")
	b := addItem(t, tc, cus, inv, "300")

	draft := stripeGet(tc, "/v1/invoices/"+inv).AssertStatus(200).JSONMap()
	assertTotals(t, "draft", draft, 2300)
	if got := lineItems(t, draft); len(got) != 2 || got[0] != b || got[1] != a {
		t.Errorf("draft lines = %v, want newest first [%s %s]", got, b, a)
	}

	final := stripePost(tc, "/v1/invoices/"+inv+"/finalize", nil).AssertStatus(200).JSONMap()
	assertTotals(t, "finalized", final, 2300)
}

func TestDeletingInvoiceItemLeavesDraft(t *testing.T) {
	_, tc := setupStripe(t)
	cus := draftCustomer(t, tc)
	inv := newDraft(t, tc, cus, "")
	a := addItem(t, tc, cus, inv, "2000")
	b := addItem(t, tc, cus, inv, "300")

	stripeDelete(tc, "/v1/invoiceitems/"+b).AssertStatus(200)

	draft := stripeGet(tc, "/v1/invoices/"+inv).AssertStatus(200).JSONMap()
	assertTotals(t, "after delete", draft, 2000)
	if got := lineItems(t, draft); len(got) != 1 || got[0] != a {
		t.Errorf("lines after delete = %v, want [%s]", got, a)
	}
}

func TestNewInvoiceLeavesPendingItemsUnlessIncluded(t *testing.T) {
	_, tc := setupStripe(t)
	cus := draftCustomer(t, tc)
	pending := addItem(t, tc, cus, "", "1000")

	excluded := stripePost(tc, "/v1/invoices?customer="+cus, nil).AssertStatus(200).JSONMap()
	assertTotals(t, "default", excluded, 0)
	if got := lineItems(t, excluded); len(got) != 0 {
		t.Errorf("default create pulled in %v, want no lines", got)
	}
	if item := stripeGet(tc, "/v1/invoiceitems/"+pending).JSONMap(); item["invoice"] != nil {
		t.Errorf("item invoice after default create = %v, want null", item["invoice"])
	}

	included := stripePost(tc, "/v1/invoices?customer="+cus+"&pending_invoice_items_behavior=include", nil).AssertStatus(200).JSONMap()
	assertTotals(t, "include", included, 1000)
	if got := lineItems(t, included); len(got) != 1 || got[0] != pending {
		t.Errorf("include lines = %v, want [%s]", got, pending)
	}
}

func TestIncludedPendingItemsListNewestFirst(t *testing.T) {
	_, tc := setupStripe(t)
	cus := draftCustomer(t, tc)
	var created []string
	for i := 0; i < 12; i++ {
		created = append(created, addItem(t, tc, cus, "", "100"))
	}

	inv := stripePost(tc, "/v1/invoices?customer="+cus+"&pending_invoice_items_behavior=include", nil).AssertStatus(200).JSONMap()
	got := lineItems(t, inv)
	if len(got) != len(created) {
		t.Fatalf("include lines = %v, want %d lines", got, len(created))
	}
	for i, id := range got {
		if want := created[len(created)-1-i]; id != want {
			t.Fatalf("include lines = %v, want newest first, reverse of %v", got, created)
		}
	}
}

func TestIncludedPendingItemsNewestFirstAfterStateLoad(t *testing.T) {
	_, tc := setupStripe(t)
	cus := draftCustomer(t, tc)

	state := tc.Get("/admin/state").JSONMap()
	item := func(id string, created int) map[string]any {
		return map[string]any{"id": id, "object": "invoiceitem", "customer": cus, "amount": 100,
			"currency": "usd", "quantity": 1, "created": created}
	}
	state["invoice_items"] = map[string]any{
		"ii_2":  item("ii_2", 1000),
		"ii_10": item("ii_10", 2000),
	}
	tc.Post("/admin/state", state).AssertStatus(200)

	inv := stripePost(tc, "/v1/invoices?customer="+cus+"&pending_invoice_items_behavior=include", nil).AssertStatus(200).JSONMap()
	if got := lineItems(t, inv); len(got) != 2 || got[0] != "ii_10" || got[1] != "ii_2" {
		t.Errorf("include lines = %v, want newest first [ii_10 ii_2]", got)
	}
}

func TestIncludeWithMissingCouponLeavesItemsPending(t *testing.T) {
	_, tc := setupStripe(t)
	cus := draftCustomer(t, tc)
	pending := addItem(t, tc, cus, "", "1000")

	stripePost(tc, "/v1/invoices?customer="+cus+"&pending_invoice_items_behavior=include&discounts[0][coupon]=coup_missing", nil).AssertStatus(400)
	if item := stripeGet(tc, "/v1/invoiceitems/"+pending).AssertStatus(200).JSONMap(); item["invoice"] != nil {
		t.Errorf("item invoice after rejected create = %v, want null", item["invoice"])
	}

	included := stripePost(tc, "/v1/invoices?customer="+cus+"&pending_invoice_items_behavior=include", nil).AssertStatus(200).JSONMap()
	if got := lineItems(t, included); len(got) != 1 || got[0] != pending {
		t.Errorf("include lines after rejected create = %v, want [%s]", got, pending)
	}
}

type itemErrorCase struct {
	name, method, path        string
	typ, code, message, param string
}

func TestInvoiceItemDraftErrors(t *testing.T) {
	_, tc := setupStripe(t)
	cus := draftCustomer(t, tc)
	other := draftCustomer(t, tc)
	inv := newDraft(t, tc, cus, "")
	attached := addItem(t, tc, cus, inv, "2000")

	cases := []itemErrorCase{
		{"missing invoice", "POST", "/v1/invoiceitems?customer=" + cus + "&amount=500&currency=usd&invoice=in_missing",
			"invalid_request_error", "resource_missing", "No such invoice: 'in_missing'", "invoice"},
		{"another customer's invoice", "POST", "/v1/invoiceitems?customer=" + other + "&amount=500&currency=usd&invoice=" + inv,
			"invalid_request_error", "", "Invoice ownership does not match customer " + other + ".", ""},
	}
	run := func(c itemErrorCase) {
		resp := tc.DoWithHeaders(c.method, c.path, nil, map[string]string{"Authorization": "Bearer sk_test_sim_123"})
		resp.AssertStatus(400)
		e := resp.JSONMap()["error"].(map[string]any)
		for k, want := range map[string]string{"type": c.typ, "code": c.code, "message": c.message, "param": c.param} {
			got, _ := e[k].(string)
			if got != want {
				t.Errorf("%s: error %s = %q, want %q", c.name, k, got, want)
			}
		}
	}
	for _, c := range cases {
		run(c)
	}

	stripePost(tc, "/v1/invoices/"+inv+"/finalize", nil).AssertStatus(200)
	for _, c := range []itemErrorCase{
		{"item on a finalized invoice", "POST", "/v1/invoiceitems?customer=" + cus + "&amount=500&currency=usd&invoice=" + inv,
			"invalid_request_error", "invoice_not_editable", "This invoice is no longer editable.", "invoice"},
		{"delete an item on a finalized invoice", "DELETE", "/v1/invoiceitems/" + attached,
			"invalid_request_error", "", "Can't delete an invoice item that is attached to an invoice that is no longer editable", ""},
	} {
		run(c)
	}

	final := stripeGet(tc, "/v1/invoices/"+inv).AssertStatus(200).JSONMap()
	assertTotals(t, "finalized after refused changes", final, 2000)
}

func TestPercentOffDiscountFollowsItemsAddedToDraft(t *testing.T) {
	_, tc := setupStripe(t)
	coupon := stripePost(tc, "/v1/coupons?duration=once&percent_off=25", nil).AssertStatus(200).JSONMap()["id"].(string)
	cus := draftCustomer(t, tc)
	inv := newDraft(t, tc, cus, "&discounts[0][coupon]="+coupon)

	addItem(t, tc, cus, inv, "10000")

	draft := stripeGet(tc, "/v1/invoices/"+inv).AssertStatus(200).JSONMap()
	if draft["subtotal"] != 10000.0 || draft["total"] != 7500.0 {
		t.Errorf("subtotal %v total %v, want 10000 and 7500", draft["subtotal"], draft["total"])
	}
}
