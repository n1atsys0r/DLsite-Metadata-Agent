// Package config loads service settings from the environment.
//
// Environment variables are used instead of a config file because the service is
// a single process with a dozen knobs and is meant to be run from a shell or a
// container: no extra file format, and no parser dependency.
package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rosystain/dlma-api/internal/genre"
)

// Defaults for every setting.
const (
	// DefaultAddr binds every interface. A loopback default would only protect
	// the local case, which has no threat, while forcing every container
	// deployment to override it; the meaningful boundary is the token.
	DefaultAddr            = "0.0.0.0:8787"
	DefaultCacheTTL        = 6 * time.Hour
	DefaultCacheSize       = 2000
	DefaultUpstreamRPS     = 2.0
	DefaultUpstreamBurst   = 2
	DefaultUpstreamRPM     = 120
	DefaultRequestTimeout  = 30 * time.Second
	DefaultUpstreamTimeout = 15 * time.Second
	DefaultMaxRetries      = 2
	DefaultBackoff         = 30 * time.Second
	DefaultMaxBackoff      = 30 * time.Second
	DefaultDescription     = "full"
	DefaultLogLevel        = "info"
	DefaultDlsiteFloor     = "maniax"
	DefaultUserAgent       = "dlma-api/1.0 (+https://github.com/rosystain/dlma-api)"

	// Genre table. The refresh interval is deliberately long: the genre list
	// changes a handful of times a year, and each refresh costs one crawl of
	// every floor in one language.
	DefaultConfigDir          = "./config"
	DefaultGenreRefresh       = 168 * time.Hour // weekly
	DefaultGenreFullResync    = 720 * time.Hour // monthly
	DefaultGenreAutoRefresh   = true
	DefaultGenreDetectLocale  = "ja"
	DefaultGenreMaxAdded      = 20
	DefaultGenreMaxRemovedPct = 10
	DefaultGenrePageMinItems  = 40
)

// Config is the fully resolved service configuration.
type Config struct {
	Addr string

	CacheTTL  time.Duration
	CacheSize int

	UpstreamRPS   float64
	UpstreamBurst int
	UpstreamRPM   int

	RequestTimeout  time.Duration
	UpstreamTimeout time.Duration
	MaxRetries      int
	Backoff         time.Duration
	MaxBackoff      time.Duration

	Description string
	LogLevel    string
	UserAgent   string
	DlsiteFloor string

	// Token, when non-empty, is required in the Authorization header as
	// "Bearer <token>" on every endpoint except /healthz. This is the security
	// boundary: the default bind is every interface, so an unauthenticated
	// process is usable by anyone who can reach the port.
	Token string
	// AllowedOrigins is the CORS allow-list. Empty means no
	// Access-Control-Allow-Origin header is sent at all, so a page on another
	// origin cannot read a response. A single "*" restores the permissive
	// behaviour and is only appropriate for a loopback bind.
	AllowedOrigins []string

	// ConfigDir holds the persisted genre table. It is the only directory the
	// service writes to, and it never contains user content. The name is
	// deliberately broader than today's use: genre files sit flat in it now, and
	// a future setting that needs to persist something else can join them.
	ConfigDir string
	// GenreRefresh is how often the table is re-checked.
	GenreRefresh time.Duration
	// GenreFullResync is how often every language is re-fetched. It bounds how
	// long a translation-only rename can stay invisible to a single-locale check.
	GenreFullResync time.Duration
	// GenreAutoRefresh enables the background refresher. Off means an external
	// scheduler drives it with -genres-refresh.
	GenreAutoRefresh bool
	// GenreFloors is the set of floors to crawl.
	GenreFloors []string
	// GenreDetectLocale is the language compared first. Only when it changed are
	// the other languages fetched.
	GenreDetectLocale string
	// GenreMaxAdded bounds how many codes may change in one refresh before the
	// result is quarantined instead of applied.
	GenreMaxAdded int
	// GenreMaxRemovedPct bounds the fraction of the table that may disappear in
	// one refresh.
	GenreMaxRemovedPct int
	// GenrePageMinItems is the smallest plausible single-page genre count. It is
	// what catches a truncated page that is otherwise structurally perfect.
	GenrePageMinItems int
	// GenreBaseURL overrides the site the genre pages are read from. It exists so
	// the refresh path can be exercised end to end against a local server; there is
	// no reason to set it in production.
	GenreBaseURL string
}

