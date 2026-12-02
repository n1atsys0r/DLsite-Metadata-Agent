package genre

import (
	"strings"
	"testing"
	"time"
)

// sampleTable builds a small but valid table: three codes, all three locales,
// spread across groups so the filters have something to bite on.
func sampleTable() *Table {
	t := NewTable()
	t.GeneratedAt = "2026-11-28T00:00:00Z"
	t.CheckedAt = "2026-11-28T00:00:00Z"
	t.LastFullSyncAt = "2026-11-28T00:00:00Z"
	t.Items = []Entry{
		{
			Code:       "001",
			Names:      Names{LocaleJA: "学校/学園", LocaleZH: "学校/学园", LocaleEN: "School / Academy"},
			Categories: Categories{LocaleJA: "シチュエーション/系統", LocaleZH: "剧情/系统", LocaleEN: "Situations/Tastes"},
			Groups:     []Group{GroupAllAges, GroupAdult, GroupOtome, GroupBL},
			Floors: Floors{
				LocaleJA: {"home", "maniax", "girls", "bl"},
				LocaleZH: {"home", "maniax", "girls", "bl"},
				LocaleEN: {"home", "maniax", "girls", "bl"},
			},
			FirstSeen: "2026-11-01T00:00:00Z",
		},
		{
			Code:       "304",
			Names:      Names{LocaleJA: "おやじ"},
			Categories: Categories{LocaleJA: "キャラクター/衣装"},
			Groups:     []Group{GroupAllAges, GroupAdult},
			Floors: Floors{
				LocaleJA: {"home", "maniax"},
			},
			FirstSeen: "2026-11-01T00:00:00Z",
		},
		{
			Code:       "491",
			Names:      Names{LocaleJA: "女性向け", LocaleZH: "女性向", LocaleEN: "Girls' Side"},
			Categories: Categories{LocaleJA: "キャラクター/衣装", LocaleZH: "角色", LocaleEN: "Characters"},
			Groups:     []Group{GroupAllAges},
			Floors: Floors{
				LocaleJA: {"soft"},
				LocaleZH: {"soft"},
				LocaleEN: {"soft"},
			},
			FirstSeen: "2026-11-01T00:00:00Z",
		},
	}
	t.Normalize()
	t.Seal()
	return t
}

func TestTableValidate(t *testing.T) {
	if err := sampleTable().Validate(); err != nil {
		t.Fatalf("sample table should be valid: %v", err)
	}
}

func TestTableValidateRejects(t *testing.T) {
	cases := map[string]func(*Table){
		"no items":       func(t *Table) { t.Items = nil },
		"bad code":       func(t *Table) { t.Items[0].Code = "ab1" },
		"unsorted":       func(t *Table) { t.Items[0], t.Items[1] = t.Items[1], t.Items[0] },
		"markup in name": func(t *Table) { t.Items[0].Names[LocaleJA] = "<b>x</b>" },
		"count in name":  func(t *Table) { t.Items[0].Names[LocaleJA] = "ASMR (9,556)" },
		"name without floor": func(t *Table) {
			t.Items[0].Floors[LocaleEN] = nil
		},
		"floor without name": func(t *Table) {
			t.Items[0].Names[LocaleEN] = ""
		},
		"unknown floor": func(t *Table) {
			t.Items[0].Floors[LocaleJA] = []string{"nonsense"}
		},
		"groups out of sync": func(t *Table) {
			t.Items[0].Groups = []Group{GroupAllAges}
		},
	}

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			tbl := sampleTable()
			mutate(tbl)
			if err := tbl.Validate(); err == nil {
				t.Fatalf("expected validation to fail")
			}
		})
	}
}

func TestTableValidateRejectsUnknownSchema(t *testing.T) {
	tbl := sampleTable()
	tbl.SchemaVersion = 99
	if err := tbl.Validate(); err == nil {
		t.Fatalf("expected an unknown schema version to be rejected")
	}
}

func TestDigestIsStable(t *testing.T) {
	a := sampleTable()
	b := sampleTable()
	if a.Digest != b.Digest {
		t.Errorf("identical tables produced different digests:\n%s\n%s", a.Digest, b.Digest)
	}
	if !strings.HasPrefix(a.Digest, "sha256:") {
		t.Errorf("digest = %q", a.Digest)
	}
}

// Bookkeeping timestamps are not identity: re-checking an unchanged table must not
// look like a change.
func TestDigestIgnoresTimestamps(t *testing.T) {
	a := sampleTable()
	b := sampleTable()
	b.CheckedAt = "2027-01-01T00:00:00Z"
	b.GeneratedAt = "2027-01-01T00:00:00Z"
	b.Items[0].FirstSeen = "2020-01-01T00:00:00Z"
	if a.ComputeDigest() != b.ComputeDigest() {
		t.Errorf("timestamps changed the digest")
	}
}

// Entry order in the slice must not matter: Normalize sorts, and the digest is
// computed from the sorted form.
func TestDigestIgnoresItemOrder(t *testing.T) {
	a := sampleTable()
	b := sampleTable()
	b.Items[0], b.Items[2] = b.Items[2], b.Items[0]
	if a.ComputeDigest() != b.ComputeDigest() {
		t.Errorf("item order changed the digest")
	}
}

func TestDigestChangesOnRename(t *testing.T) {
	a := sampleTable()
	b := sampleTable()
	b.Items[0].Names[LocaleZH] = "学校"
	if a.ComputeDigest() == b.ComputeDigest() {
		t.Errorf("a rename must change the digest")
	}
}

