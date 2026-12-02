package genre

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", name)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return body
}

// smallLimits matches the fixtures, which carry 50-odd entries rather than the
// 300-odd a real page does. MinItems is still high enough that the deliberately
// truncated fixture is rejected.
func smallLimits() ParseLimits {
	return ParseLimits{MinItems: 20, MaxItems: 600, MinBlocks: 3}
}

func TestParseListPageJapanese(t *testing.T) {
	res, err := ParseListPage("home", LocaleJA, readFixture(t, "genre_list_home_ja.html"), smallLimits())
	if err != nil {
		t.Fatalf("ParseListPage: %v", err)
	}
	if res.Blocks != 6 {
		t.Errorf("blocks = %d, want 6", res.Blocks)
	}
	if len(res.Entries) < 40 {
		t.Fatalf("entries = %d, want at least 40", len(res.Entries))
	}

	byCode := map[string]pageEntry{}
	for _, e := range res.Entries {
		byCode[e.Code] = e
	}

	asmr, ok := byCode["497"]
	if !ok {
		t.Fatalf("code 497 missing: %v", keysOf(byCode))
	}
	// The count lives in span.number and must not survive into the name.
	if asmr.Name != "ASMR" {
		t.Errorf("497 name = %q, want %q (the catalogue count must be stripped)", asmr.Name, "ASMR")
	}
	if asmr.Category != "こだわり/アピール" {
		t.Errorf("497 category = %q", asmr.Category)
	}
	if asmr.Floor != "home" {
		t.Errorf("497 floor = %q", asmr.Floor)
	}

	if got := byCode["001"].Name; got != "学校/学園" {
		t.Errorf("001 name = %q", got)
	}
	if got := byCode["001"].Category; got != "シチュエーション/系統" {
		t.Errorf("001 category = %q", got)
	}

	// A name containing a slash must survive verbatim.
	if got := byCode["056"].Name; got != "癒し" {
		t.Errorf("056 name = %q", got)
	}
	if got := byCode["245"].Name; got != "性転換(TS)" {
		t.Errorf("245 name = %q (parentheses that are part of the name must be kept)", got)
	}
}

// The page lists popular genres a second time in a sidebar whose counts use a
// different span class. Reading it would both duplicate entries and leak
// "(9,556)" into the name, so the parser must ignore it entirely.
func TestParseListPageIgnoresSidebar(t *testing.T) {
	res, err := ParseListPage("home", LocaleJA, readFixture(t, "genre_list_home_ja.html"), smallLimits())
	if err != nil {
		t.Fatalf("ParseListPage: %v", err)
	}
	seen := map[string]int{}
	for _, e := range res.Entries {
		seen[e.Code]++
		if countSuffixRe.MatchString(e.Name) {
			t.Errorf("code %s name %q carries a catalogue count", e.Code, e.Name)
		}
	}
	for code, n := range seen {
		if n > 1 {
			t.Errorf("code %s appears %d times", code, n)
		}
	}
}

func TestParseListPageChinese(t *testing.T) {
	res, err := ParseListPage("home", LocaleZH, readFixture(t, "genre_list_home_zh.html"), smallLimits())
	if err != nil {
		t.Fatalf("ParseListPage: %v", err)
	}
	if res.Blocks != 7 {
		t.Errorf("blocks = %d, want 7 (the Chinese page splits キャラクター/衣装)", res.Blocks)
	}
	byCode := map[string]pageEntry{}
	for _, e := range res.Entries {
		byCode[e.Code] = e
	}
	if got := byCode["497"].Name; got != "ASMR" {
		t.Errorf("497 name = %q", got)
	}
	if got := byCode["001"].Name; got != "学校/学园" {
		t.Errorf("001 name = %q", got)
	}
	// Present only in the Chinese and English lists.
	if _, ok := byCode["027"]; !ok {
		t.Errorf("027 should be listed on the Chinese page")
	}
	if _, ok := byCode["037"]; !ok {
		t.Errorf("037 should be listed on the Chinese page")
	}
	// 304 is Japanese-only, so it must be absent here.
	if _, ok := byCode["304"]; ok {
		t.Errorf("304 is not listed on the Chinese page")
	}
}

func TestParseListPageEnglish(t *testing.T) {
	res, err := ParseListPage("home", LocaleEN, readFixture(t, "genre_list_home_en.html"), smallLimits())
	if err != nil {
		t.Fatalf("ParseListPage: %v", err)
	}
	byCode := map[string]pageEntry{}
	for _, e := range res.Entries {
		byCode[e.Code] = e
	}
	if got := byCode["001"].Name; got != "School / Academy" {
		t.Errorf("001 name = %q", got)
	}
	if got := byCode["001"].Category; got != "Situations/Tastes" {
		t.Errorf("001 category = %q", got)
	}
}

