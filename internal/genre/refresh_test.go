package genre

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rosystain/dlma-api/internal/httpx"
)

// fakeSite serves the genre list fixtures and counts requests per URL, so tests
// can assert on *which* languages were fetched, not just on the result.
type fakeSite struct {
	mu       sync.Mutex
	hits     map[string]int
	bodies   map[string][]byte
	statuses map[string]int
	server   *httptest.Server
}

func newFakeSite(t *testing.T) *fakeSite {
	t.Helper()
	f := &fakeSite{
		hits:     map[string]int{},
		bodies:   map[string][]byte{},
		statuses: map[string]int{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Key on floor + locale, which is exactly the unit a refresh decides on.
		key := r.URL.Path
		if loc := r.URL.Query().Get("locale"); loc != "" {
			key += "?locale=" + loc
		}
		f.mu.Lock()
		f.hits[key]++
		body, ok := f.bodies[key]
		status := f.statuses[key]
		f.mu.Unlock()

		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body)
	}))
	t.Cleanup(f.server.Close)
	return f
}

// serve installs a fixture for one floor/locale.
func (f *fakeSite) serve(floor string, loc Locale, fixture string, t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies[keyFor(floor, loc)] = readFixture(t, fixture)
	delete(f.statuses, keyFor(floor, loc))
}

// serveAs installs a fixture under a floor other than the one it was recorded
// from, rewriting the genre hrefs to match. The parser rejects links that point at
// another floor, so a fixture cannot simply be served elsewhere unchanged.
func (f *fakeSite) serveAs(floor string, loc Locale, fixture string, t *testing.T) {
	t.Helper()
	body := string(readFixture(t, fixture))
	body = strings.ReplaceAll(body, "/home/works/genre/", "/"+floor+"/works/genre/")
	body = strings.ReplaceAll(body, "/home/genre/list", "/"+floor+"/genre/list")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies[keyFor(floor, loc)] = []byte(body)
	delete(f.statuses, keyFor(floor, loc))
}

// fail makes one floor/locale answer with an HTTP error.
func (f *fakeSite) fail(floor string, loc Locale, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[keyFor(floor, loc)] = status
}

// serveAll installs the ja pages for every floor a refresh needs, reusing the
// three available fixtures and deriving the rest.
func (f *fakeSite) serveAll(t *testing.T) {
	t.Helper()
	f.serve("home", LocaleJA, "genre_list_home_ja.html", t)
	f.serve("maniax", LocaleJA, "genre_list_maniax_ja.html", t)
	// The otome and BL pages are not needed as fixtures: a missing floor 404s and
	// is reported as a warning, which is itself worth exercising. But the tab
	// floors are required, so they must exist.
	f.serveAs("girls", LocaleJA, "genre_list_home_ja.html", t)
	f.serveAs("bl", LocaleJA, "genre_list_home_ja.html", t)
	f.serve("soft", LocaleJA, "genre_list_soft_ja.html", t)
}

func (f *fakeSite) hitCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.hits {
		n += v
	}
	return n
}

// localeHits counts requests made for one language, across every floor.
func (f *fakeSite) localeHits(loc Locale) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := LocaleQuery[loc]
	n := 0
	for key, v := range f.hits {
		hasQuery := strings.Contains(key, "?locale=")
		switch {
		case want == "" && !hasQuery:
			n += v
		case want != "" && strings.HasSuffix(key, "?locale="+want):
			n += v
		}
	}
	return n
}

func (f *fakeSite) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits = map[string]int{}
}

func keyFor(floor string, loc Locale) string {
	key := "/" + floor + "/genre/list"
	if q := LocaleQuery[loc]; q != "" {
		key += "?locale=" + q
	}
	return key
}

// serveZhEn installs the Chinese and English pages for every required tab floor.
func serveZhEn(t *testing.T, f *fakeSite) {
	t.Helper()
	for _, floor := range []string{"home", "maniax", "girls", "bl"} {
		f.serveAs(floor, LocaleZH, "genre_list_home_zh.html", t)
		f.serveAs(floor, LocaleEN, "genre_list_home_en.html", t)
	}
}

