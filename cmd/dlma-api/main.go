// Command dlma-api serves structured metadata for catalogue identifiers.
//
// The service is a thin, cache-backed front end over provider backends. It binds
// every interface by default and enforces a shared bearer token when AUTH_TOKEN is
// set; without one it starts anyway but says so loudly, because anything that can
// reach the port can then use it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/rosystain/dlma-api/internal/config"
	"github.com/rosystain/dlma-api/internal/core"
	"github.com/rosystain/dlma-api/internal/genre"
	"github.com/rosystain/dlma-api/internal/httpapi"
	"github.com/rosystain/dlma-api/internal/httpx"
	"github.com/rosystain/dlma-api/internal/providers/dlsite"
	"github.com/rosystain/dlma-api/internal/service"
)

// version is overridable at build time:
//
//	go build -ldflags "-X main.version=1.2.3"
var version = "dev"

func main() {
	// A service with no arguments is easy to start by accident; make --help and
	// --version explicit answers instead of silently binding a port.
	flag.Usage = usage
	showVersion := flag.Bool("version", false, "print the version and exit")
	genresRefresh := flag.Bool("genres-refresh", false, "refresh the genre table once, then exit")
	genresCheck := flag.Bool("genres-check", false, "inspect the stored genre table, then exit")
	genresPromote := flag.Bool("genres-promote", false, "apply a quarantined genre table, then exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("dlma-api %s\n", version)
		return
	}

	// The one-shot genre commands share the configuration and the upstream client
	// with the server but never bind a port.
	if *genresRefresh || *genresCheck || *genresPromote {
		if err := runGenreCommand(*genresRefresh, *genresCheck, *genresPromote); err != nil {
			fmt.Fprintf(os.Stderr, "dlma-api: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "dlma-api: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	out := os.Stderr
	fmt.Fprintf(out, "dlma-api %s - structured metadata API\n\n", version)
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  dlma-api                 start the server")
	fmt.Fprintln(out, "  dlma-api -genres-refresh refresh the genre table once, then exit")
	fmt.Fprintln(out, "  dlma-api -genres-check   inspect the stored genre table, then exit")
	fmt.Fprintln(out, "  dlma-api -genres-promote apply a quarantined genre table, then exit")
	fmt.Fprintln(out, "  dlma-api -version        print the version")
	fmt.Fprintln(out, "  dlma-api -h              show this help")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Configuration is read from the environment; every setting has a default:")
	for _, line := range []string{
		"  DLMA_ADDR             listen address            (default " + config.DefaultAddr + ")",
		"  AUTH_TOKEN            require Authorization: Bearer <token> (default off)",
		"  PORT                  port only; host comes from DLMA_ADDR",
		"  DLMA_CACHE_TTL        cache lifetime            (default 6h, 0 disables expiry)",
		"  DLMA_CACHE_SIZE       max cached works          (default 2000)",
		"  DLMA_UPSTREAM_RPS     source requests/second    (default 2)",
		"  DLMA_UPSTREAM_RPM     source requests/minute    (default 120)",
		"  DLMA_DESCRIPTION      full|summary|none         (default full)",
		"  DLMA_LOG_LEVEL        debug|info|warn|error     (default info)",
	"  DLMA_UA               outbound User-Agent",
		"  DLMA_DLSITE_FLOOR     dlsite API prefix         (default maniax)",
		"  DLMA_ALLOWED_ORIGINS  CORS allow-list, comma separated (default none)",
		"",
		"  Genre table (a persisted, slowly changing tag catalogue):",
		"  DLMA_CONFIG_DIR             genre table directory         (default ./config)",
		"  DLMA_GENRE_REFRESH           re-check interval              (default 168h)",
		"  DLMA_GENRE_FULL_RESYNC       re-fetch every language after  (default 720h)",
		"  DLMA_GENRE_AUTOREFRESH       background refresher           (default true)",
		"  DLMA_GENRE_FLOORS            floors to crawl                (default all 13)",
		"  DLMA_GENRE_LOCALE_REFRESH    language compared first        (default ja)",
		"  DLMA_GENRE_MAX_ADDED         change limit before quarantine (default 20)",
		"  DLMA_GENRE_MAX_REMOVED_PCT   removal limit, percent         (default 10)",
		"  DLMA_GENRE_PAGE_MIN_ITEMS    truncated-page floor           (default 40)",
		"  DLMA_GENRE_BASE_URL          override the site (testing only)",
	} {
		fmt.Fprintln(out, line)
	}
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Endpoints:")
	fmt.Fprintln(out, "  GET /v1/works/{id}    one work; id like RJ01203791")
	fmt.Fprintln(out, "  GET /v1/works?ids=…   batch, up to 20 identifiers")
	fmt.Fprintln(out, "  GET /v1/genres        genre table with ja/zh/en names")
	fmt.Fprintln(out, "  GET /healthz          liveness")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Query parameters: description=full|summary|none, raw=1, refresh=1")
	fmt.Fprintln(out, "Genre parameters: locale=ja|zh|en, group=, floor=, code=, include_retired=1,")
	fmt.Fprintln(out, "                  refresh=1 (add wait=1 to block until the refresh finishes)")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "One-shot commands:")
	fmt.Fprintln(out, "  -genres-refresh       crawl, guard, and write the table")
	fmt.Fprintln(out, "  -genres-check         print the stored table's state and any candidate")
	fmt.Fprintln(out, "  -genres-promote       replace the live table with a reviewed candidate")
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	// The bind is every interface by default, so an unset token means the service
	// is open to whatever network it sits on. That is a legitimate local setup, not
	// an error, but it must not happen silently.
	if cfg.Token == "" {
		logger.Warn("AUTH_TOKEN is not set; anyone who can reach this port can use it",
			"addr", cfg.Addr)
	}

	// One limiter for the whole process: the source's published budget is per
	// crawler, not per provider instance.
	limiter := httpx.NewLimiter(httpx.LimiterConfig{
		PerSecond: cfg.UpstreamRPS,
		Burst:     cfg.UpstreamBurst,
		PerMinute: cfg.UpstreamRPM,
	})

	client := httpx.NewClient(httpx.Config{
		UserAgent:    cfg.UserAgent,
		Timeout:      cfg.UpstreamTimeout,
		MaxRetries:   cfg.MaxRetries,
		Backoff:      cfg.Backoff,
		MaxBackoff:   cfg.MaxBackoff,
		MaxRedirects: 5,
		Limiter:      limiter,
	})

	registry := core.NewRegistry()
	registry.Register(dlsite.New(client, dlsite.Options{
		Floor:           cfg.DlsiteFloor,
		DescriptionMode: cfg.Description,
	}))

	resolver := service.New(service.Options{
		Registry:  registry,
		CacheSize: cfg.CacheSize,
		CacheTTL:  cfg.CacheTTL,
	})

	genres, err := newGenreRefresher(cfg, client, logger)
	if err != nil {
		return err
	}
	// Load the stored table before listening. A failure here is reported but not
	// fatal: the work endpoints do not depend on the genre table, and refusing to
	// start would turn a table problem into a total outage.
	if _, err := genres.Load(); err != nil {
		logger.Warn("genre table is unusable; /v1/genres will report 503 until it is rebuilt",
			"error", err, "path", genres.StorePath())
	} else if t := genres.Table(); t != nil {
		logger.Info("genre table loaded", "codes", t.LiveCount(), "digest", t.Digest,
			"checked_at", t.CheckedAt)
	} else {
		logger.Info("no genre table yet; it will be fetched in the background")
	}

	stopBackground := startGenreRefresher(cfg, genres, logger)
	defer stopBackground()

	server := httpapi.New(serverOptions(cfg, resolver, genres, logger))

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       cfg.RequestTimeout + 5*time.Second,
		WriteTimeout:      cfg.RequestTimeout + 5*time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	// Bind before announcing, so a port conflict is reported as a startup error
	// rather than a silent background failure.
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Addr, err)
	}

	logger.Info("dlma-api listening",
		"url", "http://"+listener.Addr().String(),
		"version", version,
		"config", cfg.Summary(),
	)

	serveErr := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	case sig := <-stop:
		logger.Info("shutting down", "signal", sig.String())
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	logger.Info("stopped")
	return nil
}