func TestParseListPageManiaxHasExtraBlock(t *testing.T) {
	res, err := ParseListPage("maniax", LocaleJA, readFixture(t, "genre_list_maniax_ja.html"), smallLimits())
	if err != nil {
		t.Fatalf("ParseListPage: %v", err)
	}
	if res.Blocks != 7 {
		t.Errorf("blocks = %d, want 7", res.Blocks)
	}
	found := false
	for _, e := range res.Entries {
		if e.Category == "R-18G/マニア" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("the R-18G block was not parsed")
	}
}

// 491 is listed only in a page's "popular genres" sidebar, which is how the live
// site presents it. The parser keeps it separate from the category lists because
// its evidence is weaker.
func TestParseListPageSidebarIsSeparate(t *testing.T) {
	home, err := ParseListPage("home", LocaleJA, readFixture(t, "genre_list_home_ja.html"), smallLimits())
	if err != nil {
		t.Fatalf("home: %v", err)
	}
	soft, err := ParseListPage("soft", LocaleJA, readFixture(t, "genre_list_soft_ja.html"), smallLimits())
	if err != nil {
		t.Fatalf("soft: %v", err)
	}

	if containsCode(home.Entries, "491") {
		t.Errorf("491 must not be in a category list")
	}
	if containsCode(soft.Entries, "491") {
		t.Errorf("491 is sidebar-only, so it must not be in the category list")
	}
	if !containsCode(soft.Sidebar, "491") {
		t.Fatalf("491 should have been picked up from the sidebar")
	}
	// The sidebar's own count span is a bare <span>, so it must not leak.
	for _, e := range soft.Sidebar {
		if e.Code == "491" && e.Name != "女性向け" {
			t.Errorf("sidebar name = %q, want %q", e.Name, "女性向け")
		}
	}
	// The category list is unaffected by the sidebar's presence.
	if len(soft.Entries) != len(home.Entries) {
		t.Errorf("soft entries = %d, home entries = %d", len(soft.Entries), len(home.Entries))
	}
}

// ── structural guards ───────────────────────────────────────────────────────

func TestParseListPageRejectsRedesign(t *testing.T) {
	cases := []struct {
		fixture string
		locale  Locale
		reason  string
	}{
		{"genre_list_no_wrapper.html", LocaleJA, "genre list container not found"},
		{"genre_list_empty_block.html", LocaleJA, "no entries"},
		{"genre_list_markup_leak.html", LocaleJA, "carries a catalogue count"},
		{"genre_list_short_code.html", LocaleJA, "unexpected link"},
		{"genre_list_floor_mismatch.html", LocaleJA, "another floor"},
		{"genre_list_dup_category.html", LocaleJA, "two categories"},
		{"genre_list_too_small.html", LocaleJA, "implausible number"},
	}

	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			_, err := ParseListPage("home", tc.locale, readFixture(t, tc.fixture), smallLimits())
			if err == nil {
				t.Fatalf("expected the page to be rejected")
			}
			var perr *ParseError
			if !asParseError(err, &perr) {
				t.Fatalf("error is not a *ParseError: %T %v", err, err)
			}
			if !strings.Contains(perr.Error(), tc.reason) {
				t.Errorf("error %q does not mention %q", perr.Error(), tc.reason)
			}
		})
	}
}

// A page served in the wrong language would be stored as wrong-language names.
func TestParseListPageRejectsLanguageMismatch(t *testing.T) {
	body := readFixture(t, "genre_list_lang_mismatch.html") // <html lang="ja-JP">
	_, err := ParseListPage("home", LocaleZH, body, smallLimits())
	if err == nil {
		t.Fatalf("a ja page parsed as zh must be rejected")
	}
	if !strings.Contains(err.Error(), "page language mismatch") {
		t.Errorf("error = %v", err)
	}

	// The same bytes are fine as ja.
	if _, err := ParseListPage("home", LocaleJA, body, smallLimits()); err != nil {
		t.Fatalf("ja parse of a ja page: %v", err)
	}
}

func TestParseListPageRejectsTruncatedPage(t *testing.T) {
	// A page that rendered half its content looks structurally perfect; only the
	// item count betrays it. The production floor must catch that rather than
	// silently storing a shrunken catalogue.
	_, err := ParseListPage("home", LocaleJA, readFixture(t, "genre_list_too_small.html"), ParseLimits{})
	if err == nil {
		t.Fatalf("expected the default item floor to reject a truncated page")
	}
	if !strings.Contains(err.Error(), "implausible number") {
		t.Errorf("error = %v", err)
	}
}

func TestParseListPageUnparsableHTML(t *testing.T) {
	if _, err := ParseListPage("home", LocaleJA, []byte("not html at all"), smallLimits()); err == nil {
		t.Fatalf("expected an error")
	}
}

// ── helpers ─────────────────────────────────────────────────────────────────

func keysOf(m map[string]pageEntry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func containsCode(entries []pageEntry, code string) bool {
	for _, e := range entries {
		if e.Code == code {
			return true
		}
	}
	return false
}

func asParseError(err error, target **ParseError) bool {
	pe, ok := err.(*ParseError)
	if ok {
		*target = pe
	}
	return ok
}