// newTestRefresher wires a Refresher over the fake site and a temp directory.
func newTestRefresher(t *testing.T, f *fakeSite) *Refresher {
	t.Helper()
	client := httpx.NewClient(httpx.Config{
		UserAgent:  "dlma-api-test",
		Timeout:    5 * time.Second,
		MaxRetries: 0,
		Limiter:    httpx.NewLimiter(httpx.LimiterConfig{}),
	})
	fetcher := NewFetcher(client, FetcherOptions{
		BaseURL: f.server.URL,
		Floors:  []string{"home", "maniax", "girls", "bl", "soft"},
		Limits:  smallLimits(),
	})
	store := NewStore(t.TempDir())
	return NewRefresher(RefresherOptions{
		Fetcher: fetcher,
		Store:   store,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// testOptions keeps the plausibility floor at fixture scale.
func testOptions() RefreshOptions {
	return RefreshOptions{
		Locales:  []Locale{LocaleJA, LocaleZH, LocaleEN},
		MinCodes: 5,
		MaxCodes: 500,
	}
}

// ── first run ───────────────────────────────────────────────────────────────

func TestRefreshCreatesTable(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeCreated {
		t.Fatalf("outcome = %s (%s), want created", res.Outcome, res.Reason)
	}
	if res.Table == nil || len(res.Table.Items) == 0 {
		t.Fatalf("no table was built")
	}
	if res.Table.Digest == "" {
		t.Errorf("the table was not sealed")
	}
	// The first run has no baseline, so it fetches every locale.
	if len(res.LocalesFetched) != 3 {
		t.Errorf("locales fetched = %v, want all three", res.LocalesFetched)
	}
	if _, err := os.Stat(r.store.Path(FileName)); err != nil {
		t.Errorf("the table was not written: %v", err)
	}

	// 491 lives only on /soft; it must be present because the sub-floor was
	// crawled.
	if e, ok := res.Table.ByCode("491"); !ok {
		t.Errorf("491 is missing; the sub-floor was not merged")
	} else if e.Groups[0] != GroupAllAges {
		t.Errorf("491 groups = %v", e.Groups)
	}

	// 304 is ja-only: the zh/en pages do not list it, so those locales must be
	// absent rather than carrying a wrong name.
	e, ok := res.Table.ByCode("304")
	if !ok {
		t.Fatalf("304 is missing")
	}
	if _, has := e.Names[LocaleZH]; has {
		t.Errorf("304 must not carry a Chinese name")
	}
	if e.Name(LocaleZH) != "おやじ" {
		t.Errorf("304 fallback name = %q", e.Name(LocaleZH))
	}
}

// ── the central property: an unchanged refresh is cheap ─────────────────────

func TestRefreshUnchangedFetchesOneLocale(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	// zh/en pages exist, so if the refresher fetched them the count would show it.
	serveZhEn(t, site)
	r := newTestRefresher(t, site)

	clock := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return clock }

	first := r.Refresh(context.Background(), testOptions())
	if first.Outcome != OutcomeCreated {
		t.Fatalf("first refresh = %s (%s)", first.Outcome, first.Reason)
	}
	generatedBefore := r.Table().GeneratedAt
	digestBefore := r.Table().Digest
	checkedBefore := r.Table().CheckedAt

	// Move the clock: "we looked again" must be visible even when nothing changed.
	clock = clock.Add(7 * 24 * time.Hour)
	site.reset()
	second := r.Refresh(context.Background(), testOptions())

	if second.Outcome != OutcomeUnchanged {
		t.Fatalf("second refresh = %s (%s), want unchanged", second.Outcome, second.Reason)
	}
	if len(second.LocalesFetched) != 1 || second.LocalesFetched[0] != LocaleJA {
		t.Errorf("locales fetched = %v, want only ja", second.LocalesFetched)
	}
	if got := site.localeHits(LocaleZH) + site.localeHits(LocaleEN); got != 0 {
		t.Errorf("%d zh/en requests were made for an unchanged table", got)
	}
	if second.Table.Digest != digestBefore {
		t.Errorf("the digest changed on an unchanged refresh")
	}
	if second.Table.GeneratedAt != generatedBefore {
		t.Errorf("generated_at changed on an unchanged refresh")
	}
	// checked_at must advance: "we looked and nothing changed" is a different
	// fact from "we never looked".
	if second.Table.CheckedAt == checkedBefore {
		t.Errorf("checked_at did not advance")
	}
}

// ── a change fetches the other languages ────────────────────────────────────

func TestRefreshRenameFetchesOtherLocales(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	serveZhEn(t, site)
	r := newTestRefresher(t, site)

	if res := r.Refresh(context.Background(), testOptions()); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}

	// Rename one genre on the ja home page only.
	site.mu.Lock()
	ja := string(site.bodies[keyFor("home", LocaleJA)])
	ja = strings.Replace(ja, ">ASMR<", ">ASMR改名<", 1)
	site.bodies[keyFor("home", LocaleJA)] = []byte(ja)
	site.mu.Unlock()

	site.reset()
	res := r.Refresh(context.Background(), testOptions())

	if res.Outcome != OutcomeUpdated {
		t.Fatalf("outcome = %s (%s), want updated", res.Outcome, res.Reason)
	}
	if len(res.LocalesFetched) != 3 {
		t.Errorf("locales fetched = %v, want all three after a change", res.LocalesFetched)
	}
	if len(res.Renamed) == 0 {
		t.Errorf("the rename was not reported")
	}
	e, ok := res.Table.ByCode("497")
	if !ok {
		t.Fatalf("497 missing")
	}
	if e.Names[LocaleJA] != "ASMR改名" {
		t.Errorf("497 ja name = %q", e.Names[LocaleJA])
	}
	// The other languages were refreshed from their own pages.
	if e.Names[LocaleZH] != "ASMR" {
		t.Errorf("497 zh name = %q", e.Names[LocaleZH])
	}
}

// A language page that fails must not take the whole refresh down, and must not
// erase what the previous refresh stored for that language.
func TestRefreshLocaleFailureKeepsPreviousValues(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	serveZhEn(t, site)
	r := newTestRefresher(t, site)

	if res := r.Refresh(context.Background(), testOptions()); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	zhBefore, _ := r.Table().ByCode("001")
	if zhBefore.Names[LocaleZH] != "学校/学园" {
		t.Fatalf("seed zh name = %q", zhBefore.Names[LocaleZH])
	}

	// Break the Chinese pages and rename something in Japanese.
	site.mu.Lock()
	for key := range site.bodies {
		if strings.HasSuffix(key, "locale=zh_CN") {
			site.statuses[key] = http.StatusInternalServerError
		}
	}
	ja := string(site.bodies[keyFor("home", LocaleJA)])
	ja = strings.Replace(ja, ">ASMR<", ">ASMR改名<", 1)
	site.bodies[keyFor("home", LocaleJA)] = []byte(ja)
	site.mu.Unlock()

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeUpdated {
		t.Fatalf("outcome = %s (%s), want updated", res.Outcome, res.Reason)
	}
	if len(res.Warnings) == 0 {
		t.Errorf("a failed locale should produce a warning")
	}

	e, ok := res.Table.ByCode("001")
	if !ok {
		t.Fatalf("001 missing")
	}
	if e.Names[LocaleZH] != "学校/学园" {
		t.Errorf("zh name = %q, want the previously stored value", e.Names[LocaleZH])
	}
	if e.Names[LocaleJA] != "学校/学園" {
		t.Errorf("ja name = %q", e.Names[LocaleJA])
	}
}

// ── the guard: a redesign must not reach the live table ─────────────────────

func TestRefreshQuarantinesWholesaleChange(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	if res := r.Refresh(context.Background(), testOptions()); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	liveBefore, err := os.ReadFile(r.store.Path(FileName))
	if err != nil {
		t.Fatalf("read live: %v", err)
	}

	// Rename every genre: exactly the shape of a markup change that shifts the
	// anchor text.
	site.mu.Lock()
	for key := range site.bodies {
		body := string(site.bodies[key])
		// Rewrite every genre label, which is exactly what a markup change that
		// shifts the anchor text would do.
		body = renameAllGenreLabels(body)
		site.bodies[key] = []byte(body)
	}
	site.mu.Unlock()

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeQuarantined {
		t.Fatalf("outcome = %s (%s), want quarantined", res.Outcome, res.Reason)
	}
	if res.Reason == "" {
		t.Errorf("a quarantine must explain itself")
	}
	if res.Candidate == nil {
		t.Errorf("the quarantined table was not returned")
	}

	liveAfter, err := os.ReadFile(r.store.Path(FileName))
	if err != nil {
		t.Fatalf("read live: %v", err)
	}
	if string(liveBefore) != string(liveAfter) {
		t.Errorf("a quarantined refresh must not modify the live table")
	}
	if _, err := os.Stat(r.store.Path(CandidateName)); err != nil {
		t.Errorf("the candidate file was not written: %v", err)
	}
}

// A page that no longer has the container is a redesign, and the failure must
// leave the live table alone.
func TestRefreshRedesignLeavesTableIntact(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	if res := r.Refresh(context.Background(), testOptions()); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	liveBefore, _ := os.ReadFile(r.store.Path(FileName))

	site.mu.Lock()
	site.bodies[keyFor("home", LocaleJA)] = readFixture(t, "genre_list_no_wrapper.html")
	site.mu.Unlock()

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeFailed {
		t.Fatalf("outcome = %s (%s), want failed", res.Outcome, res.Reason)
	}
	liveAfter, _ := os.ReadFile(r.store.Path(FileName))
	if string(liveBefore) != string(liveAfter) {
		t.Errorf("a failed refresh must not modify the live table")
	}
}

// A single required floor going missing is fatal: the tab floors carry the bulk
// of the catalogue and a partial crawl would look like a mass deletion.
func TestRefreshRequiredFloorFailureIsFatal(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)
	if res := r.Refresh(context.Background(), testOptions()); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	liveBefore, _ := os.ReadFile(r.store.Path(FileName))

	site.fail("maniax", LocaleJA, http.StatusInternalServerError)
	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeFailed {
		t.Fatalf("outcome = %s (%s), want failed", res.Outcome, res.Reason)
	}
	liveAfter, _ := os.ReadFile(r.store.Path(FileName))
	if string(liveBefore) != string(liveAfter) {
		t.Errorf("a failed refresh must not modify the live table")
	}
}

