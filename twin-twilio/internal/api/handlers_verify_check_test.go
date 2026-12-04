package api_test

import (
	"testing"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

// codeFor reads the seeded Verify code the emulator-only inspect route returns.
func codeFor(t *testing.T, tc *testutil.TwinClient, to string) string {
	t.Helper()
	rows := tc.Get("/admin/verifications?to=" + "%2B" + to[1:]).JSONMap()["verifications"].([]any)
	if len(rows) == 0 {
		t.Fatalf("no verification for %s", to)
	}
	return rows[len(rows)-1].(map[string]any)["code"].(string)
}

func wrongCode(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

func checkOn(t *testing.T, tc *testutil.TwinClient, svc string, form map[string]string) (int, map[string]any) {
	t.Helper()
	return twilioPostForm(t, tc, "/v2/Services/"+svc+"/VerificationCheck", form)
}

func TestVerificationCheckWrongCodeStaysPending(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)

	status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": wrongCode(codeFor(t, tc, verifyPhone))})
	if status != 200 || m["status"] != "pending" || m["valid"] != false || m["sid"] != started["sid"] {
		t.Fatalf("wrong check: %d %v", status, m)
	}
	for _, key := range []string{"lookup", "send_code_attempts", "url", "sna"} {
		if _, ok := m[key]; ok {
			t.Errorf("a check answer must not carry %q", key)
		}
	}
	for _, key := range []string{"sid", "service_sid", "account_sid", "to", "channel", "status", "valid", "amount", "payee", "date_created", "date_updated"} {
		if _, ok := m[key]; !ok {
			t.Errorf("a check answer lacks %q", key)
		}
	}
	// A missing Code on a live verification is a wrong check, not an error.
	if status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone}); status != 200 || m["status"] != "pending" {
		t.Errorf("missing Code: %d %v", status, m)
	}
}

func TestVerificationCheckNotFoundBeforeValidation(t *testing.T) {
	_, tc := setupTwilio(t)
	svc := createService(t, tc, map[string]string{"FriendlyName": "none"})["sid"].(string)
	path := "/v2/Services/" + svc + "/VerificationCheck"
	for _, form := range []map[string]string{{"To": verifyPhone, "Code": "123456"}, {"To": verifyPhone}} {
		status, m := checkOn(t, tc, svc, form)
		if status != 404 || m["code"] != float64(20404) || m["message"] != "The requested resource "+path+" was not found" {
			t.Errorf("%v: %d %v", form, status, m)
		}
	}
	if status, m := checkOn(t, tc, svc, map[string]string{"Code": "123456"}); status != 400 || m["code"] != float64(20001) {
		t.Errorf("missing To: %d %v", status, m)
	}
}

func TestVerificationCheckCap(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	bad := wrongCode(codeFor(t, tc, verifyPhone))
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)

	for i := 1; i <= 5; i++ {
		if status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": bad}); status != 200 || m["status"] != "pending" {
			t.Fatalf("wrong check %d: %d %v", i, status, m)
		}
	}
	status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": bad})
	if status != 429 || m["code"] != float64(60202) || m["message"] != "Max check attempts reached" {
		t.Fatalf("sixth check: %d %v", status, m)
	}
	if got := twilioGet(tc, path).JSONMap(); got["status"] != "max_attempts_reached" {
		t.Errorf("verification reads %v", got["status"])
	}
	// The right code no longer helps once the cap is reached.
	if status, _ := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": codeFor(t, tc, verifyPhone)}); status != 429 {
		t.Errorf("correct code after the cap answered %d", status)
	}
}

func TestVerificationCancel(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)

	status, m := twilioPostForm(t, tc, path, map[string]string{"Status": "canceled"})
	if status != 200 || m["status"] != "canceled" || m["valid"] != false {
		t.Fatalf("cancel: %d %v", status, m)
	}
	if got := twilioGet(tc, path).JSONMap(); got["status"] != "canceled" {
		t.Errorf("fetch after cancel: %v", got["status"])
	}
	// Canceled once, canceled again: still 200.
	if status, _ := twilioPostForm(t, tc, path, map[string]string{"Status": "canceled"}); status != 200 {
		t.Errorf("second cancel answered %d", status)
	}
	// A check on a canceled verification finds nothing.
	if status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": codeFor(t, tc, verifyPhone)}); status != 404 {
		t.Errorf("check after cancel: %d %v", status, m)
	}
}

