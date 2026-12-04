// Package store defines the Twilio twin's state types and in-memory store.
package store

import "time"

// Message represents a Twilio SMS message.
type Message struct {
	SID          string       `json:"sid"`
	AccountSID   string       `json:"account_sid"`
	To           string       `json:"to"`
	From         string       `json:"from"`
	Body         string       `json:"body"`
	Status       string       `json:"status"`
	Direction    string       `json:"direction"`
	NumSegments  string       `json:"num_segments"`
	NumMedia     string       `json:"num_media"`
	Price        string       `json:"price,omitempty"`
	PriceUnit    string       `json:"price_unit"`
	ErrorCode    *int         `json:"error_code"`
	ErrorMessage string       `json:"error_message,omitempty"`
	DateCreated  RFC2822Time  `json:"date_created"`
	DateUpdated  RFC2822Time  `json:"date_updated"`
	DateSent     *RFC2822Time `json:"date_sent,omitempty"`
	URI          string       `json:"uri"`
}

// Message status constants matching Twilio's lifecycle.
const (
	MessageStatusQueued    = "queued"
	MessageStatusSending   = "sending"
	MessageStatusSent      = "sent"
	MessageStatusDelivered = "delivered"
	MessageStatusFailed    = "failed"
)

// Verification represents a Twilio Verify verification attempt.
type Verification struct {
	SID          string        `json:"sid"`
	ServiceSID   string        `json:"service_sid"`
	To           string        `json:"to"`
	Channel      string        `json:"channel"`
	Status       string        `json:"status"`
	Code         string        `json:"-"` // hidden from API responses
	Valid        bool          `json:"valid"`
	Attempts     int           `json:"attempts"` // check answers that did not approve it
	SendAttempts []SendAttempt `json:"send_code_attempts"`
	CreatedAt    ISOTime       `json:"date_created"`
	UpdatedAt    ISOTime       `json:"date_updated"`
	ExpiresAt    ISOTime       `json:"date_expires"`
	URL          string        `json:"url"`
}

// SendAttempt is one delivery of a code. Time keeps its milliseconds (env-009).
type SendAttempt struct {
	AttemptSID string    `json:"attempt_sid"`
	Channel    string    `json:"channel"`
	Time       time.Time `json:"time"`
}

// Verification status constants matching Twilio Verify lifecycle.
const (
	VerificationStatusPending  = "pending"
	VerificationStatusApproved = "approved"
	VerificationStatusCanceled = "canceled"
	VerificationStatusExpired  = "expired"

	// VerificationStatusMaxAttemptsReached is what a verification reads after its
	// sixth check (thr-002).
	VerificationStatusMaxAttemptsReached = "max_attempts_reached"
)

// VerifyService represents a Twilio Verify Service with the field set observed
// on 2026-11-16 (env-009): the spec's fields plus mailer_sid, without passkeys.
// URL is the path; responses prefix the origin the caller reached.
type VerifyService struct {
	SID                            string         `json:"sid"`
	AccountSID                     string         `json:"account_sid"`
	FriendlyName                   string         `json:"friendly_name"`
	CodeLength                     int            `json:"code_length"`
	LookupEnabled                  bool           `json:"lookup_enabled"`
	Psd2Enabled                    bool           `json:"psd2_enabled"`
	SkipSMSToLandlines             bool           `json:"skip_sms_to_landlines"`
	DTMFInputRequired              bool           `json:"dtmf_input_required"`
	TtsName                        *string        `json:"tts_name"`
	DoNotShareWarningEnabled       bool           `json:"do_not_share_warning_enabled"`
	CustomCodeEnabled              bool           `json:"custom_code_enabled"`
	DefaultTemplateSID             *string        `json:"default_template_sid"`
	MailerSID                      *string        `json:"mailer_sid"`
	Push                           VerifyPush     `json:"push"`
	Totp                           VerifyTotp     `json:"totp"`
	Whatsapp                       VerifyWhatsapp `json:"whatsapp"`
	VerifyEventSubscriptionEnabled bool           `json:"verify_event_subscription_enabled"`
	DateCreated                    ISOTime        `json:"date_created"`
	DateUpdated                    ISOTime        `json:"date_updated"`
	URL                            string         `json:"url"`
}

// VerifyPush is a service's push factor configuration.
type VerifyPush struct {
	APNCredentialSID *string `json:"apn_credential_sid"`
	FCMCredentialSID *string `json:"fcm_credential_sid"`
	IncludeDate      bool    `json:"include_date"`
}

// VerifyTotp is a service's TOTP factor configuration. Issuer defaults to the
// friendly name at creation and does not follow a rename (env-009).
type VerifyTotp struct {
	CodeLength int    `json:"code_length"`
	Issuer     string `json:"issuer"`
	Skew       int    `json:"skew"`
	TimeStep   int    `json:"time_step"`
}

// VerifyWhatsapp is a service's WhatsApp sender configuration.
type VerifyWhatsapp struct {
	From          *string `json:"from"`
	MsgServiceSID *string `json:"msg_service_sid"`
}