// ── retirement ──────────────────────────────────────────────────────────────

// A code that disappears is retired, not deleted: old works still reference it.
func TestRefreshRetiresMissingCode(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	if res := r.Refresh(context.Background(), testOptions()); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	if _, ok := r.Table().ByCode("491"); !ok {
		t.Fatalf("491 should be present after the seed refresh")
	}

	// Drop 491 from the soft page's sidebar. Nothing else lists it, so it should
	// be retired while every other code survives.
	site.mu.Lock()
	soft := string(site.bodies[keyFor("soft", LocaleJA)])
	before := len(soft)
	soft = removeSidebarEntry(soft, "491")
	if len(soft) == before {
		site.mu.Unlock()
		t.Fatalf("the fixture has no sidebar entry for 491 to remove")
	}
	site.bodies[keyFor("soft", LocaleJA)] = []byte(soft)
	site.mu.Unlock()

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeUpdated {
		t.Fatalf("outcome = %s (%s), want updated", res.Outcome, res.Reason)
	}
	if len(res.Removed) != 1 || res.Removed[0] != "491" {
		t.Errorf("removed = %v, want [491]", res.Removed)
	}

	e, ok := res.Table.ByCode("491")
	if !ok {
		t.Fatalf("a retired code must stay in the table")
	}
	if !e.Retired {
		t.Errorf("491 was not retired")
	}
	if e.RetiredAt == "" {
		t.Errorf("491 has no retired_at")
	}
	// It is hidden from the default response.
	if got := len(res.Table.Select(Filter{Codes: []string{"491"}})); got != 0 {
		t.Errorf("a retired code must not appear by default")
	}
	if got := len(res.Table.Select(Filter{Codes: []string{"491"}, IncludeRetired: true})); got != 1 {
		t.Errorf("a retired code must still be reachable explicitly")
	}
}

