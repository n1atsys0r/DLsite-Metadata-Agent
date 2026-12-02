package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rosystain/dlma-api/internal/core"
	"github.com/rosystain/dlma-api/internal/genre"
)

// fakeGenres stands in for *genre.Refresher.
type fakeGenres struct {
	table     *genre.Table
	candidate *genre.Table
	last      *genre.Result
	// refreshes counts Refresh calls, so tests can assert that ?refresh=1 without
	// wait does not block on the crawl.
	refreshes int
	// onRefresh, when set, replaces the default behaviour (which returns an
	// unchanged result).
	onRefresh func(opts genre.RefreshOptions) *genre.Result
	lastOpts  genre.RefreshOptions
}

func (f *fakeGenres) Table() *genre.Table { return f.table }

func (f *fakeGenres) Candidate() *genre.Table { return f.candidate }

func (f *fakeGenres) LastResult() *genre.Result { return f.last }

func (f *fakeGenres) Refresh(_ context.Context, opts genre.RefreshOptions) *genre.Result {
	f.refreshes++
	f.lastOpts = opts
	if f.onRefresh != nil {
		return f.onRefresh(opts)
	}
	return &genre.Result{Outcome: genre.OutcomeUnchanged, Table: f.table}
}

// genreTable builds a table with three entries covering the interesting cases:
// all three locales, Japanese-only, and a code that only a sub-floor lists.
func genreTable() *genre.Table {
	t := genre.NewTable()
	t.GeneratedAt = "2026-11-28T00:00:00Z"
	t.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	t.LastFullSyncAt = "2026-11-28T00:00:00Z"
	t.Source = genre.Source{
		BaseURL: "https://www.dlsite.com",
		Floors:  []string{"home", "maniax", "girls", "bl", "soft"},
		Locales: []genre.Locale{genre.LocaleJA, genre.LocaleZH, genre.LocaleEN},
	}
	t.Items = []genre.Entry{
		{
			Code:       "001",
			Names:      genre.Names{genre.LocaleJA: "学校/学園", genre.LocaleZH: "学校/学园", genre.LocaleEN: "School / Academy"},
			Categories: genre.Categories{genre.LocaleJA: "シチュエーション/系統", genre.LocaleZH: "剧情/系统", genre.LocaleEN: "Situations/Tastes"},
			Groups:     []genre.Group{genre.GroupAllAges, genre.GroupAdult, genre.GroupOtome, genre.GroupBL},
			Floors: genre.Floors{
				genre.LocaleJA: {"home", "maniax", "girls", "bl"},
				genre.LocaleZH: {"home", "maniax", "girls", "bl"},
				genre.LocaleEN: {"home", "maniax", "girls", "bl"},
			},
		},
		{
			Code:       "304",
			Names:      genre.Names{genre.LocaleJA: "おやじ"},
			Categories: genre.Categories{genre.LocaleJA: "キャラクター/衣装"},
			Groups:     []genre.Group{genre.GroupAllAges, genre.GroupAdult},
			Floors:     genre.Floors{genre.LocaleJA: {"home", "maniax"}},
		},
		{
			Code:       "491",
			Names:      genre.Names{genre.LocaleJA: "女性向け", genre.LocaleZH: "女性向", genre.LocaleEN: "Girls' Side"},
			Categories: genre.Categories{genre.LocaleJA: "キャラクター/衣装", genre.LocaleZH: "角色", genre.LocaleEN: "Characters"},
			Groups:     []genre.Group{genre.GroupAllAges},
			Floors: genre.Floors{
				genre.LocaleJA: {"soft"},
				genre.LocaleZH: {"soft"},
				genre.LocaleEN: {"soft"},
			},
		},
	}
	t.Normalize()
	t.Seal()
	return t
}

func newGenreServer(t *testing.T, src GenreSource) http.Handler {
	t.Helper()
	return New(Options{
		Resolver:           &fakeResolver{works: map[string]*core.Work{}},
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		Version:            "test",
		DescriptionDefault: "full",
		Genres:             src,
		GenreRefresh:       168 * time.Hour,
		GenreFullResync:    720 * time.Hour,
		GenreLocales:       []genre.Locale{genre.LocaleJA, genre.LocaleZH, genre.LocaleEN},
		GenreDetectLocale:  genre.LocaleJA,
		GenreMaxAdded:      20,
		GenreMaxRemovedPct: 10,
	}).Handler()
}

// getGenre performs a request and decodes the body, tolerating an empty 304 body.
func getGenre(t *testing.T, handler http.Handler, path string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	var body map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v\nbody: %s", path, err, rec.Body.String())
		}
	}
	return rec, body
}

