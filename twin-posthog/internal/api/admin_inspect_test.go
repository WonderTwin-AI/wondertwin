package api_test

import (
	"testing"
)

// TestAdminInspect holds event, person, alias and group introspection through
// /admin (D12, ph-ee-015). The emulator reads an accepted event back at once;
// the vendor makes it readable after about 27 to 45 seconds (ph-br-011), a
// divergence recorded at closure. Merging ids on identify and alias is
// INFERENCE: only the vendor's person bulk delete was probed (ph-ee-009).
func TestAdminInspect(t *testing.T) {
	t.Run("an event always lists properties, empty when none were sent", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/capture", map[string]any{
			"api_key": "phc_k", "event": "ping", "distinct_id": "u1",
		}).AssertStatus(200)
		events := tc.Get("/admin/events?distinct_id=u1").JSONMap()["events"].([]any)
		if len(events) != 1 {
			t.Fatalf("got %d events, want 1", len(events))
		}
		evt := events[0].(map[string]any)
		props, ok := evt["properties"].(map[string]any)
		if !ok || len(props) != 0 {
			t.Errorf("properties = %v, want an empty object, present", evt["properties"])
		}
	})

	t.Run("a person lists every id that resolves to it", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/batch", map[string]any{"api_key": "phc_k", "batch": []map[string]any{
			{"event": "$identify", "distinct_id": "u2", "properties": map[string]any{"$set": map[string]any{"plan": "pro"}}},
			{"event": "$create_alias", "distinct_id": "u2", "properties": map[string]any{"alias": "u2-old"}},
		}}).AssertStatus(200)

		for _, id := range []string{"u2", "u2-old"} {
			persons := tc.Get("/admin/persons?distinct_id=" + id).JSONMap()["persons"].([]any)
			if len(persons) != 1 {
				t.Fatalf("lookup by %s: %d persons, want 1", id, len(persons))
			}
			p := persons[0].(map[string]any)
			ids, _ := p["distinct_ids"].([]any)
			if len(ids) != 2 || ids[0] != "u2" || ids[1] != "u2-old" {
				t.Errorf("distinct_ids = %v, want [u2 u2-old]", p["distinct_ids"])
			}
			if p["properties"].(map[string]any)["plan"] != "pro" {
				t.Errorf("properties = %v, want plan=pro", p["properties"])
			}
		}
	})

	t.Run("identify with an anonymous id joins the two persons", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/batch", map[string]any{"api_key": "phc_k", "batch": []map[string]any{
			{"event": "$identify", "distinct_id": "anon-1", "properties": map[string]any{"$set": map[string]any{"seen": true}}},
			{"event": "$identify", "distinct_id": "user-1", "properties": map[string]any{
				"$anon_distinct_id": "anon-1", "$set": map[string]any{"email": "a@example.com"},
			}},
		}}).AssertStatus(200)
		persons := tc.Get("/admin/persons").JSONMap()["persons"].([]any)
		if len(persons) != 1 {
			t.Fatalf("got %d persons, want the two joined into 1", len(persons))
		}
		p := persons[0].(map[string]any)
		props := p["properties"].(map[string]any)
		if props["email"] != "a@example.com" || props["seen"] != true {
			t.Errorf("properties = %v, want both persons' properties", props)
		}
		if ids := p["distinct_ids"].([]any); len(ids) != 2 {
			t.Errorf("distinct_ids = %v, want user-1 and anon-1", ids)
		}
	})

	t.Run("an alias for an id with no person does not create one", func(t *testing.T) {
		_, tc := setupPostHog(t)
		tc.Post("/capture", map[string]any{
			"api_key": "phc_k", "event": "$create_alias", "distinct_id": "ghost", "properties": map[string]any{"alias": "ghost-2"},
		}).AssertStatus(200)
		if n := len(tc.Get("/admin/persons").JSONMap()["persons"].([]any)); n != 0 {
			t.Errorf("got %d persons, want 0", n)
		}
		if n := len(tc.Get("/admin/aliases").JSONMap()["aliases"].([]any)); n != 1 {
			t.Errorf("got %d aliases, want the alias still recorded", n)
		}
	})

	t.Run("groups filter by type and key and merge their properties", func(t *testing.T) {
		_, tc := setupPostHog(t)
		group := func(typ, key string, set map[string]any) map[string]any {
			return map[string]any{"event": "$groupidentify", "distinct_id": "u3", "properties": map[string]any{
				"$group_type": typ, "$group_key": key, "$group_set": set,
			}}
		}
		tc.Post("/batch", map[string]any{"api_key": "phc_k", "batch": []map[string]any{
			group("org", "acme", map[string]any{"name": "Acme"}),
			group("org", "acme", map[string]any{"seats": 5}),
			group("org", "globex", map[string]any{"name": "Globex"}),
			group("team", "acme", map[string]any{"name": "Platform"}),
		}}).AssertStatus(200)

		all := tc.Get("/admin/groups").JSONMap()
		if all["total"].(float64) != 3 {
			t.Fatalf("total = %v, want 3", all["total"])
		}
		one := tc.Get("/admin/groups?type=org&key=acme").JSONMap()["groups"].([]any)
		if len(one) != 1 {
			t.Fatalf("type+key filter returned %d groups, want 1", len(one))
		}
		props := one[0].(map[string]any)["properties"].(map[string]any)
		if props["name"] != "Acme" || props["seats"] != float64(5) {
			t.Errorf("properties = %v, want name and seats merged", props)
		}
	})

	t.Run("a list with no match is an empty array, not null", func(t *testing.T) {
		_, tc := setupPostHog(t)
		for path, key := range map[string]string{
			"/admin/events?event=none":        "events",
			"/admin/persons?distinct_id=none": "persons",
			"/admin/groups?type=none":         "groups",
			"/admin/aliases":                  "aliases",
			"/admin/events":                   "events",
		} {
			got, ok := tc.Get(path).JSONMap()[key].([]any)
			if !ok || len(got) != 0 {
				t.Errorf("GET %s: %s = %v, want an empty array", path, key, got)
			}
		}
	})
}
