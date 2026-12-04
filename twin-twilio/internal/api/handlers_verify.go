package api

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/wondertwin-ai/wondertwin/twin-twilio/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

// verifyChannels are the channels Verify accepts. Only the SMS send was observed;
// the rest are accepted and seed a code the same way, with no delivery (del-004).
var verifyChannels = map[string]bool{"sms": true, "call": true, "email": true, "whatsapp": true, "sna": true}

var e164 = regexp.MustCompile(`^\+[1-9]\d{1,14}$`)

// liveVerification returns a verification that has not aged out. A verification
// past its time to live no longer exists: Twilio answers 404 and the kit clock
// drives it, so /admin/time/advance expires one (life-002).
func (h *Handler) liveVerification(sid string) (store.Verification, bool) {
	v, ok := h.store.Verifications.Get(sid)
	if !ok {
		return v, false
	}
	if !h.store.Clock.Now().Before(v.ExpiresAt.Time) {
		h.store.Verifications.Delete(sid)
		return v, false
	}
	return v, true
}

// findLiveVerification returns the newest live verification for a number on a
// service that still holds the send cap. An approved verification frees the
// number; pending, canceled and max_attempts_reached ones keep it (thr-002).
func (h *Handler) findLiveVerification(serviceSID, to string) (store.Verification, bool) {
	all := h.store.Verifications.List()
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].To == to && all[i].ServiceSID == serviceSID && all[i].Status != store.VerificationStatusApproved {
			if v, ok := h.liveVerification(all[i].SID); ok {
				return v, true
			}
		}
	}
	return store.Verification{}, false
}

// CreateVerification handles POST /v2/Services/{ServiceSid}/Verifications
// Sends a verification code to the given phone number.
func (h *Handler) CreateVerification(w http.ResponseWriter, r *http.Request) {
	serviceSID := chi.URLParam(r, "ServiceSid")

	if err := r.ParseForm(); err != nil {
		twilioError(w, http.StatusBadRequest, 60200, "Unable to parse form data: "+err.Error())
		return
	}

	to := r.FormValue("To")
	channel := r.FormValue("Channel")
	switch {
	case to == "":
		missingParam(w, "To")
		return
	case channel == "":
		missingParam(w, "Channel")
		return
	case !verifyChannels[channel]:
		twilioError(w, http.StatusBadRequest, 60200, "Invalid parameter: Channel")
		return
	case channel == "email" && !strings.Contains(to, "@"), channel != "email" && !e164.MatchString(to):
		twilioError(w, http.StatusBadRequest, 60200, "Invalid parameter `To`: "+to)
		return
	}
	// One verification per number on a service until it ages out or is approved (thr-002).
	if _, capped := h.findLiveVerification(serviceSID, to); capped {
		twilioError(w, http.StatusTooManyRequests, 60203, "Max send attempts reached")
		return
	}

	length := 6
	if svc, ok := h.store.VerifyServices.Get(serviceSID); ok {
		length = svc.CodeLength
	}
	now := h.store.Clock.Now()
	sid := h.store.NewSID("VE")
	ttl := time.Duration(h.store.OTPTTLSeconds) * time.Second

	v := store.Verification{
		SID:          sid,
		ServiceSID:   serviceSID,
		To:           to,
		Channel:      channel,
		Status:       store.VerificationStatusPending,
		Code:         h.generateCode(length),
		SendAttempts: []store.SendAttempt{{AttemptSID: h.store.NewSID("VL"), Channel: channel, Time: now.UTC()}},
		CreatedAt:    store.ISO(now),
		UpdatedAt:    store.ISO(now),
		ExpiresAt:    store.ISO(now.Add(ttl)),
		URL:          fmt.Sprintf("/v2/Services/%s/Verifications/%s", serviceSID, sid),
	}
	h.store.Verifications.Set(sid, v)

	twincore.JSON(w, http.StatusCreated, h.verificationResponse(r, v))
}