// Retiring a code in the detection locale must not disturb codes that locale
// never listed (027/037/327 are zh/en-only).
func TestRefreshSingleLocaleDoesNotRetireForeignOnlyCodes(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	serveZhEn(t, site)
	r := newTestRefresher(t, site)

	if res := r.Refresh(context.Background(), testOptions()); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	// 027 exists only in zh/en.
	if _, ok := r.Table().ByCode("027"); !ok {
		t.Fatalf("027 should be present after the seed refresh")
	}

	// Rename a ja genre, forcing a second pass that re-merges ja. The zh/en pages
	// are served again in this pass, so to make the point the ja crawl must be the
	// only one that runs: break the other locales so they are skipped.
	site.mu.Lock()
	for key := range site.bodies {
		if strings.Contains(key, "locale=") {
			site.statuses[key] = http.StatusInternalServerError
		}
	}
	ja := string(site.bodies[keyFor("home", LocaleJA)])
	ja = strings.Replace(ja, ">ASMR<", ">ASMR改名<", 1)
	site.bodies[keyFor("home", LocaleJA)] = []byte(ja)
	site.mu.Unlock()

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeUpdated {
		t.Fatalf("outcome = %s (%s), want updated", res.Outcome, res.Reason)
	}
	e, ok := res.Table.ByCode("027")
	if !ok {
		t.Fatalf("027 disappeared when only ja was refreshed")
	}
	if e.Retired {
		t.Errorf("027 was retired even though ja never listed it")
	}
}