// Default returns a configuration with every value at its default.
func Default() Config {
	return Config{
		Addr:            DefaultAddr,
		CacheTTL:        DefaultCacheTTL,
		CacheSize:       DefaultCacheSize,
		UpstreamRPS:     DefaultUpstreamRPS,
		UpstreamBurst:   DefaultUpstreamBurst,
		UpstreamRPM:     DefaultUpstreamRPM,
		RequestTimeout:  DefaultRequestTimeout,
		UpstreamTimeout: DefaultUpstreamTimeout,
		MaxRetries:      DefaultMaxRetries,
		Backoff:         DefaultBackoff,
		MaxBackoff:      DefaultMaxBackoff,
		Description:     DefaultDescription,
		LogLevel:        DefaultLogLevel,
		UserAgent:       DefaultUserAgent,
		DlsiteFloor:     DefaultDlsiteFloor,

		// Authentication is off unless a token is configured; startup warns about
		// that, because the bind is every interface.
		Token:          "",
		AllowedOrigins: nil,

		ConfigDir:          DefaultConfigDir,
		GenreRefresh:       DefaultGenreRefresh,
		GenreFullResync:    DefaultGenreFullResync,
		GenreAutoRefresh:   DefaultGenreAutoRefresh,
		GenreFloors:        append([]string(nil), genre.DefaultFloors...),
		GenreDetectLocale:  DefaultGenreDetectLocale,
		GenreMaxAdded:      DefaultGenreMaxAdded,
		GenreMaxRemovedPct: DefaultGenreMaxRemovedPct,
		GenrePageMinItems:  DefaultGenrePageMinItems,
		GenreBaseURL:       "",
	}
}

// Load reads the environment, applies it over the defaults, and validates the
// result. The returned error names the offending variable so a bad deployment
// is obvious from the log line.
func Load() (Config, error) {
	return LoadFrom(os.Getenv)
}

