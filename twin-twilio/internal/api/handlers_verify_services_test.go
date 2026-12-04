package api_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/wondertwin-ai/wondertwin/twinkit/testutil"
)

var isoZ = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)

func createService(t *testing.T, tc *testutil.TwinClient, form map[string]string) map[string]any {
	t.Helper()
	status, m := twilioPostForm(t, tc, "/v2/Services", form)
	if status != 201 {
		t.Fatalf("create service: %d %v", status, m)
	}
	return m
}

func TestVerifyServiceCreateShape(t *testing.T) {
	_, tc := setupTwilio(t)
	svc := createService(t, tc, map[string]string{"FriendlyName": "shape"})

	for _, key := range []string{
		"account_sid", "code_length", "custom_code_enabled", "date_created", "date_updated", "default_template_sid",
		"do_not_share_warning_enabled", "dtmf_input_required", "friendly_name", "links", "lookup_enabled", "mailer_sid",
		"psd2_enabled", "push", "sid", "skip_sms_to_landlines", "totp", "tts_name", "url",
		"verify_event_subscription_enabled", "whatsapp",
	} {
		if _, ok := svc[key]; !ok {
			t.Errorf("service lacks %q", key)
		}
	}
	if _, ok := svc["passkeys"]; ok {
		t.Error("passkeys is never returned")
	}
	if !regexp.MustCompile(`^VA[0-9a-f]{32}$`).MatchString(svc["sid"].(string)) {
		t.Errorf("sid %v", svc["sid"])
	}
	if !isoZ.MatchString(svc["date_created"].(string)) || !isoZ.MatchString(svc["date_updated"].(string)) {
		t.Errorf("dates %v %v", svc["date_created"], svc["date_updated"])
	}
	if svc["code_length"] != float64(6) || svc["dtmf_input_required"] != true || svc["lookup_enabled"] != false {
		t.Errorf("defaults %v", svc)
	}
	if svc["mailer_sid"] != nil || svc["tts_name"] != nil || svc["default_template_sid"] != nil {
		t.Errorf("null fields %v %v %v", svc["mailer_sid"], svc["tts_name"], svc["default_template_sid"])
	}
	totp := svc["totp"].(map[string]any)
	if totp["issuer"] != "shape" || totp["code_length"] != float64(6) || totp["skew"] != float64(1) || totp["time_step"] != float64(30) {
		t.Errorf("totp %v", totp)
	}
	url := svc["url"].(string)
	if !strings.HasPrefix(url, "http://") || !strings.HasSuffix(url, "/v2/Services/"+svc["sid"].(string)) {
		t.Errorf("url %q is not absolute on the origin reached", url)
	}
	links := svc["links"].(map[string]any)
	if links["verifications"] != url+"/Verifications" || links["verification_checks"] != url+"/VerificationCheck" || len(links) != 7 {
		t.Errorf("links %v", links)
	}
}

func TestVerifyServiceCreateMissingFriendlyName(t *testing.T) {
	_, tc := setupTwilio(t)
	status, m := twilioPostForm(t, tc, "/v2/Services", map[string]string{})
	if status != 400 || m["code"] != float64(20001) || m["message"] != "Missing required parameter FriendlyName in the post body" {
		t.Errorf("got %d %v", status, m)
	}
}

func TestVerifyServiceUpdateAndRename(t *testing.T) {
	_, tc := setupTwilio(t)
	svc := createService(t, tc, map[string]string{"FriendlyName": "first"})
	path := "/v2/Services/" + svc["sid"].(string)

	status, m := twilioPostForm(t, tc, path, map[string]string{"FriendlyName": "renamed", "CodeLength": "4", "LookupEnabled": "true"})
	if status != 200 || m["friendly_name"] != "renamed" || m["code_length"] != float64(4) || m["lookup_enabled"] != true {
		t.Fatalf("update: %d %v", status, m)
	}
	if m["totp"].(map[string]any)["issuer"] != "first" {
		t.Errorf("totp.issuer follows a rename: %v", m["totp"])
	}
	got := twilioGet(tc, path)
	got.AssertStatus(200)
	if got.JSONMap()["code_length"] != float64(4) {
		t.Errorf("update did not stick: %v", got.JSONMap())
	}
}