// ── misc ────────────────────────────────────────────────────────────────────

// An unreadable stored table must not be overwritten: the operator decides.
func TestRefreshRefusesToOverwriteUnreadableTable(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	body := `{"schema_version": 99, "items": []}`
	path := r.store.Path(FileName)
	if err := os.MkdirAll(r.store.Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeFailed {
		t.Fatalf("outcome = %s (%s), want failed", res.Outcome, res.Reason)
	}
	after, _ := os.ReadFile(path)
	if string(after) != body {
		t.Errorf("an unreadable table was overwritten")
	}
	if site.hitCount() != 0 {
		t.Errorf("no upstream request should be made when the stored table is unusable")
	}
}

func TestRefreshDryRunWritesNothing(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	opts := testOptions()
	opts.DryRun = true
	res := r.Refresh(context.Background(), opts)
	if res.Outcome != OutcomeSkipped {
		t.Fatalf("outcome = %s (%s), want skipped", res.Outcome, res.Reason)
	}
	if _, err := os.Stat(r.store.Path(FileName)); !os.IsNotExist(err) {
		t.Errorf("a dry run must not write the table")
	}
}

// A second refresher on the same directory must not crawl at the same time.
func TestRefreshSecondProcessIsSkipped(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	lock, err := r.store.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer lock.Release()

	res := r.Refresh(context.Background(), testOptions())
	if res.Outcome != OutcomeSkipped {
		t.Fatalf("outcome = %s (%s), want skipped", res.Outcome, res.Reason)
	}
	if !strings.Contains(res.Reason, "in progress") {
		t.Errorf("reason = %q", res.Reason)
	}
}

// A table smaller than any real catalogue is refused outright, before the
// threshold logic even runs.
func TestRefreshRejectsImplausiblySmallTable(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	opts := testOptions()
	opts.MinCodes = 10000 // unreachable
	res := r.Refresh(context.Background(), opts)
	if res.Outcome != OutcomeFailed {
		t.Fatalf("outcome = %s (%s), want failed", res.Outcome, res.Reason)
	}
	if !strings.Contains(res.Reason, "plausible range") {
		t.Errorf("reason = %q", res.Reason)
	}
}

// The full-resync interval bounds how long a translation-only change can stay
// invisible to a single-locale diff.
func TestRefreshFullSyncFetchesAllLocales(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	serveZhEn(t, site)
	r := newTestRefresher(t, site)

	opts := testOptions()
	opts.FullResyncInterval = time.Nanosecond // always due
	if res := r.Refresh(context.Background(), opts); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}

	site.reset()
	res := r.Refresh(context.Background(), opts)
	if len(res.LocalesFetched) != 3 {
		t.Errorf("a due full sync must fetch every locale, got %v", res.LocalesFetched)
	}
	if res.Outcome == OutcomeUnchanged {
		t.Errorf("a due full sync must not short-circuit as unchanged")
	}
	if got := site.localeHits(LocaleZH); got == 0 {
		t.Errorf("the Chinese pages were not fetched during a full sync")
	}
}

