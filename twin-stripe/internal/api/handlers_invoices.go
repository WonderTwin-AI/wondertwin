package api

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/wondertwin-ai/wondertwin/twin-stripe/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

func (h *Handler) CreateInvoice(w http.ResponseWriter, r *http.Request) {
	if err := parseFormOrJSON(r); err != nil {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "parse_error", err.Error())
		return
	}
	if !h.requireTaxSetUp(w, r, false) {
		return
	}

	customer := r.FormValue("customer")
	if customer == "" {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_missing", "Missing required param: customer.")
		return
	}

	id := h.store.StripeID(h.store.Invoices.NextID())
	inv := store.Invoice{
		ID:               id,
		Object:           "invoice",
		Customer:         customer,
		Status:           "draft",
		Currency:         r.FormValue("currency"),
		CollectionMethod: "charge_automatically",
		Number:           "INV-" + id,
		Livemode:         false,
		Metadata:         parseMetadata(r),
		Created:          h.store.Now(),
	}
	if inv.Currency == "" {
		inv.Currency = "usd"
	}
	if cm := r.FormValue("collection_method"); cm != "" {
		inv.CollectionMethod = cm
	}

	couponID := r.FormValue("discounts[0][coupon]")
	var coup store.Coupon
	if couponID != "" {
		var ok bool
		if coup, ok = h.store.Coupons.Get(couponID); !ok {
			stripeError(w, http.StatusBadRequest, "invalid_request_error", "resource_missing", "No such coupon: "+couponID)
			return
		}
	}

	// Stripe leaves a customer's pending invoice items pending unless the
	// request asks for them; then they join the draft like any other item.
	inv.Lines = &store.InvoiceLines{Object: "list", Data: []store.InvoiceLine{}, URL: "/v1/invoices/" + id + "/lines"}
	if r.FormValue("pending_invoice_items_behavior") == "include" {
		pending := h.store.InvoiceItems.Filter(func(_ string, ii store.InvoiceItem) bool {
			return ii.Customer == customer && ii.Invoice == ""
		})
		sort.SliceStable(pending, func(i, j int) bool { return pending[i].Created < pending[j].Created })
		for _, ii := range pending {
			ii.Invoice = id
			h.store.InvoiceItems.Set(ii.ID, ii)
			addItemLine(&inv, ii)
		}
	}

	// Apply discount if coupon provided.
	if couponID != "" {
		coup.TimesRedeemed++
		h.store.Coupons.Set(couponID, coup)

		d := h.newDiscount(coup, customer, "", id)
		inv.Discounts = []string{d.ID}
		inv.TotalDiscountAmounts = []store.DiscountAmount{{Amount: couponDiscount(coup, inv.Subtotal), Discount: d.ID}}
	}

	// Apply default tax rates if provided.
	var rates []store.TaxRate
	for i := 0; i < 10; i++ {
		trID := r.FormValue("default_tax_rates[" + strconv.Itoa(i) + "]")
		if trID == "" {
			break
		}
		if tr, ok := h.store.TaxRates.Get(trID); ok {
			rates = append(rates, tr)
		}
	}
	inv.DefaultTaxRates = rates
	inv.AutomaticTax.Enabled = automaticTaxRequested(r)
	h.applyInvoiceTax(&inv)

	h.store.Invoices.Set(id, inv)
	h.emitEvent("invoice.created", mapFromJSON(inv))

	twincore.JSON(w, http.StatusOK, inv)
}

// UpdateInvoice handles POST /v1/invoices/{id}.
// Only draft invoices can be updated.
func (h *Handler) UpdateInvoice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	inv, ok := h.store.Invoices.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoice: "+id)
		return
	}
	if inv.Status != "draft" {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "invoice_not_editable",
			"Invoice is not a draft. Only draft invoices can be updated.")
		return
	}
	if err := parseFormOrJSON(r); err != nil {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "parse_error", err.Error())
		return
	}
	if !h.requireTaxSetUp(w, r, false) {
		return
	}

	meta, ok := updateMetadata(w, r, inv.Metadata)
	if !ok {
		return
	}
	inv.Metadata = meta

	if v := r.FormValue("description"); v != "" {
		inv.Description = v
	}
	if v := r.FormValue("default_payment_method"); v != "" {
		inv.DefaultPaymentMethod = v
	}
	if v := r.FormValue("collection_method"); v != "" {
		inv.CollectionMethod = v
	}
	if v := r.FormValue("automatic_tax[enabled]"); v != "" {
		inv.AutomaticTax.Enabled = v == "true"
	}
	h.applyInvoiceTax(&inv)

	h.store.Invoices.Set(id, inv)
	h.emitEvent("invoice.updated", mapFromJSON(inv))
	twincore.JSON(w, http.StatusOK, inv)
}