func itemsOf(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, ok := body["items"].([]any)
	if !ok {
		t.Fatalf("items is not an array: %T", body["items"])
	}
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}

func codeOf(item map[string]any) string { return item["code"].(string) }

// ── happy path ──────────────────────────────────────────────────────────────

func TestGenresReturnsTable(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if body["count"] != float64(3) {
		t.Errorf("count = %v", body["count"])
	}
	if body["digest"] == "" {
		t.Errorf("digest is missing")
	}
	items := itemsOf(t, body)
	if len(items) != 3 {
		t.Fatalf("items = %d", len(items))
	}
	// Without a locale the flattened fields are the Japanese values.
	if items[0]["name"] != "学校/学園" {
		t.Errorf("name = %v, want the Japanese name", items[0]["name"])
	}
	// Every language is present on every item, so one request can seed a cache.
	names := items[0]["names"].(map[string]any)
	for _, loc := range []string{"ja", "zh", "en"} {
		if _, ok := names[loc]; !ok {
			t.Errorf("names.%s is missing", loc)
		}
	}
}

func TestGenresLocaleProjectsNames(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres?locale=zh", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	items := itemsOf(t, body)
	if items[0]["name"] != "学校/学园" {
		t.Errorf("zh name = %v", items[0]["name"])
	}
	if items[0]["category"] != "剧情/系统" {
		t.Errorf("zh category = %v", items[0]["category"])
	}

	// A Japanese-only code falls back to its Japanese name rather than "".
	for _, item := range items {
		if codeOf(item) == "304" && item["name"] != "おやじ" {
			t.Errorf("304 zh name = %v, want the Japanese fallback", item["name"])
		}
	}

	// DLsite's own locale spelling is accepted too.
	if rec, _ := getGenre(t, handler, "/v1/genres?locale=zh_CN", nil); rec.Code != http.StatusOK {
		t.Errorf("locale=zh_CN status = %d", rec.Code)
	}
}

func TestGenresFilters(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	cases := []struct {
		query string
		want  int
	}{
		{"", 3},
		{"?code=001", 1},
		{"?code=001,304", 2},
		{"?code=001&code=304", 2},
		{"?group=otome", 1},          // only 001 is otome
		{"?group=otome,bl", 1},       // still only 001
		{"?group=all_ages", 3},       // everything is all-ages here
		{"?floor=soft", 1},           // 491 is only on /soft
		{"?floor=home", 2},           // 001 and 304
		{"?code=001&group=adult", 1}, // both match
		{"?code=491&group=adult", 0}, // 491 is not adult
	}
	for _, tc := range cases {
		rec, body := getGenre(t, handler, "/v1/genres"+tc.query, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d: %s", tc.query, rec.Code, rec.Body.String())
		}
		if got := len(itemsOf(t, body)); got != tc.want {
			t.Errorf("%s: items = %d, want %d", tc.query, got, tc.want)
		}
	}
}

func TestGenresMissingCodes(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres?code=001,999", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	missing, ok := body["missing"].([]any)
	if !ok || len(missing) != 1 || missing[0] != "999" {
		t.Errorf("missing = %v", body["missing"])
	}
}

// A single unknown code is a 404: the caller asked about one thing.
func TestGenresSingleUnknownCodeIs404(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres?code=999", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	errBlock := body["error"].(map[string]any)
	if errBlock["code"] != "genre_not_found" {
		t.Errorf("code = %v", errBlock["code"])
	}
}

func TestGenresIncludeRetired(t *testing.T) {
	tbl := genreTable()
	tbl.Items[1].Retired = true
	tbl.Items[1].RetiredAt = "2026-12-01T00:00:00Z"
	tbl.Seal()
	src := &fakeGenres{table: tbl}
	handler := newGenreServer(t, src)

	_, body := getGenre(t, handler, "/v1/genres", nil)
	if got := len(itemsOf(t, body)); got != 2 {
		t.Errorf("default items = %d, want 2", got)
	}
	_, body = getGenre(t, handler, "/v1/genres?include_retired=1", nil)
	items := itemsOf(t, body)
	if len(items) != 3 {
		t.Fatalf("with retired = %d, want 3", len(items))
	}
	for _, item := range items {
		if codeOf(item) == "304" && item["retired"] != true {
			t.Errorf("the retired flag is not exposed")
		}
	}
}

// ── cold start and failure ──────────────────────────────────────────────────

func TestGenresNoTableIs503(t *testing.T) {
	src := &fakeGenres{table: nil}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Errorf("a 503 should tell the caller when to retry")
	}
	errBlock := body["error"].(map[string]any)
	if errBlock["code"] != "genre_table_unavailable" {
		t.Errorf("code = %v", errBlock["code"])
	}
}

