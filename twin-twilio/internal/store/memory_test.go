package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLoadStateKeepsCreationOrder(t *testing.T) {
	const a = "0000000000000000000000000000000a"
	const f = "0000000000000000000000000000000f"
	snap := `{
		"messages": {
			"SM` + a + `": {"sid": "SM` + a + `", "date_created": "Sun, 15 Nov 2026 17:00:02 +0000"},
			"SM` + f + `": {"sid": "SM` + f + `", "date_created": "Sun, 15 Nov 2026 17:00:01 +0000"}
		},
		"verifications": {
			"VE` + a + `": {"sid": "VE` + a + `", "date_created": "2026-11-15T17:00:02Z"},
			"VE` + f + `": {"sid": "VE` + f + `", "date_created": "2026-11-15T17:00:01Z"}
		},
		"verify_services": {
			"VA` + a + `": {"sid": "VA` + a + `", "date_created": "2026-11-15T17:00:02Z"},
			"VA` + f + `": {"sid": "VA` + f + `", "date_created": "2026-11-15T17:00:01Z"}
		}
	}`
	s := New()
	if err := s.LoadState([]byte(snap)); err != nil {
		t.Fatal(err)
	}
	msgs := s.Messages.List()
	if len(msgs) != 2 || msgs[0].SID != "SM"+f || msgs[1].SID != "SM"+a {
		t.Fatalf("messages not in creation order: %+v", msgs)
	}
	vers := s.Verifications.List()
	if len(vers) != 2 || vers[0].SID != "VE"+f || vers[1].SID != "VE"+a {
		t.Fatalf("verifications not in creation order: %+v", vers)
	}
	svcs := s.VerifyServices.List()
	if len(svcs) != 2 || svcs[0].SID != "VA"+f || svcs[1].SID != "VA"+a {
		t.Fatalf("verify services not in creation order: %+v", svcs)
	}
}

func TestSnapshotRoundTripKeepsSameSecondOrder(t *testing.T) {
	const late = "f0000000000000000000000000000000"
	const early = "00000000000000000000000000000000"
	sec := time.Date(2026, 11, 15, 17, 0, 0, 0, time.UTC)
	src := New()
	for _, hex := range []string{late, early} {
		src.Messages.Set("SM"+hex, Message{SID: "SM" + hex, DateCreated: RFC2822(sec)})
		src.Verifications.Set("VE"+hex, Verification{SID: "VE" + hex, CreatedAt: ISO(sec)})
		src.VerifyServices.Set("VA"+hex, VerifyService{SID: "VA" + hex, DateCreated: ISO(sec)})
	}
	data, err := json.Marshal(src.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	dst := New()
	if err := dst.LoadState(data); err != nil {
		t.Fatal(err)
	}
	for name, ids := range map[string][]string{
		"messages":        dst.Messages.ListIDs(),
		"verifications":   dst.Verifications.ListIDs(),
		"verify services": dst.VerifyServices.ListIDs(),
	} {
		if len(ids) != 2 || ids[0][2:] != late || ids[1][2:] != early {
			t.Errorf("%s restored as %v, want creation order", name, ids)
		}
	}
}