// LoadFrom is Load with an injectable lookup function, for tests.
func LoadFrom(getenv func(string) string) (Config, error) {
	cfg := Default()
	var firstErr error
	fail := func(format string, args ...any) {
		if firstErr == nil {
			firstErr = fmt.Errorf(format, args...)
		}
	}

	if v := strings.TrimSpace(getenv("DLMA_ADDR")); v != "" {
		cfg.Addr = v
	}
	if v := strings.TrimSpace(getenv("PORT")); v != "" {
		// PORT is the convention every container platform injects (Cloud Run,
		// Render, Railway, Heroku). It carries no bind address, so it replaces
		// only the port: the host stays whatever DLMA_ADDR says, which keeps the
		// loopback default intact for a bare-metal run.
		port, err := strconv.Atoi(v)
		if err != nil || port < 1 || port > 65535 {
			fail("PORT must be a TCP port number, got %q", v)
		} else if host, _, splitErr := net.SplitHostPort(cfg.Addr); splitErr != nil {
			fail("PORT cannot be applied to DLMA_ADDR %q: %v", cfg.Addr, splitErr)
		} else {
			cfg.Addr = net.JoinHostPort(host, strconv.Itoa(port))
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_CACHE_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			fail("DLMA_CACHE_TTL: %v", err)
		} else {
			cfg.CacheTTL = d
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_CACHE_SIZE")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			fail("DLMA_CACHE_SIZE must be a non-negative integer, got %q", v)
		} else {
			cfg.CacheSize = n
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_UPSTREAM_RPS")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 {
			fail("DLMA_UPSTREAM_RPS must be a non-negative number, got %q", v)
		} else {
			cfg.UpstreamRPS = f
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_UPSTREAM_BURST")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			fail("DLMA_UPSTREAM_BURST must be a positive integer, got %q", v)
		} else {
			cfg.UpstreamBurst = n
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_UPSTREAM_RPM")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			fail("DLMA_UPSTREAM_RPM must be a non-negative integer, got %q", v)
		} else {
			cfg.UpstreamRPM = n
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_REQUEST_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			fail("DLMA_REQUEST_TIMEOUT must be a positive duration, got %q", v)
		} else {
			cfg.RequestTimeout = d
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_UPSTREAM_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			fail("DLMA_UPSTREAM_TIMEOUT must be a positive duration, got %q", v)
		} else {
			cfg.UpstreamTimeout = d
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_MAX_RETRIES")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			fail("DLMA_MAX_RETRIES must be a non-negative integer, got %q", v)
		} else {
			cfg.MaxRetries = n
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_BACKOFF")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			fail("DLMA_BACKOFF must be a positive duration, got %q", v)
		} else {
			cfg.Backoff = d
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_MAX_BACKOFF")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			fail("DLMA_MAX_BACKOFF must be a positive duration, got %q", v)
		} else {
			cfg.MaxBackoff = d
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_DESCRIPTION")); v != "" {
		switch v {
		case "full", "summary", "none":
			cfg.Description = v
		default:
			fail(`DLMA_DESCRIPTION must be "full", "summary" or "none", got %q`, v)
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_LOG_LEVEL")); v != "" {
		switch v {
		case "debug", "info", "warn", "error":
			cfg.LogLevel = v
		default:
			fail(`DLMA_LOG_LEVEL must be one of debug, info, warn, error, got %q`, v)
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_UA")); v != "" {
		cfg.UserAgent = v
	}
	if v := strings.TrimSpace(getenv("DLMA_DLSITE_FLOOR")); v != "" {
		cfg.DlsiteFloor = v
	}
	// AUTH_TOKEN is the one setting without the DLMA_ prefix. It is a credential,
	// and a generic name makes it less likely to be pasted into a log or a shared
	// compose file that also lists the harmless knobs.
	if v := strings.TrimSpace(getenv("AUTH_TOKEN")); v != "" {
		// A short token is worse than none: it looks like protection and is not.
		// The floor is low enough for a generated secret to pass and high enough
		// to reject "1", "test" and other placeholders.
		if len(v) < 8 {
			fail("AUTH_TOKEN must be at least 8 characters, got %d", len(v))
		} else {
			cfg.Token = v
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_ALLOWED_ORIGINS")); v != "" {
		origins, err := parseOrigins(v)
		if err != nil {
			fail("DLMA_ALLOWED_ORIGINS: %v", err)
		} else {
			cfg.AllowedOrigins = origins
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_CONFIG_DIR")); v != "" {
		cfg.ConfigDir = v
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_REFRESH")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			fail("DLMA_GENRE_REFRESH must be a non-negative duration, got %q", v)
		} else {
			cfg.GenreRefresh = d
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_FULL_RESYNC")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			fail("DLMA_GENRE_FULL_RESYNC must be a non-negative duration, got %q", v)
		} else {
			cfg.GenreFullResync = d
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_AUTOREFRESH")); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			fail("DLMA_GENRE_AUTOREFRESH must be true or false, got %q", v)
		} else {
			cfg.GenreAutoRefresh = on
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_FLOORS")); v != "" {
		floors, err := parseFloors(v)
		if err != nil {
			fail("DLMA_GENRE_FLOORS: %v", err)
		} else {
			cfg.GenreFloors = floors
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_LOCALE_REFRESH")); v != "" {
		loc, err := genre.ParseLocale(v)
		if err != nil {
			fail("DLMA_GENRE_LOCALE_REFRESH: %v", err)
		} else {
			cfg.GenreDetectLocale = string(loc)
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_MAX_ADDED")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			fail("DLMA_GENRE_MAX_ADDED must be a positive integer, got %q", v)
		} else {
			cfg.GenreMaxAdded = n
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_MAX_REMOVED_PCT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			fail("DLMA_GENRE_MAX_REMOVED_PCT must be 0-100, got %q", v)
		} else {
			cfg.GenreMaxRemovedPct = n
		}
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_BASE_URL")); v != "" {
		cfg.GenreBaseURL = v
	}
	if v := strings.TrimSpace(getenv("DLMA_GENRE_PAGE_MIN_ITEMS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			fail("DLMA_GENRE_PAGE_MIN_ITEMS must be a positive integer, got %q", v)
		} else {
			cfg.GenrePageMinItems = n
		}
	}

	if firstErr != nil {
		return cfg, firstErr
	}
	return cfg, nil
}

// Summary renders the effective configuration for the startup log line.
func (c Config) Summary() string {
	return fmt.Sprintf(
		"addr=%s cache_ttl=%s cache_size=%d upstream=%g/s,%d/min timeout=%s desc=%s floor=%s "+
			"config=%s genres=%s/full=%s/auto=%t/detect=%s auth=%s cors=%s",
		c.Addr, c.CacheTTL, c.CacheSize, c.UpstreamRPS, c.UpstreamRPM,
		c.RequestTimeout, c.Description, c.DlsiteFloor,
		c.ConfigDir, c.GenreRefresh, c.GenreFullResync, c.GenreAutoRefresh, c.GenreDetectLocale,
		c.authSummary(), c.corsSummary(),
	)
}

func (c Config) authSummary() string {
	if c.Token == "" {
		return "off"
	}
	return "on"
}

func (c Config) corsSummary() string {
	switch {
	case len(c.AllowedOrigins) == 0:
		return "none"
	case len(c.AllowedOrigins) == 1 && c.AllowedOrigins[0] == "*":
		return "any"
	default:
		return fmt.Sprintf("%d origin(s)", len(c.AllowedOrigins))
	}
}

// parseOrigins splits a comma-separated CORS allow-list.
//
// Entries must be bare origins (scheme://host[:port]) because a browser sends
// exactly that in the Origin header: a path or trailing slash would never match
// and would silently disable CORS for that entry.
func parseOrigins(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		o := strings.TrimSpace(part)
		if o == "" || seen[o] {
			continue
		}
		if o == "*" {
			// An explicit wildcard is allowed, but alone: mixing it with real
			// origins would imply a precision the header cannot express.
			if len(out) > 0 {
				return nil, fmt.Errorf(`"*" cannot be combined with other origins`)
			}
			for _, rest := range parts {
				if r := strings.TrimSpace(rest); r != "" && r != "*" {
					return nil, fmt.Errorf(`"*" cannot be combined with other origins`)
				}
			}
			return []string{"*"}, nil
		}
		scheme, host, ok := strings.Cut(o, "://")
		if !ok || scheme == "" || host == "" {
			return nil, fmt.Errorf("origin %q must look like https://example.com", o)
		}
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Errorf("origin %q must use http or https", o)
		}
		if strings.ContainsAny(host, "/?#") {
			return nil, fmt.Errorf("origin %q must not contain a path, query or fragment", o)
		}
		seen[o] = true
		out = append(out, o)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no origins given")
	}
	return out, nil
}

// parseFloors splits a comma-separated floor list and rejects names the genre
// package does not know, so a typo is a startup error rather than a silent gap in
// the table.
func parseFloors(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	known := make(map[string]bool, len(genre.DefaultFloors))
	for _, f := range genre.DefaultFloors {
		known[f] = true
	}
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		f := strings.TrimSpace(part)
		if f == "" || seen[f] {
			continue
		}
		if !known[f] {
			return nil, fmt.Errorf("unknown floor %q (known: %s)", f, strings.Join(genre.DefaultFloors, ", "))
		}
		seen[f] = true
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no floors given")
	}
	return out, nil
}