// Concurrent refreshes must not interleave: one wins, the other is skipped or
// serialised, and the file is never half-written.
func TestRefreshConcurrentIsSafe(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	r := newTestRefresher(t, site)

	var wg sync.WaitGroup
	results := make([]*Result, 4)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = r.Refresh(context.Background(), testOptions())
		}(i)
	}
	wg.Wait()

	for i, res := range results {
		switch res.Outcome {
		case OutcomeCreated, OutcomeUnchanged, OutcomeSkipped:
		default:
			t.Errorf("goroutine %d: unexpected outcome %s (%s)", i, res.Outcome, res.Reason)
		}
	}
	if _, err := r.store.Load(); err != nil {
		t.Errorf("the table on disk is unusable after concurrent refreshes: %v", err)
	}
}

// removeSidebarEntry deletes a sidebar <li> for one code.
func removeSidebarEntry(body, code string) string {
	re := regexp.MustCompile(`<li class="list_content_text_item"><a href="[^"]*/genre/` + code + `">[^<]*<span>[^<]*</span></a></li>\s*`)
	return re.ReplaceAllString(body, "")
}

// renameAllGenreLabels rewrites every genre anchor's label, simulating a page
// redesign that changes how names are rendered.
func renameAllGenreLabels(body string) string {
	re := regexp.MustCompile(`(<a href="[^"]*/works/genre/=/genre/\d+">)([^<]*)(<span class="number">)`)
	return re.ReplaceAllString(body, "${1}改名${3}")
}

func TestResultSummary(t *testing.T) {
	res := &Result{
		Outcome:        OutcomeUpdated,
		Added:          []string{"900"},
		LocalesFetched: []Locale{LocaleJA, LocaleZH},
		Duration:       1500 * time.Millisecond,
	}
	got := res.Summary()
	for _, want := range []string{"updated", "added=1", "locales=[ja zh]", "1.5s"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary %q does not mention %q", got, want)
		}
	}
	if (*Result)(nil).Summary() == "" {
		t.Errorf("a nil result should still render something")
	}
}

func TestFetchURL(t *testing.T) {
	f := NewFetcher(nil, FetcherOptions{BaseURL: "https://example.test/"})
	cases := map[Locale]string{
		LocaleJA: "https://example.test/home/genre/list",
		LocaleZH: "https://example.test/home/genre/list?locale=zh_CN",
		LocaleEN: "https://example.test/home/genre/list?locale=en_US",
	}
	for loc, want := range cases {
		if got := f.URL("home", loc); got != want {
			t.Errorf("URL(%s) = %q, want %q", loc, got, want)
		}
	}
}

