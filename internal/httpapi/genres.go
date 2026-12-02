package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rosystain/dlma-api/internal/core"
	"github.com/rosystain/dlma-api/internal/genre"
)

// GenreSource is what the genre handler needs from the genre package.
//
// It is an interface rather than the concrete *genre.Refresher so the HTTP layer
// can be tested without a fetcher or a config directory, and so the dependency runs
// in one direction only.
type GenreSource interface {
	// Table returns the current snapshot, or nil when none exists yet.
	Table() *genre.Table
	// Candidate returns a quarantined table, or nil.
	Candidate() *genre.Table
	// Refresh runs a pass. It is expected to be safe to call concurrently; a
	// second concurrent call may simply be skipped.
	Refresh(ctx context.Context, opts genre.RefreshOptions) *genre.Result
	// LastResult reports the most recent pass, or nil.
	LastResult() *genre.Result
}

// GenreResponse is the body of GET /v1/genres.
type GenreResponse struct {
	SchemaVersion int            `json:"schema_version"`
	GeneratedAt   string         `json:"generated_at"`
	Freshness     GenreFreshness `json:"freshness"`
	Source        genre.Source   `json:"source"`
	Digest        string         `json:"digest"`
	Count         int            `json:"count"`
	Items         []GenreItem    `json:"items"`
	// Missing lists requested codes the table does not contain, so a caller can
	// tell "no match" from "typo in the query".
	Missing []string `json:"missing,omitempty"`
	// Candidate describes a quarantined refresh, when one is waiting for review.
	Candidate *GenreCandidate `json:"candidate,omitempty"`
	// Refresh reports what a ?refresh=1 request did.
	Refresh  *GenreRefreshInfo `json:"refresh,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
}

// GenreItem is one entry, flattened for the requested locale.
//
// Name and Category are the convenience fields a caller filtering by locale
// wants; Names and Categories keep every language so a consumer can cache the
// whole table from one request.
type GenreItem struct {
	Code       string           `json:"code"`
	Name       string           `json:"name"`
	Category   string           `json:"category"`
	Groups     []genre.Group    `json:"groups"`
	Names      genre.Names      `json:"names"`
	Categories genre.Categories `json:"categories"`
	Floors     genre.Floors     `json:"floors"`
	Retired    bool             `json:"retired,omitempty"`
}

// GenreFreshness tells a consumer whether the table is current without having to
// parse timestamps itself.
type GenreFreshness struct {
	CheckedAt        string `json:"checked_at"`
	AgeSeconds       int64  `json:"age_seconds"`
	StaleAfterSecond int64  `json:"stale_after_seconds"`
	Stale            bool   `json:"stale"`
	LastFullSyncAt   string `json:"last_full_sync_at,omitempty"`
}

// GenreCandidate describes a quarantined refresh.
type GenreCandidate struct {
	Reason      string `json:"reason,omitempty"`
	Count       int    `json:"count"`
	Digest      string `json:"digest,omitempty"`
	GeneratedAt string `json:"generated_at,omitempty"`
	Hint        string `json:"hint"`
}

// GenreRefreshInfo reports the outcome of a triggered refresh.
type GenreRefreshInfo struct {
	Outcome    string         `json:"outcome"`
	Reason     string         `json:"reason,omitempty"`
	Locales    []genre.Locale `json:"locales_fetched,omitempty"`
	Added      []string       `json:"added,omitempty"`
	Removed    []string       `json:"removed,omitempty"`
	Renamed    []string       `json:"renamed,omitempty"`
	DurationMS int64          `json:"duration_ms"`
}

// MaxGenreCodes bounds a ?code= query. The table is small, but an unbounded list
// would still be a way to make the service do pointless work.
const MaxGenreCodes = 100

// genreRefreshTimeout bounds a ?refresh=1&wait=1 request. A full three-language
// crawl is 39 pages at 2 requests/second, so this has to be generous; the value is
// a ceiling, not an expectation.
const genreRefreshTimeout = 3 * time.Minute

// handleGenres serves the genre table.
func (s *Server) handleGenres(w http.ResponseWriter, r *http.Request) {
	if s.genres == nil {
		s.writeError(w, r, core.NewGenreUnavailable("the genre table is not configured"))
		return
	}

	q := r.URL.Query()
	opts, err := parseGenreQuery(q)
	if err != nil {
		s.writeError(w, r, err)
		return
	}

	// A refresh is requested before reading so that ?refresh=1&wait=1 returns the
	// new table rather than the one it just replaced.
	var refreshInfo *GenreRefreshInfo
	if opts.refresh {
		refreshInfo = s.runGenreRefresh(r, opts.wait)
	}

	table := s.genres.Table()
	if table == nil {
		err := core.NewGenreUnavailable("the table has not been built yet")
		if refreshInfo != nil {
			err = err.WithDetail("refresh", refreshInfo.Outcome)
		}
		w.Header().Set("Retry-After", "5")
		s.writeError(w, r, err)
		return
	}

	resp := s.buildGenreResponse(table, opts, refreshInfo)

	// A conditional request that matches is worth answering with 304: consumers
	// can then skip rewriting their local copy entirely.
	etag := `"` + resp.Digest + `"`
	w.Header().Set("ETag", etag)
	if match := r.Header.Get("If-None-Match"); match != "" && etagMatches(match, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	// A single requested code that does not exist is a 404, not an empty list:
	// the caller asked about one thing and the answer is "no such thing".
	if len(opts.codes) == 1 && len(resp.Items) == 0 && resp.Missing != nil {
		s.writeError(w, r, core.NewGenreNotFound(opts.codes[0]))
		return
	}

	s.writeJSON(w, http.StatusOK, resp)
}

// genreQuery is the parsed form of the request.
type genreQuery struct {
	locale         genre.Locale
	hasLocale      bool
	groups         []genre.Group
	floors         []string
	codes          []string
	includeRetired bool
	refresh        bool
	wait           bool
}

func parseGenreQuery(q map[string][]string) (genreQuery, error) {
	var out genreQuery

	if v := firstValue(q, "locale"); v != "" {
		loc, err := genre.ParseLocale(v)
		if err != nil {
			return out, core.NewBadRequest("locale", "must be ja, zh or en")
		}
		out.locale, out.hasLocale = loc, true
	}

	for _, raw := range splitList(q["group"]) {
		g, err := genre.ParseGroup(raw)
		if err != nil {
			return out, core.NewBadRequest("group", "must be all_ages, adult, otome or bl")
		}
		out.groups = append(out.groups, g)
	}

	for _, raw := range splitList(q["floor"]) {
		if _, ok := genre.GroupOfFloor(raw); !ok {
			return out, core.NewBadRequest("floor", "unknown floor "+raw)
		}
		out.floors = append(out.floors, raw)
	}

	for _, raw := range splitList(q["code"]) {
		if !isGenreCode(raw) {
			return out, core.NewBadRequest("code", "must be a 3-4 digit genre code, got "+raw)
		}
		out.codes = append(out.codes, raw)
	}
	if len(out.codes) > MaxGenreCodes {
		return out, core.NewBadRequest("code", "at most "+strconv.Itoa(MaxGenreCodes)+" codes may be requested")
	}

	if v := firstValue(q, "include_retired"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return out, core.NewBadRequest("include_retired", "must be true or false")
		}
		out.includeRetired = on
	}
	if v := firstValue(q, "refresh"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return out, core.NewBadRequest("refresh", "must be true or false")
		}
		out.refresh = on
	}
	if v := firstValue(q, "wait"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return out, core.NewBadRequest("wait", "must be true or false")
		}
		out.wait = on
	}
	return out, nil
}

// runGenreRefresh triggers a refresh, optionally waiting for it.
//
// A refresh that fails still leaves a usable table, so failure is reported in the
// response body rather than as an HTTP error: the caller asked for a table, and a
// stale table plus a warning is a better answer than a 5xx.
func (s *Server) runGenreRefresh(r *http.Request, wait bool) *GenreRefreshInfo {
	opts := genre.RefreshOptions{
		Locales:            s.genreLocales,
		DetectLocale:       s.genreDetectLocale,
		MaxAdded:           s.genreMaxAdded,
		MaxRemovedPct:      s.genreMaxRemovedPct,
		FullResyncInterval: s.genreFullResync,
	}

	if !wait {
		// Fire and forget. The context must not be the request's: it is cancelled
		// as soon as the response is written, which would abort the crawl.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), genreRefreshTimeout)
			defer cancel()
			s.genres.Refresh(ctx, opts)
		}()
		return &GenreRefreshInfo{Outcome: "started"}
	}

	ctx, cancel := context.WithTimeout(r.Context(), genreRefreshTimeout)
	defer cancel()
	res := s.genres.Refresh(ctx, opts)
	if res == nil {
		return &GenreRefreshInfo{Outcome: "unknown"}
	}
	return &GenreRefreshInfo{
		Outcome:    string(res.Outcome),
		Reason:     res.Reason,
		Locales:    res.LocalesFetched,
		Added:      res.Added,
		Removed:    res.Removed,
		Renamed:    res.Renamed,
		DurationMS: res.Duration.Milliseconds(),
	}
}

// buildGenreResponse projects the table onto the wire shape.
func (s *Server) buildGenreResponse(t *genre.Table, q genreQuery, refreshInfo *GenreRefreshInfo) GenreResponse {
	filter := genre.Filter{
		Codes:          q.codes,
		Groups:         q.groups,
		Floors:         q.floors,
		IncludeRetired: q.includeRetired,
	}
	entries := t.Select(filter)

	items := make([]GenreItem, 0, len(entries))
	for _, e := range entries {
		item := GenreItem{
			Code:       e.Code,
			Groups:     e.Groups,
			Names:      e.Names,
			Categories: e.Categories,
			Floors:     e.Floors,
			Retired:    e.Retired,
		}
		// The flattened fields follow the requested locale, falling back to
		// Japanese. Without a locale they are the Japanese values, which is what
		// the site treats as canonical.
		if q.hasLocale {
			item.Name = e.Name(q.locale)
			item.Category = e.Category(q.locale)
		} else {
			item.Name = e.Name(genre.LocaleJA)
			item.Category = e.Category(genre.LocaleJA)
		}
		items = append(items, item)
	}

	// Missing is only meaningful when specific codes were asked for, and it is
	// resolved against the whole table rather than the filtered set: a code that
	// exists but was excluded by a group or floor filter is not missing, it is
	// simply not part of the answer.
	var missing []string
	if len(q.codes) > 0 {
		for _, c := range q.codes {
			if _, ok := t.ByCode(c); !ok {
				missing = append(missing, c)
			}
		}
	}

	now := time.Now()
	age := t.Age(now)
	resp := GenreResponse{
		SchemaVersion: core.SchemaVersion,
		GeneratedAt:   t.GeneratedAt,
		Freshness: GenreFreshness{
			CheckedAt:        t.CheckedAt,
			AgeSeconds:       int64(age.Seconds()),
			StaleAfterSecond: int64(s.genreRefresh.Seconds()),
			Stale:            t.Stale(now, s.genreRefresh),
			LastFullSyncAt:   t.LastFullSyncAt,
		},
		Source:  t.Source,
		Digest:  t.Digest,
		Count:   len(items),
		Items:   items,
		Missing: missing,
		Refresh: refreshInfo,
	}

	if cand := s.genres.Candidate(); cand != nil {
		resp.Candidate = &GenreCandidate{
			Count:       cand.LiveCount(),
			Digest:      cand.Digest,
			GeneratedAt: cand.GeneratedAt,
			Hint: "a refresh produced a change too large to apply automatically; " +
				"review it with `dlma-api -genres-check`, then apply with `dlma-api -genres-promote` " +
				"or delete config/genres.candidate.json to reject it",
		}
		if last := s.genres.LastResult(); last != nil && last.Outcome == genre.OutcomeQuarantined {
			resp.Candidate.Reason = last.Reason
		}
	}

	if last := s.genres.LastResult(); last != nil {
		resp.Warnings = last.Warnings
	}
	return resp
}

// ── helpers ─────────────────────────────────────────────────────────────────

func firstValue(q map[string][]string, key string) string {
	if values, ok := q[key]; ok && len(values) > 0 {
		return strings.TrimSpace(values[0])
	}
	return ""
}

// splitList accepts both repeated parameters and comma-separated lists, matching
// how /v1/works handles ids.
func splitList(values []string) []string {
	var out []string
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func isGenreCode(raw string) bool {
	if len(raw) < 3 || len(raw) > 4 {
		return false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// etagMatches implements the weak comparison If-None-Match requires.
func etagMatches(header, etag string) bool {
	if header == "*" {
		return true
	}
	for _, part := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(part)
		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == etag {
			return true
		}
	}
	return false
}