// newLogger builds a text logger at the configured level.
func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}

// serverOptions maps configuration onto the HTTP layer.
//
// It is a function rather than an inline literal so a test can assert that every
// setting actually arrives: a field left out of this mapping silently disables a
// protection, and nothing else in the build would notice.
func serverOptions(cfg config.Config, resolver core.Resolver, genres httpapi.GenreSource, logger *slog.Logger) httpapi.Options {
	return httpapi.Options{
		Resolver:           resolver,
		Logger:             logger,
		Version:            version,
		DescriptionDefault: cfg.Description,

		Token:          cfg.Token,
		AllowedOrigins: cfg.AllowedOrigins,

		Genres:             genres,
		GenreRefresh:       cfg.GenreRefresh,
		GenreFullResync:    cfg.GenreFullResync,
		GenreLocales:       genreLocales(cfg),
		GenreDetectLocale:  genre.Locale(cfg.GenreDetectLocale),
		GenreMaxAdded:      cfg.GenreMaxAdded,
		GenreMaxRemovedPct: cfg.GenreMaxRemovedPct,
	}
}

// ── genre table wiring ──────────────────────────────────────────────────────

// newGenreRefresher builds the refresher from configuration.
func newGenreRefresher(cfg config.Config, client *httpx.Client, logger *slog.Logger) (*genre.Refresher, error) {
	fetcher := genre.NewFetcher(client, genre.FetcherOptions{
		BaseURL: cfg.GenreBaseURL,
		Floors:  cfg.GenreFloors,
		Limits:  genre.ParseLimits{MinItems: cfg.GenrePageMinItems},
	})
	return genre.NewRefresher(genre.RefresherOptions{
		Fetcher: fetcher,
		Store:   genre.NewStore(cfg.ConfigDir),
		Logger:  logger,
	}), nil
}

