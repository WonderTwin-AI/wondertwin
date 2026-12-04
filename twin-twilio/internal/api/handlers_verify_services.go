package api

import (
	"net/http"
	"sort"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/wondertwin-ai/wondertwin/twin-twilio/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// Verify code lengths Twilio accepts for a service (env-007).
const (
	minCodeLength = 4
	maxCodeLength = 10
)

// resourceNotFound answers Twilio's 404 for a resource that does not exist,
// quoting the request path as the vendor does (env-007, captures v16, u04).
func resourceNotFound(w http.ResponseWriter, r *http.Request) {
	twilioError(w, http.StatusNotFound, 20404, "The requested resource "+r.URL.Path+" was not found")
}

// missingParam answers 400 20001 for a required form field that is absent.
func missingParam(w http.ResponseWriter, name string) {
	twilioError(w, http.StatusBadRequest, 20001, "Missing required parameter "+name+" in the post body")
}

// serviceView is a service as Twilio serialises it: the stored fields, an
// absolute url and the links to its child collections (env-009).
type serviceView struct {
	store.VerifyService
	Links map[string]string `json:"links"`
}

func newServiceView(r *http.Request, svc store.VerifyService) serviceView {
	self := requestOrigin(r) + svc.URL
	svc.URL = self
	links := map[string]string{}
	for key, path := range map[string]string{
		"access_tokens": "AccessTokens", "entities": "Entities", "messaging_configurations": "MessagingConfigurations",
		"rate_limits": "RateLimits", "verification_checks": "VerificationCheck", "verifications": "Verifications",
		"webhooks": "Webhooks",
	} {
		links[key] = self + "/" + path
	}
	return serviceView{VerifyService: svc, Links: links}
}

// ListVerifyServices handles GET /v2/Services in the v2 meta envelope (pag-002).
// Services come back in SID order, as the vendor's list does (capture v05).
func (h *Handler) ListVerifyServices(w http.ResponseWriter, r *http.Request) {
	services := h.store.VerifyServices.List()
	sort.Slice(services, func(i, j int) bool { return services[i].SID < services[j].SID })
	views := make([]serviceView, len(services))
	for i, svc := range services {
		views[i] = newServiceView(r, svc)
	}
	twincore.JSON(w, http.StatusOK, pageMeta(r, "services", views, func(v serviceView) string { return v.SID }))
}

// applyServiceForm copies the form fields a create or update carries onto svc.
// It reports false after answering 400 60200 for an out of range CodeLength.
func applyServiceForm(w http.ResponseWriter, r *http.Request, svc *store.VerifyService) bool {
	if v := r.FormValue("CodeLength"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < minCodeLength || n > maxCodeLength {
			twilioError(w, http.StatusBadRequest, 60200, "Invalid parameter: CodeLength")
			return false
		}
		svc.CodeLength = n
	}
	if v := r.FormValue("FriendlyName"); v != "" {
		svc.FriendlyName = v
	}
	for form, dst := range map[string]*bool{
		"LookupEnabled": &svc.LookupEnabled, "Psd2Enabled": &svc.Psd2Enabled,
		"SkipSmsToLandlines": &svc.SkipSMSToLandlines, "DtmfInputRequired": &svc.DTMFInputRequired,
		"DoNotShareWarningEnabled": &svc.DoNotShareWarningEnabled, "CustomCodeEnabled": &svc.CustomCodeEnabled,
		"VerifyEventSubscriptionEnabled": &svc.VerifyEventSubscriptionEnabled, "Push.IncludeDate": &svc.Push.IncludeDate,
	} {
		if b, err := strconv.ParseBool(r.FormValue(form)); err == nil {
			*dst = b
		}
	}
	for form, dst := range map[string]**string{
		"TtsName": &svc.TtsName, "DefaultTemplateSid": &svc.DefaultTemplateSID,
		"Push.ApnCredentialSid": &svc.Push.APNCredentialSID, "Push.FcmCredentialSid": &svc.Push.FCMCredentialSID,
		"Whatsapp.From": &svc.Whatsapp.From, "Whatsapp.MsgServiceSid": &svc.Whatsapp.MsgServiceSID,
	} {
		if v := r.FormValue(form); v != "" {
			*dst = &v
		}
	}
	if v := r.FormValue("Totp.Issuer"); v != "" {
		svc.Totp.Issuer = v
	}
	for form, dst := range map[string]*int{
		"Totp.CodeLength": &svc.Totp.CodeLength, "Totp.Skew": &svc.Totp.Skew, "Totp.TimeStep": &svc.Totp.TimeStep,
	} {
		if n, err := strconv.Atoi(r.FormValue(form)); err == nil {
			*dst = n
		}
	}
	return true
}

// CreateVerifyService handles POST /v2/Services
func (h *Handler) CreateVerifyService(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		twilioError(w, http.StatusBadRequest, 60200, "Unable to parse form data")
		return
	}
	friendlyName := r.FormValue("FriendlyName")
	if friendlyName == "" {
		missingParam(w, "FriendlyName")
		return
	}

	now := store.ISO(h.store.Clock.Now())
	sid := h.store.NewSID("VA")
	svc := store.VerifyService{
		SID:               sid,
		AccountSID:        h.store.AccountSID,
		FriendlyName:      friendlyName,
		CodeLength:        6,
		DTMFInputRequired: true,
		Totp:              store.VerifyTotp{CodeLength: 6, Issuer: friendlyName, Skew: 1, TimeStep: 30},
		DateCreated:       now,
		DateUpdated:       now,
		URL:               "/v2/Services/" + sid,
	}
	if !applyServiceForm(w, r, &svc) {
		return
	}
	h.store.VerifyServices.Set(sid, svc)
	twincore.JSON(w, http.StatusCreated, newServiceView(r, svc))
}

