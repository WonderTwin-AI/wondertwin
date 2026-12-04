package api_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

const verifyPhone = "+15005550006"

// startVerification creates a service and a verification on it and returns the
// service sid and the verification body.
func startVerification(t *testing.T, tc *testutil.TwinClient, to string) (string, map[string]any) {
	t.Helper()
	svc := createService(t, tc, map[string]string{"FriendlyName": "verify"})["sid"].(string)
	return svc, startOn(t, tc, svc, to)
}

func startOn(t *testing.T, tc *testutil.TwinClient, svc, to string) map[string]any {
	t.Helper()
	status, m := twilioPostForm(t, tc, "/v2/Services/"+svc+"/Verifications", map[string]string{"To": to, "Channel": "sms"})
	if status != 201 {
		t.Fatalf("start verification: %d %v", status, m)
	}
	return m
}

func TestCreateVerificationShape(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, v := startVerification(t, tc, verifyPhone)

	want := map[string]any{"status": "pending", "valid": false, "to": verifyPhone, "channel": "sms", "service_sid": svc, "amount": nil, "payee": nil}
	for k, w := range want {
		if v[k] != w {
			t.Errorf("%s = %v, want %v", k, v[k], w)
		}
	}
	if !regexp.MustCompile(`^VE[0-9a-f]{32}$`).MatchString(v["sid"].(string)) {
		t.Errorf("sid %v", v["sid"])
	}
	if lookup := v["lookup"].(map[string]any); len(lookup) != 1 || lookup["carrier"] != nil {
		t.Errorf("lookup %v", lookup)
	}
	attempts := v["send_code_attempts"].([]any)
	if len(attempts) != 1 {
		t.Fatalf("send_code_attempts %v", attempts)
	}
	a := attempts[0].(map[string]any)
	if !regexp.MustCompile(`^VL[0-9a-f]{32}$`).MatchString(a["attempt_sid"].(string)) || a["channel"] != "sms" ||
		!regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`).MatchString(a["time"].(string)) {
		t.Errorf("attempt %v", a)
	}
	if !isoZ.MatchString(v["date_created"].(string)) || !isoZ.MatchString(v["date_updated"].(string)) {
		t.Errorf("dates %v %v", v["date_created"], v["date_updated"])
	}
	for _, absent := range []string{"sna", "code", "date_expires"} {
		if _, ok := v[absent]; ok {
			t.Errorf("%s must not be returned", absent)
		}
	}
	if url, _ := v["url"].(string); !strings.HasPrefix(url, "http://") || !strings.HasSuffix(url, "/Verifications/"+v["sid"].(string)) {
		t.Errorf("url %v", v["url"])
	}
}

func TestCreateVerificationUsesServiceCodeLength(t *testing.T) {
	_, tc := setupTwilio(t)
	svc := createService(t, tc, map[string]string{"FriendlyName": "short", "CodeLength": "4"})["sid"].(string)
	startOn(t, tc, svc, verifyPhone)
	rows := tc.Get("/admin/verifications?to=%2B15005550006").JSONMap()["verifications"].([]any)
	if code := rows[0].(map[string]any)["code"].(string); len(code) != 4 {
		t.Errorf("code %q is not 4 digits", code)
	}
}

func TestCreateVerificationValidation(t *testing.T) {
	_, tc := setupTwilio(t)
	cases := []struct {
		name   string
		form   map[string]string
		status int
		code   float64
		msg    string
	}{
		{"no To", map[string]string{"Channel": "sms"}, 400, 20001, "Missing required parameter To in the post body"},
		{"no Channel", map[string]string{"To": verifyPhone}, 400, 20001, "Missing required parameter Channel in the post body"},
		{"bad Channel", map[string]string{"To": verifyPhone, "Channel": "pigeon"}, 400, 60200, "Invalid parameter: Channel"},
		{"bad To", map[string]string{"To": "abc", "Channel": "sms"}, 400, 60200, "Invalid parameter `To`: abc"},
	}
	for _, c := range cases {
		status, m := twilioPostForm(t, tc, "/v2/Services/VA_test_service/Verifications", c.form)
		if status != c.status || m["code"] != c.code || m["message"] != c.msg {
			t.Errorf("%s: %d %v", c.name, status, m)
		}
	}
}

func TestFetchVerification(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)

	got := twilioGet(tc, path)
	got.AssertStatus(200)
	m := got.JSONMap()
	if m["sid"] != started["sid"] || m["status"] != "pending" || m["url"] != started["url"] {
		t.Errorf("fetch %v", m)
	}

	missing := "/v2/Services/" + svc + "/Verifications/VE00000000000000000000000000000000"
	resp := twilioGet(tc, missing)
	resp.AssertStatus(404)
	if b := resp.JSONMap(); b["code"] != float64(20404) || b["message"] != "The requested resource "+missing+" was not found" {
		t.Errorf("missing verification answered %v", b)
	}
	// A verification belongs to its service.
	other := createService(t, tc, map[string]string{"FriendlyName": "other"})["sid"].(string)
	twilioGet(tc, "/v2/Services/"+other+"/Verifications/"+started["sid"].(string)).AssertStatus(404)
}

func TestVerificationSendCap(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, _ := startVerification(t, tc, verifyPhone)

	status, m := twilioPostForm(t, tc, "/v2/Services/"+svc+"/Verifications", map[string]string{"To": verifyPhone, "Channel": "sms"})
	if status != 429 || m["code"] != float64(60203) || m["message"] != "Max send attempts reached" {
		t.Errorf("second send: %d %v", status, m)
	}
	// Another number on the same service, and the same number on another service, are separate caps.
	startOn(t, tc, svc, "+15005550007")
	other := createService(t, tc, map[string]string{"FriendlyName": "other"})["sid"].(string)
	startOn(t, tc, other, verifyPhone)
}

func TestVerificationExpiry(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)
	admin := testutil.NewAdminClient(tc)

	admin.AdvanceTime("9m").AssertStatus(200)
	twilioGet(tc, path).AssertStatus(200)

	admin.AdvanceTime("2m").AssertStatus(200)
	resp := twilioGet(tc, path)
	resp.AssertStatus(404)
	if resp.JSONMap()["code"] != float64(20404) {
		t.Errorf("expired verification answered %s", resp.Body)
	}
	// The aged verification no longer holds the number: a new send succeeds.
	startOn(t, tc, svc, verifyPhone)
}

// An approved verification frees the number for a new send; a canceled one, by
// update or by admin expire, still holds it (thr-002, observed in i01).
func TestVerificationSendCapByStatus(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, _ := startVerification(t, tc, verifyPhone)
	code := tc.Get("/admin/verifications?to=%2B15005550006").JSONMap()["verifications"].([]any)[0].(map[string]any)["code"].(string)
	status, m := twilioPostForm(t, tc, "/v2/Services/"+svc+"/VerificationCheck", map[string]string{"To": verifyPhone, "Code": code})
	if status != 200 || m["status"] != "approved" {
		t.Fatalf("check: %d %v", status, m)
	}
	startOn(t, tc, svc, verifyPhone)

	canceled := startOn(t, tc, svc, "+15005550007")
	status, m = twilioPostForm(t, tc, "/v2/Services/"+svc+"/Verifications/"+canceled["sid"].(string), map[string]string{"Status": "canceled"})
	if status != 200 || m["status"] != "canceled" {
		t.Fatalf("cancel: %d %v", status, m)
	}
	if status, m := twilioPostForm(t, tc, "/v2/Services/"+svc+"/Verifications", map[string]string{"To": "+15005550007", "Channel": "sms"}); status != 429 || m["code"] != float64(60203) {
		t.Errorf("send after cancel: %d %v", status, m)
	}

	expired := startOn(t, tc, svc, "+15005550008")
	tc.Post("/admin/verifications/"+expired["sid"].(string)+"/expire", nil).AssertStatus(200)
	if status, m := twilioPostForm(t, tc, "/v2/Services/"+svc+"/Verifications", map[string]string{"To": "+15005550008", "Channel": "sms"}); status != 429 || m["code"] != float64(60203) {
		t.Errorf("send after admin expire: %d %v", status, m)
	}
}
