package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rosystain/dlma-api/internal/core"
)

// fakeResolver implements Resolver with scripted answers.
type fakeResolver struct {
	works map[string]*core.Work
	errs  map[string]error
	// cached controls the second return value.
	cached bool
	// calls records the identifiers that were resolved, in order.
	calls []string
	// opts records the last options seen.
	opts core.ResolveOptions
}

func (f *fakeResolver) Resolve(_ context.Context, id string, opts core.ResolveOptions) (*core.Work, bool, error) {
	f.calls = append(f.calls, id)
	f.opts = opts
	key := id
	if err, ok := f.errs[key]; ok {
		return nil, false, err
	}
	if w, ok := f.works[key]; ok {
		return w, f.cached, nil
	}
	return nil, false, core.NewNotFound("dlsite", id)
}

func sampleWork() *core.Work {
	return &core.Work{
		Source:            "dlsite",
		SourceID:          "RJ01203791",
		Kind:              core.KindAudio,
		Title:             "サンプル音声作品 第一巻",
		Creators:          core.Creators{Maker: []string{"サンプルサークル"}, Voice: []string{"サンプル声優A"}},
		ReleasedAt:        "2024-06-13",
		Series:            "サンプルシリーズ",
		Adult:             true,
		Summary:           "短い紹介文です。",
		Description:       "本文です。",
		DescriptionSource: "html",
		Tags:              []string{"ささやき"},
		WorkType:          core.LabelledCode{Code: "SOU", Label: "ボイス・ASMR"},
		Cover:             &core.Cover{URL: "https://img.dlsite.jp/a.jpg", Width: 560, Height: 420},
		Extra:             map[string]any{"site_id": "maniax"},
	}
}

func newTestServer(t *testing.T, resolver Resolver) http.Handler {
	t.Helper()
	return newTestServerWith(t, Options{Resolver: resolver})
}

// newTestServerWith builds a server from explicit options, filling in the parts
// every test needs so a test only states what it is about.
func newTestServerWith(t *testing.T, opts Options) http.Handler {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.Version == "" {
		opts.Version = "test"
	}
	if opts.DescriptionDefault == "" {
		opts.DescriptionDefault = "full"
	}
	return New(opts).Handler()
}

// doGetWith sends a GET carrying extra request headers.
func doGetWith(t *testing.T, handler http.Handler, path string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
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
			t.Fatalf("decode response for %s: %v\nbody: %s", path, err, rec.Body.String())
		}
	}
	return rec, body
}

func doGet(t *testing.T, handler http.Handler, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	var body map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response for %s: %v\nbody: %s", path, err, rec.Body.String())
		}
	}
	return rec, body
}

func TestGetWorkSuccess(t *testing.T) {
	resolver := &fakeResolver{works: map[string]*core.Work{"RJ01203791": sampleWork()}}
	handler := newTestServer(t, resolver)

	rec, body := doGet(t, handler, "/v1/works/RJ01203791")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}

	if body["schema_version"] != float64(core.SchemaVersion) {
		t.Errorf("schema_version = %v", body["schema_version"])
	}

	fetch, ok := body["fetch"].(map[string]any)
	if !ok {
		t.Fatalf("fetch block missing: %v", body)
	}
	if fetch["source"] != "dlsite" {
		t.Errorf("fetch.source = %v", fetch["source"])
	}
	if fetch["cached"] != false {
		t.Errorf("fetch.cached = %v", fetch["cached"])
	}

	work, ok := body["work"].(map[string]any)
	if !ok {
		t.Fatalf("work block missing")
	}
	if work["title"] != "サンプル音声作品 第一巻" {
		t.Errorf("title = %v", work["title"])
	}
	// Non-ASCII must not be escaped.
	if !containsSubstring(rec.Body.String(), "サンプル音声作品") {
		t.Error("response should contain raw UTF-8, not \\u escapes")
	}

	// The response carries no consumer-specific projection: shaping the data into
	// metadata.json or album.nfo is the consumer's job.
	if _, ok := body["legacy"]; ok {
		t.Error("response must not carry a legacy block")
	}
}

