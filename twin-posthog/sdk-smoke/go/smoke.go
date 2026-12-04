//go:build ignore

// Command smoke runs the PostHog app emulator's capture flows through the
// official posthog-go SDK (v1.44.1, pinned by posthog-go.mod) against a running
// binary. It is test-only and sits outside the repository's Go module: run.sh
// copies it next to posthog-go.mod and posthog-go.sum and runs it. The ignore build tag
// keeps go mod tidy from adding the SDK to the repository module.
//
//	POSTHOG_EMULATOR_URL=http://localhost:4114 go run smoke.go
//
// Prints one JSON line per case ({"sdk","case","pass","detail"}) with the same
// case names as the other harnesses, so run.sh can put every SDK in one table. Each case runs on a freshly reset emulator and
// reads what the SDK sent back through /admin.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/posthog/posthog-go"
)

const sdk = "posthog-go v1.44.1"

var base = strings.TrimRight(os.Getenv("POSTHOG_EMULATOR_URL"), "/")

func admin(method, path string, out any) error {
	req, err := http.NewRequest(method, base+path, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, body)
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

// newClient builds a client that flushes at once and, on a failed send, fails
// the case instead of retrying silently.
func newClient(errs *[]error, tweak func(*posthog.Config)) posthog.Client {
	cfg := posthog.Config{
		Endpoint:  base,
		BatchSize: 1,
		Callback:  failureRecorder{errs},
	}
	if tweak != nil {
		tweak(&cfg)
	}
	c, err := posthog.NewWithConfig("phc_sdksmoke000000000000000000000000000000", cfg)
	if err != nil {
		panic(err)
	}
	return c
}

type failureRecorder struct{ errs *[]error }

func (f failureRecorder) Success(posthog.APIMessage) {}
func (f failureRecorder) Failure(m posthog.APIMessage, err error) {
	*f.errs = append(*f.errs, err)
}

type eventsResp struct {
	Events []struct {
		Event      string         `json:"event"`
		DistinctID string         `json:"distinct_id"`
		Properties map[string]any `json:"properties"`
	} `json:"events"`
}

func main() {
	var results []map[string]any
	checkWith := func(name string, tweak func(*posthog.Config), fn func(c posthog.Client) error) {
		var errs []error
		err := admin("POST", "/admin/reset", nil)
		if err == nil {
			c := newClient(&errs, tweak)
			err = fn(c)
			_ = c.Close()
			if err == nil && len(errs) > 0 {
				err = errs[0]
			}
		}
		r := map[string]any{"sdk": sdk, "case": name, "pass": err == nil, "detail": ""}
		if err != nil {
			r["detail"] = err.Error()
		}
		results = append(results, r)
	}
	check := func(name string, fn func(c posthog.Client) error) { checkWith(name, nil, fn) }
	v1 := func(cfg *posthog.Config) { cfg.CaptureMode = posthog.CaptureModeAnalyticsV1 }
	v1Gzip := func(cfg *posthog.Config) {
		v1(cfg)
		cfg.Compression = posthog.CompressionGzip
	}

	check("capture one event", func(c posthog.Client) error {
		if err := c.Enqueue(posthog.Capture{DistinctId: "u1", Event: "page_view"}); err != nil {
			return err
		}
		_ = c.Close()
		var got eventsResp
		if err := admin("GET", "/admin/events?event=page_view", &got); err != nil {
			return err
		}
		if len(got.Events) != 1 || got.Events[0].DistinctID != "u1" {
			return fmt.Errorf("want one page_view for u1, got %+v", got.Events)
		}
		return nil
	})

	check("capture with properties", func(c posthog.Client) error {
		props := posthog.NewProperties().Set("plan", "pro").Set("seats", 3)
		if err := c.Enqueue(posthog.Capture{DistinctId: "u2", Event: "upgraded", Properties: props}); err != nil {
			return err
		}
		_ = c.Close()
		var got eventsResp
		if err := admin("GET", "/admin/events?event=upgraded", &got); err != nil {
			return err
		}
		if len(got.Events) != 1 || got.Events[0].Properties["plan"] != "pro" {
			return fmt.Errorf("want plan=pro on the stored event, got %+v", got.Events)
		}
		return nil
	})

	check("capture several events", func(c posthog.Client) error {
		for _, e := range []string{"a", "b", "c"} {
			if err := c.Enqueue(posthog.Capture{DistinctId: "u3", Event: "evt_" + e}); err != nil {
				return err
			}
		}
		_ = c.Close()
		var got eventsResp
		if err := admin("GET", "/admin/events?distinct_id=u3", &got); err != nil {
			return err
		}
		if len(got.Events) != 3 {
			return fmt.Errorf("want 3 events for u3, got %d", len(got.Events))
		}
		return nil
	})

	check("identify stores person properties", func(c posthog.Client) error {
		props := posthog.NewProperties().Set("email", "u4@example.com")
		if err := c.Enqueue(posthog.Identify{DistinctId: "u4", Properties: props}); err != nil {
			return err
		}
		_ = c.Close()
		var got struct {
			Persons []struct {
				DistinctID string         `json:"distinct_id"`
				Properties map[string]any `json:"properties"`
			} `json:"persons"`
		}
		if err := admin("GET", "/admin/persons?distinct_id=u4", &got); err != nil {
			return err
		}
		if len(got.Persons) != 1 || got.Persons[0].Properties["email"] != "u4@example.com" {
			return fmt.Errorf("want person u4 with email, got %+v", got.Persons)
		}
		return nil
	})

	check("alias links two ids", func(c posthog.Client) error {
		if err := c.Enqueue(posthog.Alias{DistinctId: "u5", Alias: "u5-alias"}); err != nil {
			return err
		}
		_ = c.Close()
		var got struct {
			Aliases []struct {
				Alias      string `json:"alias"`
				DistinctID string `json:"distinct_id"`
			} `json:"aliases"`
		}
		if err := admin("GET", "/admin/aliases", &got); err != nil {
			return err
		}
		if len(got.Aliases) != 1 || got.Aliases[0].Alias != "u5-alias" {
			return fmt.Errorf("want alias u5-alias, got %+v", got.Aliases)
		}
		return nil
	})

	check("inspect person ids and groups", func(c posthog.Client) error {
		if err := c.Enqueue(posthog.Identify{DistinctId: "u8", Properties: posthog.NewProperties().Set("plan", "pro")}); err != nil {
			return err
		}
		// The alias joins an existing person, so the identify must land first:
		// close this client to flush it, then send the rest on a second one.
		_ = c.Close()
		var errs []error
		c2 := newClient(&errs, nil)
		if err := c2.Enqueue(posthog.Alias{DistinctId: "u8", Alias: "u8-old"}); err != nil {
			return err
		}
		if err := c2.Enqueue(posthog.GroupIdentify{Type: "org", Key: "acme", Properties: posthog.NewProperties().Set("name", "Acme")}); err != nil {
			return err
		}
		_ = c2.Close()
		if len(errs) > 0 {
			return errs[0]
		}
		var persons struct {
			Persons []struct {
				DistinctIDs []string `json:"distinct_ids"`
			} `json:"persons"`
		}
		if err := admin("GET", "/admin/persons?distinct_id=u8-old", &persons); err != nil {
			return err
		}
		if len(persons.Persons) != 1 || len(persons.Persons[0].DistinctIDs) != 2 {
			return fmt.Errorf("want one person holding u8 and u8-old, got %+v", persons.Persons)
		}
		var groups struct {
			Groups []struct {
				Properties map[string]any `json:"properties"`
			} `json:"groups"`
		}
		if err := admin("GET", "/admin/groups?type=org&key=acme", &groups); err != nil {
			return err
		}
		if len(groups.Groups) != 1 || groups.Groups[0].Properties["name"] != "Acme" {
			return fmt.Errorf("want group org/acme named Acme, got %+v", groups.Groups)
		}
		return nil
	})

	// Capture v1 is opt-in (POST /i/v1/analytics/events, Bearer auth, four
	// PostHog-* headers). The same event must read back as on the legacy route.
	for _, mode := range []struct {
		name  string
		tweak func(*posthog.Config)
	}{{"capture v1", v1}, {"capture v1 with gzip", v1Gzip}} {
		checkWith(mode.name, mode.tweak, func(c posthog.Client) error {
			props := posthog.NewProperties().Set("plan", "pro")
			if err := c.Enqueue(posthog.Capture{DistinctId: "u6", Event: "v1_view", Properties: props}); err != nil {
				return err
			}
			_ = c.Close()
			var got eventsResp
			if err := admin("GET", "/admin/events?event=v1_view", &got); err != nil {
				return err
			}
			if len(got.Events) != 1 || got.Events[0].DistinctID != "u6" || got.Events[0].Properties["plan"] != "pro" {
				return fmt.Errorf("want one v1_view for u6 with plan=pro, got %+v", got.Events)
			}
			return nil
		})
	}

	// Remote flag evaluation: POST /flags/?v=2. Flags are created through the
	// Management API, as a test would seed them, and evaluated by the SDK.
	check("remote flag evaluation", func(c posthog.Client) error {
		for _, body := range []string{
			`{"key":"smoke-on","filters":{"groups":[{"properties":[],"rollout_percentage":100}]}}`,
			`{"key":"smoke-off","filters":{"groups":[{"properties":[],"rollout_percentage":0}]}}`,
			`{"key":"smoke-split","filters":{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"only","rollout_percentage":100}]}}}`,
		} {
			resp, err := http.Post(base+"/api/projects/1/feature_flags/", "application/json", strings.NewReader(body))
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusCreated {
				return fmt.Errorf("seed %s: status %d", body, resp.StatusCode)
			}
		}
		for key, want := range map[string]any{"smoke-on": true, "smoke-off": false, "smoke-split": "only"} {
			got, err := c.GetFeatureFlag(posthog.FeatureFlagPayload{Key: key, DistinctId: "u7"})
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("%s = %v, want %v", key, got, want)
			}
		}
		return nil
	})

	// An inactive flag is left out of the /flags answer (ph-br-023); the SDK
	// reads it as off, never as on.
	check("remote evaluation of an inactive flag", func(c posthog.Client) error {
		body := `{"key":"smoke-inactive","active":false,"filters":{"groups":[{"properties":[],"rollout_percentage":100}]}}`
		resp, err := http.Post(base+"/api/projects/1/feature_flags/", "application/json", strings.NewReader(body))
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			return fmt.Errorf("seed smoke-inactive: status %d", resp.StatusCode)
		}
		got, err := c.GetFeatureFlag(posthog.FeatureFlagPayload{Key: "smoke-inactive", DistinctId: "u8"})
		if errors.Is(err, posthog.ErrFlagNotFound) {
			return nil // the flag is absent from the answer: not found, so off
		}
		if err != nil {
			return err
		}
		if got == true {
			return fmt.Errorf("inactive flag evaluated true")
		}
		return nil
	})

	// The emulator's own seed call: one POST /admin/seed sets up flags and
	// early access features without the Management routes.
	check("seed through /admin/seed", func(c posthog.Client) error {
		body := `{"feature_flags":[{"key":"seeded-split","enabled":true,"filters":{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"only","rollout_percentage":100}]}}}],"early_access_features":[{"name":"Seeded","stage":"beta","flag_key":"seeded-split"}]}`
		resp, err := http.Post(base+"/admin/seed", "application/json", strings.NewReader(body))
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("seed: status %d", resp.StatusCode)
		}
		got, err := c.GetFeatureFlag(posthog.FeatureFlagPayload{Key: "seeded-split", DistinctId: "u9"})
		if err != nil {
			return err
		}
		if got != "only" {
			return fmt.Errorf("seeded-split = %v, want only", got)
		}
		var listed struct {
			Features []struct {
				Name string `json:"name"`
			} `json:"earlyAccessFeatures"`
		}
		if err := admin("GET", "/api/early_access_features/?token=phc_smoke", &listed); err != nil {
			return err
		}
		if len(listed.Features) != 1 || listed.Features[0].Name != "Seeded" {
			return fmt.Errorf("want the seeded early access feature, got %+v", listed.Features)
		}
		return nil
	})

	// Local flag evaluation: the SDK polls GET /flags/definitions with a secret
	// key and decides on its own. OnlyEvaluateLocally never falls back to
	// POST /flags, so a pass means the definitions alone were enough. Flags are
	// seeded before the client starts, which loads the definitions once.
	localEval := func(c posthog.Client) error {
		for key, want := range map[string]any{"smoke-on": true, "smoke-off": false, "smoke-split": "only"} {
			var got any
			var err error
			for i := 0; i < 50; i++ {
				got, err = c.GetFeatureFlag(posthog.FeatureFlagPayload{Key: key, DistinctId: "u7", OnlyEvaluateLocally: true})
				if err == nil && got != nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("%s = %v, want %v", key, got, want)
			}
		}
		return nil
	}
	{
		var errs []error
		err := admin("POST", "/admin/reset", nil)
		if err == nil {
			for _, body := range []string{
				`{"key":"smoke-on","filters":{"groups":[{"properties":[],"rollout_percentage":100}]}}`,
				`{"key":"smoke-off","filters":{"groups":[{"properties":[],"rollout_percentage":0}]}}`,
				`{"key":"smoke-split","filters":{"groups":[{"properties":[],"rollout_percentage":100}],"multivariate":{"variants":[{"key":"only","rollout_percentage":100}]}}}`,
			} {
				resp, perr := http.Post(base+"/api/projects/1/feature_flags/", "application/json", strings.NewReader(body))
				if perr != nil {
					err = perr
					break
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusCreated {
					err = fmt.Errorf("seed %s: status %d", body, resp.StatusCode)
					break
				}
			}
		}
		if err == nil {
			c := newClient(&errs, func(cfg *posthog.Config) { cfg.SecretKey = "phs_smoke" })
			err = localEval(c)
			_ = c.Close()
			if err == nil && len(errs) > 0 {
				err = errs[0]
			}
		}
		r := map[string]any{"sdk": sdk, "case": "local flag evaluation", "pass": err == nil, "detail": ""}
		if err != nil {
			r["detail"] = err.Error()
		}
		results = append(results, r)
	}

	enc := json.NewEncoder(os.Stdout)
	failed := false
	for _, r := range results {
		_ = enc.Encode(r)
		if r["pass"] == false {
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}