func TestVerifyServiceUpdateCodeLengthRange(t *testing.T) {
	_, tc := setupTwilio(t)
	svc := createService(t, tc, map[string]string{"FriendlyName": "range"})
	path := "/v2/Services/" + svc["sid"].(string)
	for _, bad := range []string{"99", "3", "11", "abc"} {
		status, m := twilioPostForm(t, tc, path, map[string]string{"CodeLength": bad})
		if status != 400 || m["code"] != float64(60200) || m["message"] != "Invalid parameter: CodeLength" {
			t.Errorf("CodeLength %s: %d %v", bad, status, m)
		}
	}
	for _, ok := range []string{"4", "10"} {
		if status, m := twilioPostForm(t, tc, path, map[string]string{"CodeLength": ok}); status != 200 {
			t.Errorf("CodeLength %s: %d %v", ok, status, m)
		}
	}
}

func TestVerifyServiceDeleteThenMissing(t *testing.T) {
	_, tc := setupTwilio(t)
	svc := createService(t, tc, map[string]string{"FriendlyName": "gone"})
	path := "/v2/Services/" + svc["sid"].(string)

	del := tc.DoWithHeaders("DELETE", path, nil, map[string]string{"Authorization": basicAuthHeader})
	del.AssertStatus(204)

	for _, resp := range []*testutil.Response{
		twilioGet(tc, path),
		tc.DoWithHeaders("DELETE", path, nil, map[string]string{"Authorization": basicAuthHeader}),
	} {
		resp.AssertStatus(404)
		m := resp.JSONMap()
		if m["code"] != float64(20404) || m["message"] != "The requested resource "+path+" was not found" {
			t.Errorf("missing service answered %v", m)
		}
	}
	if status, m := twilioPostForm(t, tc, path, map[string]string{"FriendlyName": "x"}); status != 404 || m["code"] != float64(20404) {
		t.Errorf("update of a deleted service: %d %v", status, m)
	}
}

func TestVerifyServiceListMetaEnvelope(t *testing.T) {
	_, tc := setupTwilio(t)
	for _, n := range []string{"a", "b", "c"} {
		createService(t, tc, map[string]string{"FriendlyName": n})
	}
	page1 := twilioGet(tc, "/v2/Services?PageSize=2")
	page1.AssertStatus(200)
	m := page1.JSONMap()
	services := m["services"].([]any)
	meta := m["meta"].(map[string]any)
	if len(services) != 2 || meta["key"] != "services" || meta["page"] != float64(0) || meta["page_size"] != float64(2) || meta["previous_page_url"] != nil {
		t.Fatalf("page 1: %v", m)
	}
	next, _ := meta["next_page_url"].(string)
	if !strings.HasPrefix(next, "http://") || !strings.Contains(next, "/v2/Services?PageSize=2&Page=1&PageToken=PT") {
		t.Fatalf("next_page_url %q", next)
	}
	if first := services[0].(map[string]any)["sid"].(string); first > services[1].(map[string]any)["sid"].(string) {
		t.Errorf("services are not in SID order")
	}
	page2 := twilioGet(tc, strings.TrimPrefix(next, tc.BaseURL))
	page2.AssertStatus(200)
	m2 := page2.JSONMap()
	if len(m2["services"].([]any)) != 1 || m2["meta"].(map[string]any)["next_page_url"] != nil {
		t.Errorf("page 2: %v", m2)
	}
	def := twilioGet(tc, "/v2/Services").JSONMap()["meta"].(map[string]any)
	if def["page_size"] != float64(50) {
		t.Errorf("default page size %v", def["page_size"])
	}
}
