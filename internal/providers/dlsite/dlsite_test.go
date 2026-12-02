package dlsite

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rosystain/dlma-api/internal/core"
	"github.com/rosystain/dlma-api/internal/httpx"
)

// fakeUpstream stands in for dlsite.com.
//
// It records how many requests reached each endpoint so tests can assert on
// retry behaviour and on the fact that the page is not fetched when it is not
// needed.
type fakeUpstream struct {
	product    []byte
	page       []byte
	productHit atomic.Int32
	pageHit    atomic.Int32
	// productStatus / pageStatus override the response code when non-zero.
	productStatus int
	pageStatus    int
	server        *httptest.Server
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{
		product: readFixture(t, "product_rj_audio.json"),
		page:    readFixture(t, "page_audio.html"),
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/api/=/product.json"):
			f.productHit.Add(1)
			if f.productStatus != 0 {
				w.WriteHeader(f.productStatus)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(f.product)
		case strings.Contains(r.URL.Path, "/work/=/product_id/"):
			f.pageHit.Add(1)
			if f.pageStatus != 0 {
				w.WriteHeader(f.pageStatus)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(f.page)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

// newTestProvider builds a provider pointed at the fake upstream with retries and
// backoff tuned for fast tests.
func newTestProvider(t *testing.T, f *fakeUpstream, mode string) *Provider {
	t.Helper()
	client := httpx.NewClient(httpx.Config{
		UserAgent:    "dlma-api-test",
		Timeout:      2 * time.Second,
		MaxRetries:   2,
		Backoff:      time.Millisecond,
		MaxBackoff:   time.Millisecond,
		MaxRedirects: 3,
		Limiter:      httpx.NewLimiter(httpx.LimiterConfig{}),
	})
	return New(client, Options{
		BaseURL:         f.server.URL,
		Floor:           "maniax",
		DescriptionMode: mode,
	})
}

func TestFetchFull(t *testing.T) {
	f := newFakeUpstream(t)
	p := newTestProvider(t, f, DescriptionFull)

	work, err := p.Fetch(context.Background(), "RJ01203791")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if work.DescriptionSource != "html" {
		t.Errorf("description_source = %q, want html", work.DescriptionSource)
	}
	if len(work.Sections) != 2 {
		t.Errorf("sections = %d, want 2", len(work.Sections))
	}
	if got := f.productHit.Load(); got != 1 {
		t.Errorf("product.json hits = %d, want 1", got)
	}
	if got := f.pageHit.Load(); got != 1 {
		t.Errorf("page hits = %d, want 1", got)
	}
}

func TestFetchSummarySkipsThePage(t *testing.T) {
	f := newFakeUpstream(t)
	p := newTestProvider(t, f, DescriptionSummary)

	work, err := p.Fetch(context.Background(), "RJ01203791")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if work.DescriptionSource != "summary" {
		t.Errorf("description_source = %q, want summary", work.DescriptionSource)
	}
	if got := f.pageHit.Load(); got != 0 {
		t.Errorf("page should not be fetched in summary mode, got %d hits", got)
	}
}

func TestFetchNoneSkipsThePage(t *testing.T) {
	f := newFakeUpstream(t)
	p := newTestProvider(t, f, DescriptionNone)

	if _, err := p.Fetch(context.Background(), "RJ01203791"); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := f.pageHit.Load(); got != 0 {
		t.Errorf("page should not be fetched in none mode, got %d hits", got)
	}
}

func TestPageFailureDegradesInsteadOfFailing(t *testing.T) {
	f := newFakeUpstream(t)
	f.pageStatus = http.StatusInternalServerError
	p := newTestProvider(t, f, DescriptionFull)

	work, err := p.Fetch(context.Background(), "RJ01203791")
	if err != nil {
		t.Fatalf("a page failure must not fail the request: %v", err)
	}
	if work.DescriptionSource != "summary" {
		t.Errorf("description_source = %q, want summary", work.DescriptionSource)
	}
	if work.Description != work.Summary {
		t.Errorf("description should fall back to the summary")
	}
}

func TestUnknownWorkReturnsNotFound(t *testing.T) {
	f := newFakeUpstream(t)
	f.product = readFixture(t, "product_empty.json")
	p := newTestProvider(t, f, DescriptionSummary)

	_, err := p.Fetch(context.Background(), "RJ99999999")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !core.IsNotFound(err) {
		t.Fatalf("error = %v, want work_not_found", err)
	}
	// A 200-with-[] answer must not be retried: only one hit.
	if got := f.productHit.Load(); got != 1 {
		t.Errorf("product.json hits = %d, want 1 (no retry on an empty result)", got)
	}
}

func TestPlaceholderRecordIsNotFound(t *testing.T) {
	f := newFakeUpstream(t)
	// DLsite answers some removed works with a record that carries neither a
	// workno nor a title.
	f.product = []byte(`[{"price":110,"work_name":""}]`)
	p := newTestProvider(t, f, DescriptionSummary)

	_, err := p.Fetch(context.Background(), "RJ99999999")
	if !core.IsNotFound(err) {
		t.Fatalf("error = %v, want work_not_found", err)
	}
}

func TestServerErrorIsRetriedThenReported(t *testing.T) {
	f := newFakeUpstream(t)
	f.productStatus = http.StatusBadGateway
	p := newTestProvider(t, f, DescriptionSummary)

	_, err := p.Fetch(context.Background(), "RJ01203791")
	if err == nil {
		t.Fatal("expected an error")
	}
	apiErr := core.AsAPIError(err)
	if apiErr.Code != core.CodeUpstreamError {
		t.Errorf("code = %q, want upstream_error", apiErr.Code)
	}
	if apiErr.Status != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", apiErr.Status)
	}
	// One initial attempt plus two retries.
	if got := f.productHit.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
}

func TestClientErrorIsNotRetried(t *testing.T) {
	f := newFakeUpstream(t)
	f.productStatus = http.StatusForbidden
	p := newTestProvider(t, f, DescriptionSummary)

	_, err := p.Fetch(context.Background(), "RJ01203791")
	if err == nil {
		t.Fatal("expected an error")
	}
	// 403 must never be retried.
	if got := f.productHit.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1 (4xx must not be retried)", got)
	}
}

func TestNonJSONResponseIsAnUpstreamError(t *testing.T) {
	f := newFakeUpstream(t)
	f.product = []byte("<!DOCTYPE html><html><body>challenge</body></html>")
	p := newTestProvider(t, f, DescriptionSummary)

	_, err := p.Fetch(context.Background(), "RJ01203791")
	apiErr := core.AsAPIError(err)
	if apiErr.Code != core.CodeUpstreamError {
		t.Errorf("code = %q, want upstream_error", apiErr.Code)
	}
}

func TestInvalidIDIsRejectedBeforeAnyRequest(t *testing.T) {
	f := newFakeUpstream(t)
	p := newTestProvider(t, f, DescriptionSummary)

	_, err := p.Fetch(context.Background(), "not-an-id")
	if err == nil {
		t.Fatal("expected an error")
	}
	apiErr := core.AsAPIError(err)
	if apiErr.Status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", apiErr.Status)
	}
	if f.productHit.Load() != 0 {
		t.Error("no upstream request should be made for an invalid id")
	}
}

func TestPageIsRequestedFromTheRecordFloor(t *testing.T) {
	// A comic record reports site_id=books; the page must be requested from
	// /books, not the configured /maniax default, because /maniax redirects.
	f := newFakeUpstream(t)
	f.product = readFixture(t, "product_bj_comic.json")
	f.page = readFixture(t, "page_comic.html")

	var gotPath atomic.Value
	f.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/work/=/product_id/") {
			gotPath.Store(r.URL.Path)
			_, _ = w.Write(readFixture(t, "page_comic.html"))
			return
		}
		_, _ = w.Write(readFixture(t, "product_bj_comic.json"))
	})

	p := newTestProvider(t, f, DescriptionFull)
	if _, err := p.Fetch(context.Background(), "BJ01008327"); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	path, _ := gotPath.Load().(string)
	if !strings.HasPrefix(path, "/books/") {
		t.Errorf("page requested from %q, want the /books floor", path)
	}
}

