// Package httpapi exposes the metadata service over HTTP.
//
// The layer is intentionally thin: it parses the request, delegates to a
// Resolver, and serialises the result. All source-specific behaviour lives in
// providers, so adding a site never touches this package.
package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rosystain/dlma-api/internal/core"
	"github.com/rosystain/dlma-api/internal/genre"
)

// MaxBatchIDs bounds a single /v1/works?ids= call. Each identifier costs at
// least one upstream request, and the service is rate limited by the source, so a
// large batch would simply queue.
const MaxBatchIDs = 20

// Resolver and ResolveOptions come from the core package: the HTTP layer must
// depend on the same contract the cache-backed implementation satisfies.
type (
	Resolver       = core.Resolver
	ResolveOptions = core.ResolveOptions
)

// Server holds the handlers' dependencies.
type Server struct {
	resolver Resolver
	logger   *slog.Logger
	version  string
	// descriptionDefault is used when a request does not override it.
	descriptionDefault string

	// token, when non-empty, is required as a bearer credential. Empty disables
	// authentication; see auth() in middleware.go.
	token string
	// allowedOrigins is the CORS allow-list. Empty sends no CORS headers.
	allowedOrigins []string

	// Genre table. A nil genres source disables /v1/genres with a 503 rather
	// than a panic, so the work endpoints keep working when the table is not
	// configured.
	genres             GenreSource
	genreRefresh       time.Duration
	genreFullResync    time.Duration
	genreLocales       []genre.Locale
	genreDetectLocale  genre.Locale
	genreMaxAdded      int
	genreMaxRemovedPct int
}

// Options configures a Server.
type Options struct {
	Resolver           Resolver
	Logger             *slog.Logger
	Version            string
	DescriptionDefault string

	// Token enables bearer-token authentication when non-empty. The default bind
	// is every interface, so this is the boundary that matters.
	Token string
	// AllowedOrigins is the CORS allow-list. Empty sends no CORS headers, so a
	// browser on another origin cannot read responses.
	AllowedOrigins []string

	// Genres is the genre table source. Nil disables the endpoint.
	Genres GenreSource
	// GenreRefresh is how old the table may get before it is reported stale.
	GenreRefresh time.Duration
	// GenreFullResync is passed to a triggered refresh so it knows when to
	// re-fetch every language.
	GenreFullResync time.Duration
	// GenreLocales and GenreDetectLocale describe what a refresh should fetch.
	GenreLocales      []genre.Locale
	GenreDetectLocale genre.Locale
	// GenreMaxAdded and GenreMaxRemovedPct are the quarantine thresholds.
	GenreMaxAdded      int
	GenreMaxRemovedPct int
}

// New builds a Server.
func New(opts Options) *Server {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	desc := opts.DescriptionDefault
	if desc == "" {
		desc = "full"
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	refresh := opts.GenreRefresh
	if refresh <= 0 {
		refresh = 168 * time.Hour
	}
	locales := opts.GenreLocales
	if len(locales) == 0 {
		locales = genre.Locales
	}
	detect := opts.GenreDetectLocale
	if detect == "" {
		detect = genre.LocaleJA
	}
	return &Server{
		resolver:           opts.Resolver,
		logger:             logger,
		version:            version,
		descriptionDefault: desc,

		token:          opts.Token,
		allowedOrigins: opts.AllowedOrigins,

		genres:             opts.Genres,
		genreRefresh:       refresh,
		genreFullResync:    opts.GenreFullResync,
		genreLocales:       locales,
		genreDetectLocale:  detect,
		genreMaxAdded:      opts.GenreMaxAdded,
		genreMaxRemovedPct: opts.GenreMaxRemovedPct,
	}
}

// Handler returns the fully wired HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/works/{id}", s.handleWork)
	mux.HandleFunc("GET /v1/works", s.handleBatch)
	mux.HandleFunc("GET /v1/genres", s.handleGenres)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	return withMiddleware(mux, s.logger, s.token, s.allowedOrigins)
}

// ── handlers ────────────────────────────────────────────────────────────────

func (s *Server) handleWork(w http.ResponseWriter, r *http.Request) {
	rawID := r.PathValue("id")

	opts, err := s.parseOptions(r.URL.Query())
	if err != nil {
		s.writeError(w, r, err)
		return
	}

	work, cached, err := s.resolver.Resolve(r.Context(), rawID, opts)
	if err != nil {
		s.writeError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, buildResponse(work, cached))
}