// genreLocales is the set of languages a refresh should maintain.
func genreLocales(cfg config.Config) []genre.Locale {
	// The detection locale comes first: a refresh fetches it, compares, and only
	// reaches for the others when something changed.
	detect := genre.Locale(cfg.GenreDetectLocale)
	out := []genre.Locale{detect}
	for _, loc := range genre.Locales {
		if loc != detect {
			out = append(out, loc)
		}
	}
	return out
}

// genreRefreshOptions derives the refresh parameters from configuration.
func genreRefreshOptions(cfg config.Config) genre.RefreshOptions {
	return genre.RefreshOptions{
		Locales:            genreLocales(cfg),
		DetectLocale:       genre.Locale(cfg.GenreDetectLocale),
		MaxAdded:           cfg.GenreMaxAdded,
		MaxRemovedPct:      cfg.GenreMaxRemovedPct,
		FullResyncInterval: cfg.GenreFullResync,
	}
}

// startGenreRefresher kicks off the first refresh if the table is missing or
// stale, then re-checks on the configured interval.
//
// The first refresh runs in the background: binding the port must not wait for a
// crawl of thirteen pages, and a cold start should not fail because the site is
// briefly unreachable.
func startGenreRefresher(cfg config.Config, r *genre.Refresher, logger *slog.Logger) func() {
	if !cfg.GenreAutoRefresh || cfg.GenreRefresh <= 0 {
		logger.Info("genre auto-refresh is off; drive it with -genres-refresh or GET /v1/genres?refresh=1")
		return func() {}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)

		opts := genreRefreshOptions(cfg)
		if t := r.Table(); t == nil || t.Stale(time.Now(), cfg.GenreRefresh) {
			runOne(ctx, r, opts, logger, "initial")
		}

		ticker := time.NewTicker(withJitter(cfg.GenreRefresh))
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOne(ctx, r, opts, logger, "scheduled")
			}
		}
	}()

	return func() {
		cancel()
		<-done
	}
}

// runOne performs one refresh and logs the outcome.
func runOne(ctx context.Context, r *genre.Refresher, opts genre.RefreshOptions, logger *slog.Logger, why string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	res := r.Refresh(ctx, opts)
	switch res.Outcome {
	case genre.OutcomeFailed, genre.OutcomeQuarantined:
		logger.Warn("genre refresh needs attention", "trigger", why,
			"outcome", string(res.Outcome), "reason", res.Reason)
	default:
		logger.Info("genre refresh", "trigger", why, "summary", res.Summary())
	}
	for _, w := range res.Warnings {
		logger.Warn("genre refresh warning", "detail", w)
	}
}

// withJitter spreads the refresh across a window so that several machines sharing
// an upstream do not all wake at the same instant. The jitter is deterministic per
// process, which keeps behaviour predictable while still decorrelating instances.
func withJitter(d time.Duration) time.Duration {
	window := d / 10
	if window <= 0 {
		return d
	}
	offset := time.Duration(os.Getpid()%1000) * window / 1000
	return d + offset
}

// runGenreCommand implements the one-shot -genres-* flags.
func runGenreCommand(doRefresh, doCheck, doPromote bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	store := genre.NewStore(cfg.ConfigDir)
	store.CleanTemp()

	switch {
	case doRefresh:
		return genreRefreshOnce(cfg, store, logger)
	case doCheck:
		return genreCheck(cfg, store)
	default:
		return genrePromote(store, logger)
	}
}