func TestDeriveGroups(t *testing.T) {
	cases := []struct {
		floors Floors
		want   []Group
	}{
		{Floors{LocaleJA: {"home"}}, []Group{GroupAllAges}},
		{Floors{LocaleJA: {"maniax"}}, []Group{GroupAdult}},
		{Floors{LocaleJA: {"girls-pro"}}, []Group{GroupOtome}},
		{Floors{LocaleJA: {"bl-drama"}}, []Group{GroupBL}},
		{Floors{LocaleJA: {"home", "maniax", "girls", "bl"}},
			[]Group{GroupAllAges, GroupAdult, GroupOtome, GroupBL}},
		{Floors{}, []Group{}},
	}
	for _, tc := range cases {
		got := DeriveGroups(tc.floors)
		if !sameGroups(got, tc.want) {
			t.Errorf("DeriveGroups(%v) = %v, want %v", tc.floors, got, tc.want)
		}
	}
}

func TestEntryNameFallsBackToJapanese(t *testing.T) {
	e, ok := sampleTable().ByCode("304")
	if !ok {
		t.Fatalf("304 missing")
	}
	if got := e.Name(LocaleZH); got != "おやじ" {
		t.Errorf("Name(zh) = %q, want the Japanese fallback", got)
	}
	if got := e.Name(LocaleJA); got != "おやじ" {
		t.Errorf("Name(ja) = %q", got)
	}
}

func TestSelect(t *testing.T) {
	tbl := sampleTable()

	if got := len(tbl.Select(Filter{})); got != 3 {
		t.Errorf("unfiltered = %d, want 3", got)
	}
	if got := len(tbl.Select(Filter{Codes: []string{"001"}})); got != 1 {
		t.Errorf("by code = %d, want 1", got)
	}
	if got := len(tbl.Select(Filter{Codes: []string{"999"}})); got != 0 {
		t.Errorf("unknown code = %d, want 0", got)
	}
	// 304 is only listed by the all-ages and adult tabs.
	if got := len(tbl.Select(Filter{Groups: []Group{GroupOtome}})); got != 1 {
		t.Errorf("otome = %d, want 1", got)
	}
	// 491 is only on /soft, which 001 is not.
	if got := len(tbl.Select(Filter{Floors: []string{"soft"}})); got != 1 {
		t.Errorf("soft floor = %d, want 1", got)
	}
	// Several groups mean "any of".
	if got := len(tbl.Select(Filter{Groups: []Group{GroupBL, GroupAllAges}})); got != 3 {
		t.Errorf("bl|all_ages = %d, want 3", got)
	}
}

func TestSelectRetired(t *testing.T) {
	tbl := sampleTable()
	tbl.Items[1].Retired = true
	tbl.Items[1].RetiredAt = "2026-12-01T00:00:00Z"
	tbl.Seal()

	if got := len(tbl.Select(Filter{})); got != 2 {
		t.Errorf("live entries = %d, want 2", got)
	}
	if got := len(tbl.Select(Filter{IncludeRetired: true})); got != 3 {
		t.Errorf("with retired = %d, want 3", got)
	}
	if got := tbl.LiveCount(); got != 2 {
		t.Errorf("LiveCount = %d, want 2", got)
	}
	// Asking for a retired code by name still works, so a consumer holding an old
	// reference can see what became of it.
	if got := len(tbl.Select(Filter{Codes: []string{"304"}, IncludeRetired: true})); got != 1 {
		t.Errorf("explicit retired lookup = %d, want 1", got)
	}
}

func TestByCodeUsesNumericOrder(t *testing.T) {
	tbl := NewTable()
	for _, code := range []string{"640", "001", "027", "100"} {
		tbl.Items = append(tbl.Items, Entry{
			Code:       code,
			Names:      Names{LocaleJA: "x"},
			Categories: Categories{LocaleJA: "c"},
			Floors:     Floors{LocaleJA: {"home"}},
		})
	}
	tbl.Normalize()
	got := make([]string, len(tbl.Items))
	for i, e := range tbl.Items {
		got[i] = e.Code
	}
	want := []string{"001", "027", "100", "640"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	for _, code := range want {
		if _, ok := tbl.ByCode(code); !ok {
			t.Errorf("ByCode(%q) not found", code)
		}
	}
}

func TestStaleAndFullSync(t *testing.T) {
	tbl := sampleTable()
	now, _ := time.Parse(time.RFC3339, "2026-11-28T00:00:00Z")

	if tbl.Stale(now, time.Hour) {
		t.Errorf("a table checked now must not be stale")
	}
	if !tbl.Stale(now.Add(2*time.Hour), time.Hour) {
		t.Errorf("a two-hour-old table must be stale at a one-hour ttl")
	}
	if tbl.Stale(now.Add(100*time.Hour), 0) {
		t.Errorf("a zero ttl means never stale")
	}

	if tbl.FullSyncDue(now.Add(time.Hour), 24*time.Hour) {
		t.Errorf("a full sync an hour ago is not due")
	}
	if !tbl.FullSyncDue(now.Add(48*time.Hour), 24*time.Hour) {
		t.Errorf("a full sync two days ago is due at a one-day interval")
	}
	if (*Table)(nil).Stale(now, time.Hour) != true {
		t.Errorf("a nil table is always stale")
	}
}

func TestCloneIsDeep(t *testing.T) {
	a := sampleTable()
	b := a.Clone()
	b.Items[0].Names[LocaleJA] = "changed"
	b.Items[0].Floors[LocaleJA][0] = "changed"

	if a.Items[0].Names[LocaleJA] == "changed" {
		t.Errorf("Names were shared between the clone and the original")
	}
	if a.Items[0].Floors[LocaleJA][0] == "changed" {
		t.Errorf("Floors were shared between the clone and the original")
	}
}