// CheckVerification handles POST /v2/Services/{ServiceSid}/VerificationCheck
// Checks a verification code against the stored verification.
func (h *Handler) CheckVerification(w http.ResponseWriter, r *http.Request) {
	serviceSID := chi.URLParam(r, "ServiceSid")

	if err := r.ParseForm(); err != nil {
		twilioError(w, http.StatusBadRequest, 60200, "Unable to parse form data: "+err.Error())
		return
	}

	to := r.FormValue("To")
	code := r.FormValue("Code")
	if to == "" {
		twilioError(w, http.StatusBadRequest, 60200, "A 'To' phone number or email is required.")
		return
	}
	if code == "" {
		twilioError(w, http.StatusBadRequest, 60200, "A 'Code' is required.")
		return
	}

	now := h.store.Clock.Now()

	// Find the most recent pending verification for this number + service
	verifications := h.store.Verifications.List()
	var found *store.Verification
	for i := len(verifications) - 1; i >= 0; i-- {
		v := verifications[i]
		if v.To == to && v.ServiceSID == serviceSID && v.Status == store.VerificationStatusPending {
			found = &v
			break
		}
	}

	if found == nil {
		twilioError(w, http.StatusNotFound, 60200, "Verification not found or already consumed.")
		return
	}

	// Check expiry
	if now.After(found.ExpiresAt.Time) {
		found.Status = store.VerificationStatusExpired
		found.UpdatedAt = store.ISO(now)
		h.store.Verifications.Set(found.SID, *found)
		twilioError(w, http.StatusNotFound, 60202, "Verification code has expired.")
		return
	}

	// Check code
	if found.Code == code {
		found.Status = store.VerificationStatusApproved
		found.Valid = true
	} else {
		// Twilio returns the verification with valid=false, not an error
		found.Valid = false
	}
	found.UpdatedAt = store.ISO(now)
	h.store.Verifications.Set(found.SID, *found)

	twincore.JSON(w, http.StatusOK, h.verificationResponse(r, *found))
}

// GetVerification handles GET /v2/Services/{ServiceSid}/Verifications/{Sid}
func (h *Handler) GetVerification(w http.ResponseWriter, r *http.Request) {
	v, ok := h.liveVerification(chi.URLParam(r, "Sid"))
	if !ok || v.ServiceSID != chi.URLParam(r, "ServiceSid") {
		resourceNotFound(w, r)
		return
	}
	twincore.JSON(w, http.StatusOK, h.verificationResponse(r, v))
}

// AdminListVerifications handles GET /admin/verifications
// Supports ?to={phone} query parameter for filtering.
func (h *Handler) AdminListVerifications(w http.ResponseWriter, r *http.Request) {
	to := r.URL.Query().Get("to")

	verifications := h.store.Verifications.List()

	if to != "" {
		var filtered []store.Verification
		for _, v := range verifications {
			if v.To == to {
				filtered = append(filtered, v)
			}
		}
		verifications = filtered
	}

	// Include codes in admin response
	type adminVerification struct {
		store.Verification
		Code string `json:"code"`
	}
	result := make([]adminVerification, len(verifications))
	for i, v := range verifications {
		result[i] = adminVerification{Verification: v, Code: v.Code}
	}

	twincore.JSON(w, http.StatusOK, map[string]any{
		"verifications": result,
		"total":         len(result),
	})
}

// AdminExpireVerification handles POST /admin/verifications/{sid}/expire
func (h *Handler) AdminExpireVerification(w http.ResponseWriter, r *http.Request) {
	sid := chi.URLParam(r, "sid")

	v, ok := h.store.Verifications.Get(sid)
	if !ok {
		twincore.Error(w, http.StatusNotFound, "Verification not found: "+sid)
		return
	}

	if v.Status != store.VerificationStatusPending {
		twincore.Error(w, http.StatusBadRequest, "Verification is not pending, current status: "+v.Status)
		return
	}

	v.Status = store.VerificationStatusCanceled
	v.UpdatedAt = store.ISO(h.store.Clock.Now())
	h.store.Verifications.Set(sid, v)

	twincore.JSON(w, http.StatusOK, h.verificationResponse(r, v))
}

// verificationResponse creates a Twilio-compatible verification response with the
// observed field set (env-009). The code is never included.
func (h *Handler) verificationResponse(r *http.Request, v store.Verification) map[string]any {
	attempts := make([]map[string]any, len(v.SendAttempts))
	for i, a := range v.SendAttempts {
		attempts[i] = map[string]any{
			"attempt_sid": a.AttemptSID,
			"channel":     a.Channel,
			"time":        a.Time.UTC().Format("2006-01-02T15:04:05.000Z"),
		}
	}
	return map[string]any{
		"sid":                v.SID,
		"service_sid":        v.ServiceSID,
		"account_sid":        h.store.AccountSID,
		"to":                 v.To,
		"channel":            v.Channel,
		"status":             v.Status,
		"valid":              v.Valid,
		"lookup":             map[string]any{"carrier": nil},
		"amount":             nil,
		"payee":              nil,
		"send_code_attempts": attempts,
		"date_created":       v.CreatedAt,
		"date_updated":       v.UpdatedAt,
		"url":                requestOrigin(r) + v.URL,
	}
}

// generateCode generates a deterministic numeric code of the given
// length using the store's RNG. Routing through store.RandDigit
// (rather than crypto/rand) keeps OTP output reproducible per seed:
// two seeded runs get the same OTP.
func (h *Handler) generateCode(length int) string {
	code := ""
	for i := 0; i < length; i++ {
		code += fmt.Sprintf("%d", h.store.RandDigit())
	}
	return code
}