func (s *Server) handleBatch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	ids := splitIDs(query.Get("ids"))
	if len(ids) == 0 {
		s.writeError(w, r, core.NewBadRequest("ids", "at least one identifier is required"))
		return
	}
	if len(ids) > MaxBatchIDs {
		s.writeError(w, r, core.NewTooManyIDs(len(ids), MaxBatchIDs))
		return
	}

	opts, err := s.parseOptions(query)
	if err != nil {
		s.writeError(w, r, err)
		return
	}

	items := make([]WorkResponse, 0, len(ids))
	failures := map[string]ErrorEnvelope{}
	seen := map[string]bool{}

	for _, id := range ids {
		key := strings.ToUpper(strings.TrimSpace(id))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true

		work, cached, resolveErr := s.resolver.Resolve(r.Context(), id, opts)
		if resolveErr != nil {
			apiErr := core.AsAPIError(resolveErr)
			failures[id] = ErrorEnvelope{Error: apiErr}
			continue
		}
		items = append(items, buildResponse(work, cached))
	}

	status := http.StatusOK
	if len(items) == 0 && len(failures) > 0 {
		// Every identifier failed: report a failing status so naive clients do
		// not treat an all-error batch as success.
		status = http.StatusNotFound
		if hasStatus(failures, http.StatusBadRequest) {
			status = http.StatusBadRequest
		} else if hasStatus(failures, http.StatusBadGateway) {
			status = http.StatusBadGateway
		}
	}

	body := BatchResponse{
		SchemaVersion: core.SchemaVersion,
		Items:         items,
		Errors:        failures,
	}
	if body.Errors == nil {
		body.Errors = map[string]ErrorEnvelope{}
	}
	s.writeJSON(w, status, body)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	body := map[string]any{
		"status":         "ok",
		"version":        s.version,
		"schema_version": core.SchemaVersion,
	}
	// The genre table's state is reported here so a monitor can alert on "no
	// table" or "candidate waiting" without pulling the whole table down.
	body["genres"] = s.genreHealth()
	s.writeJSON(w, http.StatusOK, body)
}

// genreHealth summarises the genre table for /healthz. It never touches the
// network.
func (s *Server) genreHealth() map[string]any {
	if s.genres == nil {
		return map[string]any{"configured": false, "loaded": false}
	}
	out := map[string]any{"configured": true}
	t := s.genres.Table()
	if t == nil {
		out["loaded"] = false
		return out
	}
	now := time.Now()
	out["loaded"] = true
	out["count"] = t.LiveCount()
	out["generated_at"] = t.GeneratedAt
	out["checked_at"] = t.CheckedAt
	out["stale"] = t.Stale(now, s.genreRefresh)
	out["digest"] = t.Digest
	if last := s.genres.LastResult(); last != nil {
		out["last_refresh"] = string(last.Outcome)
	}
	out["candidate"] = s.genres.Candidate() != nil
	return out
}

// ── request helpers ─────────────────────────────────────────────────────────

// parseOptions validates the query parameters shared by both routes.
func (s *Server) parseOptions(q map[string][]string) (ResolveOptions, error) {
	opts := ResolveOptions{Description: s.descriptionDefault}

	if values, ok := q["description"]; ok && len(values) > 0 {
		switch values[0] {
		case "", "default":
		case "full", "summary", "none":
			opts.Description = values[0]
		default:
			return opts, core.NewBadRequest("description", `must be "full", "summary" or "none"`)
		}
	}

	if values, ok := q["refresh"]; ok && len(values) > 0 {
		on, err := parseBool(values[0])
		if err != nil {
			return opts, core.NewBadRequest("refresh", "must be true or false")
		}
		opts.Refresh = on
	}

	if values, ok := q["raw"]; ok && len(values) > 0 {
		on, err := parseBool(values[0])
		if err != nil {
			return opts, core.NewBadRequest("raw", "must be true or false")
		}
		opts.IncludeRaw = on
	}
	return opts, nil
}

func parseBool(raw string) (bool, error) {
	if raw == "" {
		return true, nil
	}
	return strconv.ParseBool(raw)
}

// splitIDs accepts both repeated parameters and comma-separated lists.
func splitIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func hasStatus(failures map[string]ErrorEnvelope, status int) bool {
	for _, f := range failures {
		if f.Error.Status == status {
			return true
		}
	}
	return false
}

// ── response helpers ────────────────────────────────────────────────────────

func (s *Server) writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(body); err != nil {
		// The header is already sent; log-and-drop is the only option.
		s.logger.Error("write response", "error", err)
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	apiErr := core.AsAPIError(err)

	// 5xx means something we did not anticipate or the source misbehaved: log
	// the cause. 4xx is the caller's problem and is not worth a stack trace.
	level := slog.LevelInfo
	if apiErr.Status >= 500 {
		level = slog.LevelError
	}
	s.logger.Log(r.Context(), level, "request failed",
		"code", apiErr.Code, "status", apiErr.Status, "message", apiErr.Message, "error", apiErr.Err)

	s.writeJSON(w, apiErr.Status, ErrorResponse{Error: apiErr})
}

// buildResponse assembles the envelope around a work.
func buildResponse(work *core.Work, cached bool) WorkResponse {
	resp := WorkResponse{
		SchemaVersion: core.SchemaVersion,
		Fetch: FetchInfo{
			Source:    work.Source,
			SourceID:  work.SourceID,
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
			Cached:    cached,
			Sources:   sourcesFor(work),
		},
		Work: work,
	}
	if len(work.Raw) > 0 {
		resp.Raw = work.Raw
	}
	return resp
}

// sourcesFor reports which upstream endpoints contributed to this answer.
func sourcesFor(work *core.Work) []string {
	sources := []string{"product.json"}
	switch work.DescriptionSource {
	case "html":
		sources = append(sources, "html")
	case "summary":
		// The page was either not requested or yielded nothing; in both cases
		// only the JSON record is represented.
	}
	return sources
}