func TestTranslationChildKeepsRequestedID(t *testing.T) {
	f := newFakeUpstream(t)
	f.product = readFixture(t, "product_translated_child.json")
	p := newTestProvider(t, f, DescriptionSummary)

	work, err := p.Fetch(context.Background(), "RJ01723457")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if work.SourceID != "RJ01723457" {
		t.Errorf("source_id = %q, want the requested id", work.SourceID)
	}
	if work.Extra["original_work_id"] != "RJ01677732" {
		t.Errorf("original_work_id = %v", work.Extra["original_work_id"])
	}
}

func TestFetchWithModeOverridesTheDefault(t *testing.T) {
	f := newFakeUpstream(t)
	p := newTestProvider(t, f, DescriptionSummary)

	work, err := p.FetchWithOptions(context.Background(), "RJ01203791", core.FetchOptions{Description: DescriptionNone})
	if err != nil {
		t.Fatalf("FetchWithOptions: %v", err)
	}
	if work.Description != "" {
		t.Errorf("description should be empty in none mode, got %q", work.Description)
	}
}

func TestRawPayloadIsOptIn(t *testing.T) {
	f := newFakeUpstream(t)
	p := newTestProvider(t, f, DescriptionSummary)

	work, err := p.Fetch(context.Background(), "RJ01203791")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(work.Raw) != 0 {
		t.Errorf("raw payload should not be attached by default, got %d bytes", len(work.Raw))
	}

	work, err = p.FetchWithOptions(context.Background(), "RJ01203791", core.FetchOptions{
		Description: DescriptionSummary,
		IncludeRaw:  true,
	})
	if err != nil {
		t.Fatalf("FetchWithOptions: %v", err)
	}
	if len(work.Raw) == 0 {
		t.Fatal("raw payload should be attached when requested")
	}
	if !strings.Contains(string(work.Raw), "RJ01203791") {
		t.Errorf("raw payload does not look like the record: %s", string(work.Raw)[:80])
	}
}