func (h *Handler) GetInvoice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	inv, ok := h.store.Invoices.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoice: "+id)
		return
	}
	twincore.JSON(w, http.StatusOK, inv)
}

func (h *Handler) FinalizeInvoice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	inv, ok := h.store.Invoices.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoice: "+id)
		return
	}
	if inv.Status != "draft" {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "invoice_not_draft", "Invoice is not a draft.")
		return
	}
	if !h.taxReadyToFinalize(w, &inv) {
		return
	}
	inv.Status = "open"
	inv.HostedInvoiceURL = fmt.Sprintf("https://invoice.stripe.com/i/%s", id)
	h.store.Invoices.Set(id, inv)
	h.emitEvent("invoice.finalized", mapFromJSON(inv))
	twincore.JSON(w, http.StatusOK, inv)
}

// SendInvoice handles POST /v1/invoices/{id}/send.
// Finalizes the invoice if still draft, then marks it as sent.
func (h *Handler) SendInvoice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	inv, ok := h.store.Invoices.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoice: "+id)
		return
	}
	if inv.Status != "open" && inv.Status != "draft" {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "invoice_not_sendable",
			"Invoice status is "+inv.Status+", which is not sendable.")
		return
	}
	if inv.Status == "draft" {
		if !h.taxReadyToFinalize(w, &inv) {
			return
		}
		inv.Status = "open"
		inv.HostedInvoiceURL = fmt.Sprintf("https://invoice.stripe.com/i/%s", id)
		h.emitEvent("invoice.finalized", mapFromJSON(inv))
	}
	h.store.Invoices.Set(id, inv)
	h.emitEvent("invoice.sent", mapFromJSON(inv))
	twincore.JSON(w, http.StatusOK, inv)
}

func (h *Handler) PayInvoice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	inv, ok := h.store.Invoices.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoice: "+id)
		return
	}
	if inv.Status != "open" {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "invoice_not_open", "Invoice is not open.")
		return
	}

	// Create a PaymentIntent + Charge for the invoice amount.
	if inv.Total > 0 {
		piID := h.store.StripeID(h.store.PaymentIntents.NextID())
		pi := store.PaymentIntent{
			ID:             piID,
			Object:         "payment_intent",
			Amount:         inv.Total,
			AmountReceived: inv.Total,
			Currency:       inv.Currency,
			Customer:       inv.Customer,
			Description:    "Invoice " + inv.Number,
			Status:         "succeeded",
			CaptureMethod:  "automatic",
			ClientSecret:   piID + "_secret_" + h.randomHex(12),
			Livemode:       false,
			Created:        h.store.Now(),
		}
		chargeID := h.createChargeForPI(&pi)
		pi.LatestCharge = chargeID
		h.store.PaymentIntents.Set(piID, pi)
		h.store.CreditBalance("", inv.Currency, inv.Total)
		h.store.RecordBalanceTransaction("charge", chargeID, inv.Currency, inv.Total, 0)
		h.emitEvent("payment_intent.succeeded", mapFromJSON(pi))

		inv.PaymentIntent = piID
	}

	inv.Status = "paid"
	inv.Paid = true
	inv.AmountPaid = inv.Total
	inv.AmountRemaining = 0
	inv.AmountDue = 0

	h.store.Invoices.Set(id, inv)
	h.emitInvoicePaid(inv)
	twincore.JSON(w, http.StatusOK, inv)
}

func (h *Handler) VoidInvoice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	inv, ok := h.store.Invoices.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoice: "+id)
		return
	}
	if inv.Status != "open" && inv.Status != "draft" {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "invoice_not_voidable", "Invoice cannot be voided.")
		return
	}
	inv.Status = "void"
	h.store.Invoices.Set(id, inv)
	h.emitEvent("invoice.voided", mapFromJSON(inv))
	twincore.JSON(w, http.StatusOK, inv)
}