func TestParseLocale(t *testing.T) {
	ok := map[string]Locale{
		"ja": LocaleJA, "ja_JP": LocaleJA, "JP": LocaleJA,
		"zh": LocaleZH, "zh_CN": LocaleZH, "zh-CN": LocaleZH,
		"en": LocaleEN, "en_US": LocaleEN,
	}
	for in, want := range ok {
		got, err := ParseLocale(in)
		if err != nil || got != want {
			t.Errorf("ParseLocale(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "fr", "de_DE", "klingon"} {
		if _, err := ParseLocale(bad); err == nil {
			t.Errorf("ParseLocale(%q) should fail", bad)
		}
	}
}

func TestParseGroup(t *testing.T) {
	ok := map[string]Group{
		"all_ages": GroupAllAges, "all": GroupAllAges,
		"adult": GroupAdult, "otome": GroupOtome, "girls": GroupOtome, "bl": GroupBL,
	}
	for in, want := range ok {
		got, err := ParseGroup(in)
		if err != nil || got != want {
			t.Errorf("ParseGroup(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "shota", "general"} {
		if _, err := ParseGroup(bad); err == nil {
			t.Errorf("ParseGroup(%q) should fail", bad)
		}
	}
}

func TestEveryDefaultFloorBelongsToAGroup(t *testing.T) {
	for _, floor := range DefaultFloors {
		if _, ok := GroupOfFloor(floor); !ok {
			t.Errorf("floor %q has no group", floor)
		}
	}
	// And every tab floor is one of the defaults.
	for _, g := range Groups {
		if !containsString(DefaultFloors, TabFloor[g]) {
			t.Errorf("tab floor %q for group %s is not in DefaultFloors", TabFloor[g], g)
		}
	}
}

func containsString(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

func TestMergePrefersTabFloorOnNameConflict(t *testing.T) {
	// Two floors disagree about a name. The tab floor wins, so a stray sidebar
	// listing cannot rename a genre.
	lr := LocaleResult{
		Locale: LocaleJA,
		Floors: []FloorResult{
			{Floor: "soft", Entries: []pageEntry{{Code: "001", Name: "wrong", Category: "c", Floor: "soft"}}},
			{Floor: "home", Entries: []pageEntry{{Code: "001", Name: "right", Category: "c", Floor: "home"}}},
		},
	}
	tbl := NewTable()
	tbl.CheckedAt = "2026-11-28T00:00:00Z"
	mergeLocale(tbl, LocaleJA, lr, nil)

	e, ok := tbl.ByCode("001")
	if !ok {
		t.Fatalf("001 missing")
	}
	if e.Names[LocaleJA] != "right" {
		t.Errorf("name = %q, want the tab floor's value", e.Names[LocaleJA])
	}
}

func TestLocaleResultWarnings(t *testing.T) {
	lr := LocaleResult{
		Locale: LocaleZH,
		Floors: []FloorResult{
			{Floor: "home", Err: fmt.Errorf("boom")},
			{Floor: "soft"},
		},
	}
	warns := lr.Warnings()
	if len(warns) != 1 || !strings.Contains(warns[0], "zh/home") {
		t.Errorf("warnings = %v", warns)
	}
}

// A partial render is structurally perfect: every page parsed, every name valid,
// just fewer of them. Only the size relative to the stored table catches it.
func TestRefreshRejectsPartialRender(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	serveZhEn(t, site)
	r := newTestRefresher(t, site)

	opts := testOptions()
	if res := r.Refresh(context.Background(), opts); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	liveBefore, _ := os.ReadFile(r.store.Path(FileName))

	// Halve every page: still above the absolute floor, still valid, but far below
	// what the stored table says the catalogue contains.
	site.mu.Lock()
	for key := range site.bodies {
		site.bodies[key] = truncateEntries(site.bodies[key], 0.4)
	}
	site.mu.Unlock()

	res := r.Refresh(context.Background(), opts)
	if res.Outcome != OutcomeFailed {
		t.Fatalf("outcome = %s (%s), want failed", res.Outcome, res.Reason)
	}
	// Either guard may fire first: the per-page floor when the page lost most of
	// its items, the whole-table floor when it lost enough to matter but not enough
	// to look broken on its own. Both are correct; what matters is that the live
	// table survives.
	if !strings.Contains(res.Reason, "implausible number") && !strings.Contains(res.Reason, "shrank") {
		t.Errorf("reason = %q, want a truncation complaint", res.Reason)
	}
	liveAfter, _ := os.ReadFile(r.store.Path(FileName))
	if string(liveBefore) != string(liveAfter) {
		t.Errorf("a partial render must not modify the live table")
	}
}

// The whole-table shrink guard is the one that catches a partial render that is
// still plausible page by page: the pages parse, the names are valid, there are
// simply fewer codes than the stored table says exist.
func TestRefreshShrinkGuardUsesStoredSize(t *testing.T) {
	site := newFakeSite(t)
	site.serveAll(t)
	serveZhEn(t, site)
	r := newTestRefresher(t, site)

	opts := testOptions()
	if res := r.Refresh(context.Background(), opts); res.Outcome != OutcomeCreated {
		t.Fatalf("seed refresh = %s (%s)", res.Outcome, res.Reason)
	}
	seeded := r.Table().LiveCount()

	// Keep only two thirds of each page's items: every page stays above the
	// per-page floor, but the whole table drops well below the stored size.
	site.mu.Lock()
	for key := range site.bodies {
		site.bodies[key] = truncateEntries(site.bodies[key], 0.66)
	}
	site.mu.Unlock()

	res := r.Refresh(context.Background(), opts)
	switch res.Outcome {
	case OutcomeFailed, OutcomeQuarantined:
		// Refused, which is the point.
	default:
		t.Fatalf("outcome = %s (%s), want a refusal", res.Outcome, res.Reason)
	}
	if res.Table != nil && res.Table.LiveCount() != seeded {
		t.Errorf("the live table changed from %d to %d codes", seeded, res.Table.LiveCount())
	}
}

// truncateEntries keeps the first fraction of each category list's items, which is
// what a half-rendered page looks like.
func truncateEntries(body []byte, keep float64) []byte {
	re := regexp.MustCompile(`(?s)(<ul class="versatility_linklist">)(.*?)(</ul>)`)
	return re.ReplaceAllFunc(body, func(m []byte) []byte {
		s := string(m)
		head := `<ul class="versatility_linklist">`
		tail := `</ul>`
		inner := strings.TrimSuffix(strings.TrimPrefix(s, head), tail)
		items := regexp.MustCompile(`(?s)<li class="versatility_linklist_item">.*?</li>`).FindAllString(inner, -1)
		keepN := int(float64(len(items)) * keep)
		if keepN < 1 {
			keepN = 1
		}
		return []byte(head + strings.Join(items[:keepN], "") + tail)
	})
}

// ── readers during a refresh ────────────────────────────────────────────────

// TestReadersDoNotBlockDuringRefresh pins the property a platform probe depends
// on: /healthz calls Table, LastResult and Candidate, and a refresh holds the
// writer lock for the whole crawl. Without a lock-free snapshot, the first health
// probe after a cold start queues behind ~20s of fetching and a probe with a 5s
// timeout fails, which on most platforms means a restart loop that never converges.
func TestReadersDoNotBlockDuringRefresh(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once, releaseOnce sync.Once
	releaseNow := func() { releaseOnce.Do(func() { close(release) }) }

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		http.NotFound(w, r)
	}))
	defer server.Close()
	defer releaseNow()

	client := httpx.NewClient(httpx.Config{
		UserAgent:  "dlma-api-test",
		Timeout:    30 * time.Second,
		MaxRetries: 0,
		Limiter:    httpx.NewLimiter(httpx.LimiterConfig{}),
	})
	r := NewRefresher(RefresherOptions{
		Fetcher: NewFetcher(client, FetcherOptions{
			BaseURL: server.URL,
			Floors:  []string{"home"},
			Limits:  smallLimits(),
		}),
		Store:  NewStore(t.TempDir()),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Refresh(context.Background(), testOptions())
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh never reached the fetcher")
	}

	// The refresh is now mid-crawl with the writer lock held.
	assertReturns := func(name string, read func()) {
		t.Helper()
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			read()
		}()
		select {
		case <-returned:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s blocked while a refresh was running", name)
		}
	}

	assertReturns("Table", func() { _ = r.Table() })
	assertReturns("LastResult", func() { _ = r.LastResult() })
	assertReturns("Candidate", func() { _ = r.Candidate() })

	releaseNow()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the refresh did not finish after the fetcher was released")
	}
}