func TestVerificationCancelAfterMaxAttempts(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	bad := wrongCode(codeFor(t, tc, verifyPhone))
	for i := 0; i < 6; i++ {
		checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": bad})
	}
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)

	status, m := twilioPostForm(t, tc, path, map[string]string{"Status": "canceled"})
	if status != 200 || m["status"] != "canceled" {
		t.Fatalf("cancel after the cap: %d %v", status, m)
	}
	if got := twilioGet(tc, path).JSONMap(); got["status"] != "canceled" {
		t.Errorf("fetch: %v", got["status"])
	}
	// The cap still answers, and the status stays canceled (capture h08).
	if status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": bad}); status != 429 || m["code"] != float64(60202) {
		t.Errorf("check after cancel: %d %v", status, m)
	}
	if got := twilioGet(tc, path).JSONMap(); got["status"] != "canceled" {
		t.Errorf("status changed to %v", got["status"])
	}
}

func TestVerificationCancelValidation(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	path := "/v2/Services/" + svc + "/Verifications/"

	for _, sid := range []string{started["sid"].(string), "VE00000000000000000000000000000000"} {
		status, m := twilioPostForm(t, tc, path+sid, map[string]string{"Status": "bogus"})
		if status != 400 || m["code"] != float64(20001) || m["message"] != "form field Status must be one of [canceled, approved]" {
			t.Errorf("bad Status on %s: %d %v", sid, status, m)
		}
	}
	missing := path + "VE00000000000000000000000000000000"
	if status, m := twilioPostForm(t, tc, missing, map[string]string{"Status": "canceled"}); status != 404 || m["code"] != float64(20404) {
		t.Errorf("cancel of a missing verification: %d %v", status, m)
	}
}

func TestVerificationApprovedByCheck(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)

	status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": codeFor(t, tc, verifyPhone)})
	if status != 200 || m["status"] != "approved" || m["valid"] != true || m["sid"] != started["sid"] {
		t.Fatalf("correct check: %d %v", status, m)
	}
	// Approval removes the verification: fetch, a repeat check and a cancel all answer 404.
	twilioGet(tc, path).AssertStatus(404)
	if status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": "123456"}); status != 404 || m["code"] != float64(20404) {
		t.Errorf("repeat check: %d %v", status, m)
	}
	if status, m := twilioPostForm(t, tc, path, map[string]string{"Status": "canceled"}); status != 404 || m["code"] != float64(20404) {
		t.Errorf("cancel after approval: %d %v", status, m)
	}
	// With the verification gone the number can be verified again.
	startOn(t, tc, svc, verifyPhone)
}

func TestVerificationApprovedByUpdate(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)

	status, m := twilioPostForm(t, tc, path, map[string]string{"Status": "approved"})
	if status != 200 || m["status"] != "approved" || m["valid"] != true {
		t.Fatalf("approve: %d %v", status, m)
	}
	twilioGet(tc, path).AssertStatus(404)
}

// An aged verification no longer exists on check or on update, the same as on
// fetch, and update only reaches a verification of its own service (life-002).
func TestVerificationCheckAgedAndOwnership(t *testing.T) {
	_, tc := setupTwilio(t)
	svc, started := startVerification(t, tc, verifyPhone)
	path := "/v2/Services/" + svc + "/Verifications/" + started["sid"].(string)
	code := codeFor(t, tc, verifyPhone)

	// Another service's path never reaches this verification.
	otherSvc, _ := startVerification(t, tc, "+15005550001")
	other := "/v2/Services/" + otherSvc + "/Verifications/" + started["sid"].(string)
	if status, m := twilioPostForm(t, tc, other, map[string]string{"Status": "canceled"}); status != 404 {
		t.Errorf("update through another service: %d %v", status, m)
	}

	// 600 seconds is the TTL: at exactly the boundary the verification is gone.
	testutil.NewAdminClient(tc).AdvanceTime("10m").AssertStatus(200)
	twilioGet(tc, path).AssertStatus(404)
	if status, m := checkOn(t, tc, svc, map[string]string{"To": verifyPhone, "Code": code}); status != 404 || m["code"] != float64(20404) {
		t.Errorf("check on an aged verification: %d %v", status, m)
	}
	if status, m := twilioPostForm(t, tc, path, map[string]string{"Status": "canceled"}); status != 404 {
		t.Errorf("update of an aged verification: %d %v", status, m)
	}
}