// A nil source disables the endpoint without breaking the work endpoints.
func TestGenresNotConfigured(t *testing.T) {
	handler := New(Options{
		Resolver: &fakeResolver{works: map[string]*core.Work{"RJ01203791": sampleWork()}},
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Version:  "test",
	}).Handler()

	rec, body := getGenre(t, handler, "/v1/genres", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if body["error"].(map[string]any)["code"] != "genre_table_unavailable" {
		t.Errorf("code = %v", body["error"])
	}

	// The work endpoint still answers.
	if rec, _ := doGet(t, handler, "/v1/works/RJ01203791"); rec.Code != http.StatusOK {
		t.Errorf("work endpoint status = %d", rec.Code)
	}
}

func TestGenresInvalidParameters(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	for _, query := range []string{
		"?locale=fr",
		"?group=shota",
		"?floor=atlantis",
		"?code=12",
		"?code=abcd",
		"?refresh=maybe",
		"?wait=maybe",
		"?include_retired=maybe",
	} {
		rec, body := getGenre(t, handler, "/v1/genres"+query, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", query, rec.Code)
			continue
		}
		if body["error"].(map[string]any)["code"] != "bad_request" {
			t.Errorf("%s: code = %v", query, body["error"])
		}
	}
}

// ── caching ─────────────────────────────────────────────────────────────────

func TestGenresETag(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres", nil)
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("no ETag header")
	}
	if want := `"` + body["digest"].(string) + `"`; etag != want {
		t.Errorf("ETag = %q, want %q", etag, want)
	}

	// A matching conditional request is answered with 304 and no body.
	rec2, _ := getGenre(t, handler, "/v1/genres", map[string]string{"If-None-Match": etag})
	if rec2.Code != http.StatusNotModified {
		t.Errorf("status = %d, want 304", rec2.Code)
	}
	if rec2.Body.Len() != 0 {
		t.Errorf("a 304 must have no body, got %q", rec2.Body.String())
	}

	// A non-matching one is a full response.
	rec3, _ := getGenre(t, handler, "/v1/genres", map[string]string{"If-None-Match": `"stale"`})
	if rec3.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec3.Code)
	}
}

// ── refresh ─────────────────────────────────────────────────────────────────

func TestGenresRefreshWithoutWaitReturnsImmediately(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres?refresh=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	info := body["refresh"].(map[string]any)
	if info["outcome"] != "started" {
		t.Errorf("refresh.outcome = %v", info["outcome"])
	}
	// The table is still served: a refresh in progress must not make the endpoint
	// unavailable.
	if len(itemsOf(t, body)) != 3 {
		t.Errorf("the table should still be returned while a refresh runs")
	}
}

func TestGenresRefreshWithWait(t *testing.T) {
	src := &fakeGenres{
		table: genreTable(),
		onRefresh: func(opts genre.RefreshOptions) *genre.Result {
			return &genre.Result{
				Outcome:        genre.OutcomeUpdated,
				LocalesFetched: []genre.Locale{genre.LocaleJA, genre.LocaleZH},
				Added:          []string{"900"},
				Duration:       250 * time.Millisecond,
			}
		},
	}
	handler := newGenreServer(t, src)

	_, body := getGenre(t, handler, "/v1/genres?refresh=1&wait=1", nil)
	info := body["refresh"].(map[string]any)
	if info["outcome"] != "updated" {
		t.Errorf("outcome = %v", info["outcome"])
	}
	if info["duration_ms"] != float64(250) {
		t.Errorf("duration_ms = %v", info["duration_ms"])
	}
	added := info["added"].([]any)
	if len(added) != 1 || added[0] != "900" {
		t.Errorf("added = %v", info["added"])
	}
	if src.refreshes != 1 {
		t.Errorf("refresh calls = %d", src.refreshes)
	}
	// The thresholds configured on the server must reach the refresher.
	if src.lastOpts.MaxAdded != 20 || src.lastOpts.MaxRemovedPct != 10 {
		t.Errorf("thresholds not forwarded: %+v", src.lastOpts)
	}
	if src.lastOpts.DetectLocale != genre.LocaleJA {
		t.Errorf("detect locale not forwarded: %v", src.lastOpts.DetectLocale)
	}
}