func (h *Handler) ListInvoices(w http.ResponseWriter, r *http.Request) {
	limit := parseLimit(r, 10)
	customerFilter := r.URL.Query().Get("customer")
	subFilter := r.URL.Query().Get("subscription")

	statusFilter := r.URL.Query().Get("status")
	page, ok := paginate(w, r, h.store.Invoices, "invoice", limit, func(inv store.Invoice) bool {
		return (customerFilter == "" || inv.Customer == customerFilter) &&
			(subFilter == "" || inv.Subscription == subFilter) &&
			(statusFilter == "" || inv.Status == statusFilter)
	})
	if !ok {
		return
	}
	twincore.JSON(w, http.StatusOK, map[string]any{
		"object": "list", "url": "/v1/invoices", "has_more": page.HasMore, "data": page.Data,
	})
}

// --- Invoice Items ---

func (h *Handler) CreateInvoiceItem(w http.ResponseWriter, r *http.Request) {
	if err := parseFormOrJSON(r); err != nil {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "parse_error", err.Error())
		return
	}

	customer := r.FormValue("customer")
	if customer == "" {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "parameter_missing", "Missing required param: customer.")
		return
	}

	id := h.store.StripeID(h.store.InvoiceItems.NextID())
	ii := store.InvoiceItem{
		ID:          id,
		Object:      "invoiceitem",
		Customer:    customer,
		Invoice:     r.FormValue("invoice"),
		Price:       r.FormValue("price"),
		Description: r.FormValue("description"),
		Currency:    r.FormValue("currency"),
		Quantity:    1,
		Livemode:    false,
		Metadata:    parseMetadata(r),
		Created:     h.store.Now(),
	}
	if ii.Currency == "" {
		ii.Currency = "usd"
	}
	if v := r.FormValue("amount"); v != "" {
		ii.Amount, _ = strconv.ParseInt(v, 10, 64)
	}
	if v := r.FormValue("unit_amount"); v != "" {
		ii.UnitAmount, _ = strconv.ParseInt(v, 10, 64)
		if ii.Amount == 0 {
			ii.Amount = ii.UnitAmount * ii.Quantity
		}
	}
	if v := r.FormValue("quantity"); v != "" {
		ii.Quantity, _ = strconv.ParseInt(v, 10, 64)
		if ii.UnitAmount > 0 {
			ii.Amount = ii.UnitAmount * ii.Quantity
		}
	}

	var inv store.Invoice
	if ii.Invoice != "" {
		var ok bool
		if inv, ok = h.editableInvoiceFor(w, ii.Invoice, customer); !ok {
			return
		}
	}

	h.store.InvoiceItems.Set(id, ii)
	if ii.Invoice != "" {
		addItemLine(&inv, ii)
		h.recomputeInvoice(&inv)
		h.store.Invoices.Set(inv.ID, inv)
	}
	twincore.JSON(w, http.StatusOK, ii)
}

// editableInvoiceFor returns the draft invoice an invoice item for customer
// may join, or writes the error Stripe gives: a missing invoice, another
// customer's invoice, or one that is no longer a draft (lifecycle-011).
func (h *Handler) editableInvoiceFor(w http.ResponseWriter, invoiceID, customer string) (store.Invoice, bool) {
	inv, ok := h.store.Invoices.Get(invoiceID)
	if !ok {
		writeError(w, http.StatusBadRequest, apiError{Type: "invalid_request_error", Code: "resource_missing", Message: "No such invoice: '" + invoiceID + "'", Param: "invoice"})
		return inv, false
	}
	if inv.Customer != customer {
		stripeError(w, http.StatusBadRequest, "invalid_request_error", "",
			"Invoice ownership does not match customer "+customer+".")
		return inv, false
	}
	if inv.Status != "draft" {
		writeError(w, http.StatusBadRequest, apiError{Type: "invalid_request_error", Code: "invoice_not_editable", Message: "This invoice is no longer editable.", Param: "invoice"})
		return inv, false
	}
	return inv, true
}

// addItemLine adds the line billing ii to inv. Stripe lists the newest
// line first.
func addItemLine(inv *store.Invoice, ii store.InvoiceItem) {
	line := store.InvoiceLine{
		ID:          inv.ID + "_il_" + ii.ID,
		Object:      "line_item",
		Amount:      ii.Amount,
		Subtotal:    ii.Amount,
		Invoice:     inv.ID,
		Currency:    ii.Currency,
		Description: ii.Description,
		Quantity:    ii.Quantity,
		Type:        "invoiceitem",
		InvoiceItem: ii.ID,
	}
	if inv.Lines == nil {
		inv.Lines = &store.InvoiceLines{Object: "list", URL: "/v1/invoices/" + inv.ID + "/lines"}
	}
	inv.Lines.Data = append([]store.InvoiceLine{line}, inv.Lines.Data...)
	inv.Subtotal += ii.Amount
}

