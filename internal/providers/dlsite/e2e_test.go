package dlsite

// This is a cross-package end-to-end test living in the dlsite package so it can
// build a real provider over the fake upstream while still driving the exported
// HTTP handler. It proves the two halves agree on the wire format.

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rosystain/dlma-api/internal/core"
	"github.com/rosystain/dlma-api/internal/httpapi"
	"github.com/rosystain/dlma-api/internal/httpx"
	"github.com/rosystain/dlma-api/internal/service"
)

func newTestHandler(t *testing.T, f *fakeUpstream, cacheTTL time.Duration) http.Handler {
	t.Helper()

	client := httpx.NewClient(httpx.Config{
		UserAgent:  "dlma-api-test",
		Timeout:    2 * time.Second,
		MaxRetries: 0,
		Limiter:    httpx.NewLimiter(httpx.LimiterConfig{}),
	})
	provider := New(client, Options{BaseURL: f.server.URL, Floor: "maniax", DescriptionMode: "full"})

	registry := core.NewRegistry()
	registry.Register(provider)

	resolver := service.New(service.Options{
		Registry:  registry,
		CacheSize: 16,
		CacheTTL:  cacheTTL,
	})

	return httpapi.New(httpapi.Options{
		Resolver:           resolver,
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		Version:            "test",
		DescriptionDefault: "full",
	}).Handler()
}

func getJSON(t *testing.T, handler http.Handler, path string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	raw := rec.Body.String()
	var body map[string]any
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatalf("decode %s: %v\n%s", path, err, raw)
		}
	}
	return rec.Code, body, raw
}

func TestEndToEndWorkResponse(t *testing.T) {
	f := newFakeUpstream(t)
	handler := newTestHandler(t, f, time.Minute)

	status, body, raw := getJSON(t, handler, "/v1/works/RJ01203791")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", status, raw)
	}

	work := body["work"].(map[string]any)
	if work["kind"] != "audio" {
		t.Errorf("kind = %v", work["kind"])
	}
	if work["title"] != "サンプル音声作品 第一巻" {
		t.Errorf("title = %v", work["title"])
	}
	if work["released_at"] != "2024-06-13" {
		t.Errorf("released_at = %v", work["released_at"])
	}
	if work["adult"] != true {
		t.Errorf("adult = %v", work["adult"])
	}
	if work["description_source"] != "html" {
		t.Errorf("description_source = %v", work["description_source"])
	}

	creators := work["creators"].(map[string]any)
	if maker, _ := creators["maker"].([]any); len(maker) != 1 || maker[0] != "サンプルサークル" {
		t.Errorf("creators.maker = %v", creators["maker"])
	}
	if voice, _ := creators["voice"].([]any); len(voice) != 1 {
		t.Errorf("creators.voice = %v", creators["voice"])
	}

	// The service returns the source-agnostic work only; writing metadata.json is
	// the consumer's job.
	if _, ok := body["legacy"]; ok {
		t.Error("response must not carry a legacy block")
	}

	if !bytes.Contains([]byte(raw), []byte("サンプル")) {
		t.Error("response should contain raw UTF-8")
	}
}

func TestEndToEndCaching(t *testing.T) {
	f := newFakeUpstream(t)
	handler := newTestHandler(t, f, time.Minute)

	for i := 0; i < 3; i++ {
		status, body, _ := getJSON(t, handler, "/v1/works/RJ01203791")
		if status != http.StatusOK {
			t.Fatalf("request %d: status = %d", i, status)
		}
		fetch := body["fetch"].(map[string]any)
		wantCached := i > 0
		if fetch["cached"] != wantCached {
			t.Errorf("request %d: cached = %v, want %v", i, fetch["cached"], wantCached)
		}
	}

	// Three requests, one upstream round trip for each endpoint.
	if got := f.productHit.Load(); got != 1 {
		t.Errorf("product.json hits = %d, want 1", got)
	}
	if got := f.pageHit.Load(); got != 1 {
		t.Errorf("page hits = %d, want 1", got)
	}
}

func TestEndToEndRefreshBypassesCache(t *testing.T) {
	f := newFakeUpstream(t)
	handler := newTestHandler(t, f, time.Minute)

	getJSON(t, handler, "/v1/works/RJ01203791")
	_, body, _ := getJSON(t, handler, "/v1/works/RJ01203791?refresh=1")

	fetch := body["fetch"].(map[string]any)
	if fetch["cached"] != false {
		t.Error("a refreshed request must report cached=false")
	}
	if got := f.productHit.Load(); got != 2 {
		t.Errorf("product.json hits = %d, want 2", got)
	}
}

func TestEndToEndNotFound(t *testing.T) {
	f := newFakeUpstream(t)
	f.product = readFixture(t, "product_empty.json")
	handler := newTestHandler(t, f, time.Minute)

	status, body, _ := getJSON(t, handler, "/v1/works/RJ99999999")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", status)
	}
	errBlock := body["error"].(map[string]any)
	if errBlock["code"] != core.CodeWorkNotFound {
		t.Errorf("code = %v", errBlock["code"])
	}
}

func TestEndToEndInvalidID(t *testing.T) {
	f := newFakeUpstream(t)
	handler := newTestHandler(t, f, time.Minute)

	status, body, _ := getJSON(t, handler, "/v1/works/not-an-id")
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", status)
	}
	errBlock := body["error"].(map[string]any)
	if errBlock["code"] != core.CodeInvalidID {
		t.Errorf("code = %v", errBlock["code"])
	}
	if f.productHit.Load() != 0 {
		t.Error("no upstream request should be made for an invalid id")
	}
}

func TestEndToEndDescriptionModes(t *testing.T) {
	f := newFakeUpstream(t)
	handler := newTestHandler(t, f, time.Minute)

	// summary must not touch the page at all.
	status, body, _ := getJSON(t, handler, "/v1/works/RJ01203791?description=summary")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	work := body["work"].(map[string]any)
	if work["description_source"] != "summary" {
		t.Errorf("description_source = %v", work["description_source"])
	}
	if got := f.pageHit.Load(); got != 0 {
		t.Errorf("page hits = %d, want 0 for summary mode", got)
	}

	// none omits the body entirely.
	_, body, _ = getJSON(t, handler, "/v1/works/RJ01203791?description=none")
	work = body["work"].(map[string]any)
	if _, present := work["description"]; present {
		t.Errorf("description should be omitted in none mode: %v", work["description"])
	}
}

func TestEndToEndBatcPartialFailure(t *testing.T) {
	f := newFakeUpstream(t)
	handler := newTestHandler(t, f, time.Minute)

	// RJ01203791 exists in the fixture; RJ99999999 gets an empty array because the
	// fake always answers with the same body — so use an invalid id for the
	// failure side instead.
	status, body, raw := getJSON(t, handler, "/v1/works?ids=RJ01203791,bad-id")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 for partial success: %s", status, raw)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Errorf("items = %d, want 1", len(items))
	}
	errs, _ := body["errors"].(map[string]any)
	if len(errs) != 1 {
		t.Fatalf("errors = %v, want 1", errs)
	}
	if _, ok := errs["bad-id"]; !ok {
		t.Errorf("errors should be keyed by the requested id: %v", errs)
	}
}