// A failed refresh leaves a usable table, so it is reported in the body rather
// than as an HTTP error.
func TestGenresRefreshFailureStillServesTable(t *testing.T) {
	src := &fakeGenres{
		table: genreTable(),
		onRefresh: func(genre.RefreshOptions) *genre.Result {
			return &genre.Result{
				Outcome:  genre.OutcomeFailed,
				Reason:   "detection locale ja failed: boom",
				Warnings: []string{"detection locale ja failed: boom"},
			}
		},
	}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres?refresh=1&wait=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	info := body["refresh"].(map[string]any)
	if info["outcome"] != "failed" {
		t.Errorf("outcome = %v", info["outcome"])
	}
	if len(itemsOf(t, body)) != 3 {
		t.Errorf("the previous table should still be served")
	}
}

// ── quarantine ──────────────────────────────────────────────────────────────

func TestGenresExposesCandidate(t *testing.T) {
	tbl := genreTable()
	cand := genreTable()
	cand.Items[0].Names[genre.LocaleJA] = "候補"
	cand.Seal()

	src := &fakeGenres{
		table:     tbl,
		candidate: cand,
		last: &genre.Result{
			Outcome: genre.OutcomeQuarantined,
			Reason:  "60 changes exceed the limit of 20",
		},
	}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/v1/genres", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	c := body["candidate"].(map[string]any)
	if c["reason"] != "60 changes exceed the limit of 20" {
		t.Errorf("candidate.reason = %v", c["reason"])
	}
	if c["hint"] == "" {
		t.Errorf("the candidate should explain how to resolve it")
	}
	// The live table is unaffected.
	if itemsOf(t, body)[0]["name"] != "学校/学園" {
		t.Errorf("the quarantined table leaked into the response")
	}
}

// ── freshness and health ────────────────────────────────────────────────────

func TestGenresFreshness(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	_, body := getGenre(t, handler, "/v1/genres", nil)
	fresh := body["freshness"].(map[string]any)
	if fresh["stale"] != false {
		t.Errorf("a just-checked table must not be stale")
	}
	if fresh["stale_after_seconds"] != float64((168 * time.Hour).Seconds()) {
		t.Errorf("stale_after_seconds = %v", fresh["stale_after_seconds"])
	}
	if fresh["age_seconds"].(float64) > 60 {
		t.Errorf("age_seconds = %v", fresh["age_seconds"])
	}
}

func TestGenresStaleTable(t *testing.T) {
	tbl := genreTable()
	tbl.CheckedAt = time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	src := &fakeGenres{table: tbl}
	handler := newGenreServer(t, src)

	_, body := getGenre(t, handler, "/v1/genres", nil)
	if body["freshness"].(map[string]any)["stale"] != true {
		t.Errorf("a month-old table should be stale at a one-week interval")
	}
}

func TestHealthzReportsGenres(t *testing.T) {
	src := &fakeGenres{table: genreTable()}
	handler := newGenreServer(t, src)

	rec, body := getGenre(t, handler, "/healthz", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	g := body["genres"].(map[string]any)
	if g["configured"] != true || g["loaded"] != true {
		t.Errorf("genres = %v", g)
	}
	if g["count"] != float64(3) {
		t.Errorf("count = %v", g["count"])
	}
	if g["candidate"] != false {
		t.Errorf("candidate = %v", g["candidate"])
	}
}

func TestHealthzGenresUnloaded(t *testing.T) {
	handler := newGenreServer(t, &fakeGenres{table: nil})
	_, body := getGenre(t, handler, "/healthz", nil)
	g := body["genres"].(map[string]any)
	if g["loaded"] != false {
		t.Errorf("genres = %v", g)
	}
}

func TestHealthzGenresNotConfigured(t *testing.T) {
	handler := New(Options{
		Resolver: &fakeResolver{works: map[string]*core.Work{}},
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Version:  "test",
	}).Handler()
	_, body := getGenre(t, handler, "/healthz", nil)
	g := body["genres"].(map[string]any)
	if g["configured"] != false {
		t.Errorf("genres = %v", g)
	}
}

func TestEtagMatches(t *testing.T) {
	cases := []struct {
		header string
		match  bool
	}{
		{`"abc"`, true},
		{`W/"abc"`, true},
		{`"x", "abc"`, true},
		{"*", true},
		{`"def"`, false},
		{``, false},
	}
	for _, tc := range cases {
		if got := etagMatches(tc.header, `"abc"`); got != tc.match {
			t.Errorf("etagMatches(%q) = %v, want %v", tc.header, got, tc.match)
		}
	}
}

func TestIsGenreCode(t *testing.T) {
	for _, ok := range []string{"001", "0123", "999"} {
		if !isGenreCode(ok) {
			t.Errorf("isGenreCode(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "01", "12345", "abc", "0a1", "-01"} {
		if isGenreCode(bad) {
			t.Errorf("isGenreCode(%q) = true", bad)
		}
	}
}