// removeItemLine drops the line billing item itemID from inv.
func removeItemLine(inv *store.Invoice, itemID string) {
	if inv.Lines == nil {
		return
	}
	kept := inv.Lines.Data[:0]
	for _, l := range inv.Lines.Data {
		if l.Type == "invoiceitem" && l.InvoiceItem == itemID {
			inv.Subtotal -= l.Amount
			continue
		}
		kept = append(kept, l)
	}
	inv.Lines.Data = kept
}

// recomputeInvoice re-derives a draft's discount, tax and totals after its
// lines change.
func (h *Handler) recomputeInvoice(inv *store.Invoice) {
	if len(inv.TotalDiscountAmounts) > 0 {
		if coup, did := h.firstCoupon(inv.Discounts); coup != nil {
			inv.TotalDiscountAmounts = []store.DiscountAmount{{Amount: couponDiscount(*coup, inv.Subtotal), Discount: did}}
		}
	}
	h.applyInvoiceTax(inv)
}

// couponDiscount is what coup takes off subtotal.
func couponDiscount(coup store.Coupon, subtotal int64) int64 {
	if coup.PercentOff > 0 {
		return int64(float64(subtotal) * coup.PercentOff / 100)
	}
	return min(coup.AmountOff, subtotal)
}

func (h *Handler) GetInvoiceItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ii, ok := h.store.InvoiceItems.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoiceitem: "+id)
		return
	}
	twincore.JSON(w, http.StatusOK, ii)
}

func (h *Handler) DeleteInvoiceItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ii, ok := h.store.InvoiceItems.Get(id)
	if !ok {
		stripeError(w, http.StatusNotFound, "invalid_request_error", "resource_missing", "No such invoiceitem: "+id)
		return
	}
	if ii.Invoice != "" {
		if inv, ok := h.store.Invoices.Get(ii.Invoice); ok {
			if inv.Status != "draft" {
				stripeError(w, http.StatusBadRequest, "invalid_request_error", "",
					"Can't delete an invoice item that is attached to an invoice that is no longer editable")
				return
			}
			removeItemLine(&inv, id)
			h.recomputeInvoice(&inv)
			h.store.Invoices.Set(inv.ID, inv)
		}
	}
	h.store.InvoiceItems.Delete(id)
	twincore.JSON(w, http.StatusOK, map[string]any{"id": id, "object": "invoiceitem", "deleted": true})
}

// newDiscount records a discount for coupon, applied to a subscription or an
// invoice, and returns it. Dahlia subscriptions and invoices reference their
// discounts by ID in discounts[], expandable to these objects.
func (h *Handler) newDiscount(coup store.Coupon, customer, subscription, invoice string) store.Discount {
	id := h.store.StripeID(h.store.Discounts.NextID())
	d := store.Discount{
		ID:           id,
		Object:       "discount",
		Coupon:       &coup,
		Customer:     customer,
		Subscription: subscription,
		Invoice:      invoice,
		Start:        h.store.Now(),
	}
	h.store.Discounts.Set(id, d)
	return d
}

// firstCoupon returns the coupon of the first known discount in ids.
func (h *Handler) firstCoupon(ids []string) (*store.Coupon, string) {
	for _, id := range ids {
		if d, ok := h.store.Discounts.Get(id); ok && d.Coupon != nil {
			return d.Coupon, id
		}
	}
	return nil, ""
}

// indexedFormValues reads name[0][field], name[1][field], ... in order.
func indexedFormValues(r *http.Request, name, field string) []string {
	var out []string
	for i := 0; ; i++ {
		v := r.FormValue(name + "[" + strconv.Itoa(i) + "][" + field + "]")
		if v == "" {
			return out
		}
		out = append(out, v)
	}
}

// emitInvoicePaid emits the events Stripe sends when an invoice is paid, in
// its order: invoice.paid, then invoice.payment_succeeded.
func (h *Handler) emitInvoicePaid(inv store.Invoice) {
	h.emitEvent("invoice.paid", mapFromJSON(inv))
	h.emitEvent("invoice.payment_succeeded", mapFromJSON(inv))
}