func TestGetWorkNotFound(t *testing.T) {
	handler := newTestServer(t, &fakeResolver{works: map[string]*core.Work{}})

	rec, body := doGet(t, handler, "/v1/works/RJ99999999")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	errBlock, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("error block missing: %v", body)
	}
	if errBlock["code"] != core.CodeWorkNotFound {
		t.Errorf("code = %v", errBlock["code"])
	}
}

func TestErrorStatusMapping(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
		code string
	}{
		{"invalid id", core.NewInvalidID("x", "bad"), http.StatusBadRequest, core.CodeInvalidID},
		{"not found", core.NewNotFound("dlsite", "RJ1"), http.StatusNotFound, core.CodeWorkNotFound},
		{"upstream", core.NewUpstream("dlsite", errors.New("x")), http.StatusBadGateway, core.CodeUpstreamError},
		{"timeout", core.NewUpstreamTimeout("dlsite", errors.New("x")), http.StatusGatewayTimeout, core.CodeUpstreamTimeout},
		{"busy", core.NewBusy(), http.StatusServiceUnavailable, core.CodeBusy},
		{"internal", errors.New("unexpected"), http.StatusInternalServerError, core.CodeInternal},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resolver := &fakeResolver{errs: map[string]error{"RJ1": tc.err}}
			handler := newTestServer(t, resolver)

			rec, body := doGet(t, handler, "/v1/works/RJ1")
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
			errBlock, _ := body["error"].(map[string]any)
			if errBlock["code"] != tc.code {
				t.Errorf("code = %v, want %s", errBlock["code"], tc.code)
			}
		})
	}
}

func TestDescriptionParameter(t *testing.T) {
	resolver := &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}}
	handler := newTestServer(t, resolver)

	tests := map[string]string{
		"/v1/works/RJ1?description=summary": "summary",
		"/v1/works/RJ1?description=none":    "none",
		"/v1/works/RJ1?description=full":    "full",
		"/v1/works/RJ1":                     "full", // the configured default
	}
	for path, want := range tests {
		if _, _ = doGet(t, handler, path); resolver.opts.Description != want {
			t.Errorf("%s: description = %q, want %q", path, resolver.opts.Description, want)
		}
	}

	// An unknown mode is a client error, not a silent fallback.
	rec, _ := doGet(t, handler, "/v1/works/RJ1?description=everything")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestRefreshParameter(t *testing.T) {
	resolver := &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}}
	handler := newTestServer(t, resolver)

	doGet(t, handler, "/v1/works/RJ1?refresh=1")
	if !resolver.opts.Refresh {
		t.Error("refresh should be enabled")
	}

	doGet(t, handler, "/v1/works/RJ1?refresh=false")
	if resolver.opts.Refresh {
		t.Error("refresh should be disabled")
	}

	rec, _ := doGet(t, handler, "/v1/works/RJ1?refresh=maybe")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an unparsable boolean", rec.Code)
	}
}

func TestCachedFlagIsSurfaced(t *testing.T) {
	resolver := &fakeResolver{
		works:  map[string]*core.Work{"RJ1": sampleWork()},
		cached: true,
	}
	handler := newTestServer(t, resolver)

	_, body := doGet(t, handler, "/v1/works/RJ1")
	fetch, _ := body["fetch"].(map[string]any)
	if fetch["cached"] != true {
		t.Errorf("cached = %v, want true", fetch["cached"])
	}
}

func TestBatchSuccess(t *testing.T) {
	resolver := &fakeResolver{works: map[string]*core.Work{
		"RJ00000001": sampleWork(),
		"RJ00000002": sampleWork(),
	}}
	handler := newTestServer(t, resolver)

	rec, body := doGet(t, handler, "/v1/works?ids=RJ00000001,RJ00000002")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Errorf("items = %d, want 2", len(items))
	}
}

