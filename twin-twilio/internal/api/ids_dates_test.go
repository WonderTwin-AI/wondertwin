package api_test

import (
	"regexp"
	"testing"
	"time"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

var (
	sidRe      = func(prefix string) *regexp.Regexp { return regexp.MustCompile("^" + prefix + "[0-9a-f]{32}$") }
	rfc2822Re  = regexp.MustCompile(`^[A-Z][a-z]{2}, \d{2} [A-Z][a-z]{2} \d{4} \d{2}:\d{2}:\d{2} \+0000$`)
	isoZRe     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)
	accountSID = sidRe("AC")
)

// createAll creates one of each resource the emulator issues SIDs for.
func createAll(t *testing.T, tc *testutil.TwinClient) (msg, svc, ver, mg map[string]any) {
	t.Helper()
	var code int
	code, msg = twilioPostForm(t, tc, msgPath("/Messages.json"), map[string]string{"To": "+15005550006", "From": "+15005550001", "Body": "hello"})
	if code != 201 {
		t.Fatalf("message create: %d %v", code, msg)
	}
	code, svc = twilioPostForm(t, tc, "/v2/Services", map[string]string{"FriendlyName": "svc"})
	if code != 201 {
		t.Fatalf("verify service create: %d %v", code, svc)
	}
	code, ver = twilioPostForm(t, tc, "/v2/Services/"+svc["sid"].(string)+"/Verifications", map[string]string{"To": "+15005550006", "Channel": "sms"})
	if code != 201 {
		t.Fatalf("verification create: %d %v", code, ver)
	}
	code, mg = twilioPostForm(t, tc, "/v1/Services", map[string]string{"FriendlyName": "mg"})
	if code != 201 {
		t.Fatalf("messaging service create: %d %v", code, mg)
	}
	return
}

func TestSIDShape(t *testing.T) {
	_, tc := setupTwilio(t)
	msg, svc, ver, mg := createAll(t, tc)

	for name, c := range map[string]struct {
		got    any
		prefix string
	}{
		"message":           {msg["sid"], "SM"},
		"verify service":    {svc["sid"], "VA"},
		"verification":      {ver["sid"], "VE"},
		"messaging service": {mg["sid"], "MG"},
	} {
		s, _ := c.got.(string)
		if len(s) != 34 || !sidRe(c.prefix).MatchString(s) {
			t.Errorf("%s sid %q is not %s plus 32 hex characters", name, s, c.prefix)
		}
	}
	for name, got := range map[string]any{
		"verify service":    svc["account_sid"],
		"verification":      ver["account_sid"],
		"messaging service": mg["account_sid"],
	} {
		if s, _ := got.(string); !accountSID.MatchString(s) {
			t.Errorf("%s account_sid %q is not AC plus 32 hex characters", name, s)
		}
	}
	if ver["service_sid"] != svc["sid"] {
		t.Errorf("verification service_sid %v != %v", ver["service_sid"], svc["sid"])
	}

	// The same seed and the same requests give the same SIDs.
	_, tc2 := setupTwilio(t)
	msg2, _, _, _ := createAll(t, tc2)
	if msg["sid"] != msg2["sid"] {
		t.Errorf("seeded runs differ: %v vs %v", msg["sid"], msg2["sid"])
	}
}

func TestDateFormats(t *testing.T) {
	_, tc := setupTwilio(t)
	msg, svc, ver, mg := createAll(t, tc)

	// The 2010 API sends RFC 2822 with a numeric zone.
	for _, k := range []string{"date_created", "date_updated", "date_sent"} {
		s, _ := msg[k].(string)
		if !rfc2822Re.MatchString(s) {
			t.Errorf("message %s %q is not RFC 2822 with +0000", k, s)
		} else if _, err := time.Parse(time.RFC1123Z, s); err != nil {
			t.Errorf("message %s %q does not parse: %v", k, s, err)
		}
	}
	// Messaging v1 and Verify v2 send ISO 8601 UTC with a Z suffix.
	for name, obj := range map[string]map[string]any{"verify service": svc, "verification": ver, "messaging service": mg} {
		for _, k := range []string{"date_created", "date_updated"} {
			if s, _ := obj[k].(string); !isoZRe.MatchString(s) {
				t.Errorf("%s %s %q is not ISO 8601 with Z", name, k, s)
			}
		}
	}
	// An update moves date_updated in the product's own format.
	code, upd := twilioPostForm(t, tc, "/v2/Services/"+svc["sid"].(string), map[string]string{"FriendlyName": "renamed"})
	if code != 200 {
		t.Fatalf("update: %d %v", code, upd)
	}
	if s, _ := upd["date_updated"].(string); !isoZRe.MatchString(s) {
		t.Errorf("updated date_updated %q is not ISO 8601 with Z", s)
	}
}
