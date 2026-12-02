package genre

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rosystain/dlma-api/internal/httpx"
)

// DefaultBaseURL is the site the table is scraped from.
const DefaultBaseURL = "https://www.dlsite.com"

// FetcherOptions configures a Fetcher.
type FetcherOptions struct {
	// BaseURL overrides the site (tests point this at an httptest server).
	BaseURL string
	// Floors is the set of floors to crawl. Empty means DefaultFloors.
	Floors []string
	// Limits bounds what a single page may contain.
	Limits ParseLimits
	// Timeout bounds one whole locale's crawl, not one request.
	Timeout time.Duration
}

// Fetcher crawls the genre list pages.
//
// It never writes anything: a refresh decides what to do with the result.
type Fetcher struct {
	client  *httpx.Client
	baseURL string
	floors  []string
	limits  ParseLimits
	timeout time.Duration
}

// NewFetcher builds a Fetcher. The client carries the process-wide rate budget,
// so crawling here counts against the same 2 requests/second as every other
// upstream call.
func NewFetcher(client *httpx.Client, opts FetcherOptions) *Fetcher {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	floors := opts.Floors
	if len(floors) == 0 {
		floors = DefaultFloors
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	return &Fetcher{
		client:  client,
		baseURL: base,
		floors:  append([]string(nil), floors...),
		limits:  opts.Limits.withDefaults(),
		timeout: timeout,
	}
}

// FloorResult is the outcome of crawling one floor for one locale.
type FloorResult struct {
	Floor   string
	Entries []pageEntry
	// Sidebar holds codes only the page's popular-genre sidebar listed. They are
	// carried separately because they are weaker evidence than the category lists.
	Sidebar []pageEntry
	Err     error
}

// LocaleResult is the outcome of crawling every floor for one locale.
type LocaleResult struct {
	Locale Locale
	Floors []FloorResult
	// Err is set when a required (tab) floor failed, which makes the whole
	// locale unusable.
	Err error
}

// OK reports whether the locale produced usable data.
func (r LocaleResult) OK() bool { return r.Err == nil }

// Warnings describes the non-fatal problems of this locale.
func (r LocaleResult) Warnings() []string {
	var out []string
	for _, f := range r.Floors {
		if f.Err != nil {
			out = append(out, fmt.Sprintf("%s/%s: %v", r.Locale, f.Floor, f.Err))
		}
	}
	return out
}

// Entries returns every successfully parsed entry, across floors.
func (r LocaleResult) Entries() []pageEntry {
	var out []pageEntry
	for _, f := range r.Floors {
		if f.Err == nil {
			out = append(out, f.Entries...)
		}
	}
	return out
}

// SidebarEntries returns the sidebar-only codes across floors.
func (r LocaleResult) SidebarEntries() []pageEntry {
	var out []pageEntry
	for _, f := range r.Floors {
		if f.Err == nil {
			out = append(out, f.Sidebar...)
		}
	}
	return out
}

// FetchLocale crawls every floor for one locale.
//
// Required floors are the group tab floors (home, maniax, girls, bl): those pages
// carry the bulk of the catalogue and their failure means the crawl cannot be
// trusted. Sub-floors are best-effort; they occasionally contribute a code the tab
// floor omits (491 is listed under /soft but not under /home), so losing one
// degrades completeness without invalidating the result.
func (f *Fetcher) FetchLocale(ctx context.Context, loc Locale) LocaleResult {
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	res := LocaleResult{Locale: loc, Floors: make([]FloorResult, 0, len(f.floors))}

	for _, floor := range f.floors {
		parsed, err := f.fetchFloor(ctx, floor, loc)
		res.Floors = append(res.Floors, FloorResult{
			Floor:   floor,
			Entries: parsed.entries,
			Sidebar: parsed.sidebar,
			Err:     err,
		})
		if err != nil && isTabFloor(floor) {
			res.Err = fmt.Errorf("required floor %s failed: %w", floor, err)
			return res
		}
	}
	return res
}

// FetchAll crawls the given locales in order. Crawling is sequential on purpose:
// the rate budget is shared, so parallel crawls would only queue and make a
// failure harder to attribute.
func (f *Fetcher) FetchAll(ctx context.Context, locales []Locale) []LocaleResult {
	out := make([]LocaleResult, 0, len(locales))
	for _, loc := range locales {
		out = append(out, f.FetchLocale(ctx, loc))
		if ctx.Err() != nil {
			break
		}
	}
	return out
}

// URL builds the page URL for a floor and locale.
func (f *Fetcher) URL(floor string, loc Locale) string {
	u := f.baseURL + "/" + floor + "/genre/list"
	if q := LocaleQuery[loc]; q != "" {
		u += "?locale=" + q
	}
	return u
}

// floorPage is what one parsed page contributes.
type floorPage struct {
	entries []pageEntry
	sidebar []pageEntry
}

// fetchFloor performs one page request and parses it.
func (f *Fetcher) fetchFloor(ctx context.Context, floor string, loc Locale) (floorPage, error) {
	resp, err := f.client.Get(ctx, f.URL(floor, loc))
	if err != nil {
		var statusErr *httpx.StatusError
		if errors.As(err, &statusErr) && statusErr.Status == http.StatusNotFound {
			return floorPage{}, fmt.Errorf("floor %s has no genre list (HTTP 404)", floor)
		}
		return floorPage{}, err
	}
	parsed, err := ParseListPage(floor, loc, resp.Body, f.limits)
	if err != nil {
		return floorPage{}, err
	}
	return floorPage{entries: parsed.Entries, sidebar: parsed.Sidebar}, nil
}

func isTabFloor(floor string) bool {
	for _, g := range Groups {
		if TabFloor[g] == floor {
			return true
		}
	}
	return false
}