func TestBatchPartialFailure(t *testing.T) {
	resolver := &fakeResolver{works: map[string]*core.Work{"RJ00000001": sampleWork()}}
	handler := newTestServer(t, resolver)

	rec, body := doGet(t, handler, "/v1/works?ids=RJ00000001,RJ00000002")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for partial success", rec.Code)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Errorf("items = %d, want 1", len(items))
	}
	errs, _ := body["errors"].(map[string]any)
	if len(errs) != 1 {
		t.Fatalf("errors = %v, want one entry", errs)
	}
	if _, ok := errs["RJ00000002"]; !ok {
		t.Errorf("errors should be keyed by the requested id, got %v", errs)
	}
}

func TestBatchRequiresIDs(t *testing.T) {
	handler := newTestServer(t, &fakeResolver{})

	rec, body := doGet(t, handler, "/v1/works")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	errBlock, _ := body["error"].(map[string]any)
	if errBlock["code"] != core.CodeBadRequest {
		t.Errorf("code = %v", errBlock["code"])
	}
}

func TestBatchRejectsTooManyIDs(t *testing.T) {
	handler := newTestServer(t, &fakeResolver{})

	ids := ""
	for i := 0; i < MaxBatchIDs+1; i++ {
		if i > 0 {
			ids += ","
		}
		ids += "RJ0000000" + string(rune('0'+i%10))
	}
	rec, body := doGet(t, handler, "/v1/works?ids="+ids)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	errBlock, _ := body["error"].(map[string]any)
	if errBlock["code"] != core.CodeTooManyIDs {
		t.Errorf("code = %v", errBlock["code"])
	}
}

func TestBatchDeduplicatesIDs(t *testing.T) {
	resolver := &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}}
	handler := newTestServer(t, resolver)

	doGet(t, handler, "/v1/works?ids=RJ1,rj1,RJ1")
	if len(resolver.calls) != 1 {
		t.Errorf("resolver called %d times, want 1: %v", len(resolver.calls), resolver.calls)
	}
}

func TestBatchAllFailedReturnsErrorStatus(t *testing.T) {
	handler := newTestServer(t, &fakeResolver{works: map[string]*core.Work{}})

	rec, _ := doGet(t, handler, "/v1/works?ids=RJ1,RJ2")
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 when every id fails", rec.Code)
	}
}

func TestHealth(t *testing.T) {
	handler := newTestServer(t, &fakeResolver{})

	rec, body := doGet(t, handler, "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if body["status"] != "ok" {
		t.Errorf("status = %v", body["status"])
	}
	if body["version"] != "test" {
		t.Errorf("version = %v", body["version"])
	}
}

func TestCORSDisabledByDefault(t *testing.T) {
	// With no allow-list the header is never sent, so a page on another origin
	// cannot read a response even though the port is reachable.
	handler := newTestServer(t, &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}})

	rec, _ := doGetWith(t, handler, "/v1/works/RJ1", map[string]string{"Origin": "https://evil.example"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q, want none", got)
	}

	// A preflight is not answered either: the route only accepts GET.
	req := httptest.NewRequest(http.MethodOptions, "/v1/works/RJ1", nil)
	pre := httptest.NewRecorder()
	handler.ServeHTTP(pre, req)
	if pre.Code != http.StatusMethodNotAllowed {
		t.Errorf("preflight status = %d, want 405", pre.Code)
	}
}

func TestCORSAllowList(t *testing.T) {
	handler := newTestServerWith(t, Options{
		Resolver:       &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}},
		AllowedOrigins: []string{"https://app.example", "http://localhost:3000"},
	})

	// A listed origin is echoed back, with Vary so a shared cache cannot mix
	// answers for different origins.
	rec, _ := doGetWith(t, handler, "/v1/works/RJ1", map[string]string{"Origin": "https://app.example"})
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example" {
		t.Errorf("allow-origin = %q", got)
	}
	if got := rec.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want Origin", got)
	}

	// An unlisted origin gets no CORS headers at all.
	rec, _ = doGetWith(t, handler, "/v1/works/RJ1", map[string]string{"Origin": "https://evil.example"})
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("allow-origin for an unlisted origin = %q", got)
	}

	// Preflight from a listed origin is answered with the method and header list.
	req := httptest.NewRequest(http.MethodOptions, "/v1/works/RJ1", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	pre := httptest.NewRecorder()
	handler.ServeHTTP(pre, req)
	if pre.Code != http.StatusNoContent {
		t.Errorf("preflight status = %d, want 204", pre.Code)
	}
	if got := pre.Header().Get("Access-Control-Allow-Headers"); !containsSubstring(got, "Authorization") {
		t.Errorf("allow-headers = %q, want Authorization", got)
	}
}