func genreRefreshOnce(cfg config.Config, store *genre.Store, logger *slog.Logger) error {
	limiter := httpx.NewLimiter(httpx.LimiterConfig{
		PerSecond: cfg.UpstreamRPS,
		Burst:     cfg.UpstreamBurst,
		PerMinute: cfg.UpstreamRPM,
	})
	client := httpx.NewClient(httpx.Config{
		UserAgent:    cfg.UserAgent,
		Timeout:      cfg.UpstreamTimeout,
		MaxRetries:   cfg.MaxRetries,
		Backoff:      cfg.Backoff,
		MaxBackoff:   cfg.MaxBackoff,
		MaxRedirects: 5,
		Limiter:      limiter,
	})

	fetcher := genre.NewFetcher(client, genre.FetcherOptions{
		BaseURL: cfg.GenreBaseURL,
		Floors:  cfg.GenreFloors,
		Limits:  genre.ParseLimits{MinItems: cfg.GenrePageMinItems},
	})
	r := genre.NewRefresher(genre.RefresherOptions{Fetcher: fetcher, Store: store, Logger: logger})

	if _, err := r.Load(); err != nil {
		return fmt.Errorf("the stored genre table is unusable and will not be overwritten: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	res := r.Refresh(ctx, genreRefreshOptions(cfg))
	fmt.Printf("outcome:  %s\n", res.Outcome)
	if res.Reason != "" {
		fmt.Printf("reason:   %s\n", res.Reason)
	}
	fmt.Printf("locales:  %v\n", res.LocalesFetched)
	fmt.Printf("added:    %d %s\n", len(res.Added), truncateList(res.Added))
	fmt.Printf("removed:  %d %s\n", len(res.Removed), truncateList(res.Removed))
	fmt.Printf("renamed:  %d %s\n", len(res.Renamed), truncateList(res.Renamed))
	fmt.Printf("restored: %d %s\n", len(res.Restored), truncateList(res.Restored))
	fmt.Printf("duration: %s\n", res.Duration.Round(time.Millisecond))
	if t := res.Table; t != nil {
		fmt.Printf("codes:    %d\n", t.LiveCount())
		fmt.Printf("digest:   %s\n", t.Digest)
	}
	for _, w := range res.Warnings {
		fmt.Printf("warning:  %s\n", w)
	}

	switch res.Outcome {
	case genre.OutcomeFailed:
		return fmt.Errorf("refresh failed: %s", res.Reason)
	case genre.OutcomeQuarantined:
		return fmt.Errorf("refresh quarantined (%s); the live table was not changed. "+
			"Review with -genres-check, then apply with -genres-promote or delete %s",
			res.Reason, store.Path(genre.CandidateName))
	}
	return nil
}

func genreCheck(cfg config.Config, store *genre.Store) error {
	fmt.Printf("config dir: %s\n", store.Dir())

	t, err := store.Load()
	if err != nil {
		fmt.Printf("live:     UNUSABLE (%v)\n", err)
	} else if t == nil {
		fmt.Printf("live:     missing\n")
	} else {
		fmt.Printf("live:     %d codes, digest %s\n", t.LiveCount(), t.Digest)
		fmt.Printf("          generated %s, checked %s\n", t.GeneratedAt, t.CheckedAt)
		fmt.Printf("          full sync %s\n", t.LastFullSyncAt)
		fmt.Printf("          stale: %t (interval %s)\n", t.Stale(time.Now(), cfg.GenreRefresh), cfg.GenreRefresh)
	}

	cand, err := store.LoadCandidate()
	if err != nil {
		fmt.Printf("candidate: UNUSABLE (%v)\n", err)
	} else if cand == nil {
		fmt.Printf("candidate: none\n")
	} else {
		fmt.Printf("candidate: %d codes, digest %s, generated %s\n",
			cand.LiveCount(), cand.Digest, cand.GeneratedAt)
		fmt.Printf("           apply with -genres-promote, or delete %s to reject it\n",
			store.Path(genre.CandidateName))
	}

	if t == nil {
		return errors.New("no live genre table; run -genres-refresh")
	}
	return nil
}

func genrePromote(store *genre.Store, logger *slog.Logger) error {
	cand, err := store.LoadCandidate()
	if err != nil {
		return fmt.Errorf("the candidate table is unusable: %w", err)
	}
	if cand == nil {
		return fmt.Errorf("no candidate to promote (%s does not exist)", store.Path(genre.CandidateName))
	}
	// Save re-validates, so a candidate that has drifted since it was written is
	// refused rather than promoted.
	if err := store.Save(cand); err != nil {
		return fmt.Errorf("promote: %w", err)
	}
	logger.Info("candidate promoted", "codes", cand.LiveCount(), "digest", cand.Digest)
	fmt.Printf("promoted %d codes (digest %s); the previous table is at %s\n",
		cand.LiveCount(), cand.Digest, store.Path(genre.PrevName))
	return nil
}

// truncateList renders at most eight identifiers, so a bulk change does not bury
// the rest of the output.
func truncateList(items []string) string {
	const max = 8
	if len(items) == 0 {
		return ""
	}
	if len(items) <= max {
		return "[" + strings.Join(items, " ") + "]"
	}
	return "[" + strings.Join(items[:max], " ") + fmt.Sprintf(" …+%d]", len(items)-max)
}