// GetVerifyService handles GET /v2/Services/{ServiceSid}
func (h *Handler) GetVerifyService(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.store.VerifyServices.Get(chi.URLParam(r, "ServiceSid"))
	if !ok {
		resourceNotFound(w, r)
		return
	}
	twincore.JSON(w, http.StatusOK, newServiceView(r, svc))
}

// UpdateVerifyService handles POST /v2/Services/{ServiceSid}
func (h *Handler) UpdateVerifyService(w http.ResponseWriter, r *http.Request) {
	sid := chi.URLParam(r, "ServiceSid")
	svc, ok := h.store.VerifyServices.Get(sid)
	if !ok {
		resourceNotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		twilioError(w, http.StatusBadRequest, 60200, "Unable to parse form data")
		return
	}
	if !applyServiceForm(w, r, &svc) {
		return
	}
	svc.DateUpdated = store.ISO(h.store.Clock.Now())
	h.store.VerifyServices.Set(sid, svc)
	twincore.JSON(w, http.StatusOK, newServiceView(r, svc))
}

// DeleteVerifyService handles DELETE /v2/Services/{ServiceSid}
func (h *Handler) DeleteVerifyService(w http.ResponseWriter, r *http.Request) {
	if !h.store.VerifyServices.Delete(chi.URLParam(r, "ServiceSid")) {
		resourceNotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// UpdateVerification handles POST /v2/Services/{ServiceSid}/Verifications/{Sid}
// Used to cancel a pending verification.
func (h *Handler) UpdateVerification(w http.ResponseWriter, r *http.Request) {
	sid := chi.URLParam(r, "Sid")
	v, ok := h.store.Verifications.Get(sid)
	if !ok {
		twilioError(w, http.StatusNotFound, 20404, "Verification not found")
		return
	}

	if err := r.ParseForm(); err == nil {
		if status := r.FormValue("Status"); status == "canceled" {
			if v.Status == store.VerificationStatusPending {
				v.Status = store.VerificationStatusCanceled
				v.UpdatedAt = store.ISO(h.store.Clock.Now())
				h.store.Verifications.Set(sid, v)
			}
		}
	}

	twincore.JSON(w, http.StatusOK, h.verificationResponse(r, v))
}