func TestCORSExplicitWildcard(t *testing.T) {
	// "*" must be requested explicitly; it is not the default.
	handler := newTestServerWith(t, Options{
		Resolver:       &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}},
		AllowedOrigins: []string{"*"},
	})
	rec, _ := doGetWith(t, handler, "/v1/works/RJ1", map[string]string{"Origin": "https://anything.example"})
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("allow-origin = %q, want *", got)
	}
}

func TestAuthDisabledWithoutToken(t *testing.T) {
	handler := newTestServer(t, &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}})
	rec, _ := doGet(t, handler, "/v1/works/RJ1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 with no token configured", rec.Code)
	}
}

func TestAuthRequiresBearerToken(t *testing.T) {
	const token = "s3cret-token-value"
	handler := newTestServerWith(t, Options{
		Resolver: &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}},
		Token:    token,
	})

	rec, body := doGet(t, handler, "/v1/works/RJ1")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if got := rec.Header().Get("WWW-Authenticate"); !containsSubstring(got, "Bearer") {
		t.Errorf("WWW-Authenticate = %q", got)
	}
	errBlock, _ := body["error"].(map[string]any)
	if errBlock["code"] != core.CodeUnauthorized {
		t.Errorf("error code = %v, want %s", errBlock["code"], core.CodeUnauthorized)
	}

	// A wrong token is the same 401 as a missing one: the response must not
	// confirm that a guess was close.
	rec, _ = doGetWith(t, handler, "/v1/works/RJ1", map[string]string{"Authorization": "Bearer wrong-token"})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong token status = %d, want 401", rec.Code)
	}

	// A non-Bearer scheme is rejected rather than ignored.
	rec, _ = doGetWith(t, handler, "/v1/works/RJ1", map[string]string{"Authorization": "Basic " + token})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("basic auth status = %d, want 401", rec.Code)
	}

	// The correct token, with the scheme matched case-insensitively.
	rec, _ = doGetWith(t, handler, "/v1/works/RJ1", map[string]string{"Authorization": "bearer " + token})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200", rec.Code)
	}

	// The health probe cannot carry a token, so it stays open.
	rec, _ = doGet(t, handler, "/healthz")
	if rec.Code != http.StatusOK {
		t.Errorf("healthz status = %d, want 200", rec.Code)
	}
}

func containsSubstring(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

func TestRawParameterIsPropagated(t *testing.T) {
	resolver := &fakeResolver{works: map[string]*core.Work{"RJ1": sampleWork()}}
	handler := newTestServer(t, resolver)

	doGet(t, handler, "/v1/works/RJ1?raw=1")
	if !resolver.opts.IncludeRaw {
		t.Error("raw=1 should set IncludeRaw")
	}

	doGet(t, handler, "/v1/works/RJ1")
	if resolver.opts.IncludeRaw {
		t.Error("IncludeRaw should default to false")
	}

	rec, _ := doGet(t, handler, "/v1/works/RJ1?raw=nope")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestRawPayloadIsEmbeddedNotEscaped(t *testing.T) {
	work := sampleWork()
	work.Raw = []byte(`{"workno":"RJ01203791","nested":{"a":1}}`)
	resolver := &fakeResolver{works: map[string]*core.Work{"RJ1": work}}
	handler := newTestServer(t, resolver)

	rec, body := doGet(t, handler, "/v1/works/RJ1?raw=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	raw, ok := body["raw"].(map[string]any)
	if !ok {
		t.Fatalf("raw should be a JSON object, got %T", body["raw"])
	}
	if raw["workno"] != "RJ01203791" {
		t.Errorf("raw.workno = %v", raw["workno"])
	}
}
