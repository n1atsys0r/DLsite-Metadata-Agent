package config

import (
	"strings"
	"testing"
	"time"
)

// envMap turns a map into a getenv function.
func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestDefaults(t *testing.T) {
	cfg, err := LoadFrom(envMap(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Addr != DefaultAddr {
		t.Errorf("addr = %q", cfg.Addr)
	}
	// The default binds every interface so a container works with no override.
	// The boundary is the token, not the bind: a loopback default would protect
	// only the local case, which has no threat, and break every container.
	if !strings.HasPrefix(cfg.Addr, "0.0.0.0:") {
		t.Errorf("addr = %q, want all interfaces", cfg.Addr)
	}
	if cfg.CacheTTL != DefaultCacheTTL {
		t.Errorf("cache ttl = %v", cfg.CacheTTL)
	}
	if cfg.UpstreamRPS != DefaultUpstreamRPS || cfg.UpstreamRPM != DefaultUpstreamRPM {
		t.Errorf("upstream rate = %v/s, %v/min", cfg.UpstreamRPS, cfg.UpstreamRPM)
	}
	if cfg.Description != "full" {
		t.Errorf("description = %q", cfg.Description)
	}
}

func TestOverrides(t *testing.T) {
	cfg, err := LoadFrom(envMap(map[string]string{
		"DLMA_ADDR":         "0.0.0.0:9000",
		"DLMA_CACHE_TTL":    "30m",
		"DLMA_CACHE_SIZE":   "50",
		"DLMA_UPSTREAM_RPS": "1.5",
		"DLMA_UPSTREAM_RPM": "60",
		"DLMA_DESCRIPTION":  "summary",
		"DLMA_LOG_LEVEL":    "debug",
		"DLMA_UA":           "custom/1.0",
		"DLMA_DLSITE_FLOOR": "books",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}

	if cfg.Addr != "0.0.0.0:9000" {
		t.Errorf("addr = %q", cfg.Addr)
	}
	if cfg.CacheTTL != 30*time.Minute {
		t.Errorf("cache ttl = %v", cfg.CacheTTL)
	}
	if cfg.CacheSize != 50 {
		t.Errorf("cache size = %d", cfg.CacheSize)
	}
	if cfg.UpstreamRPS != 1.5 || cfg.UpstreamRPM != 60 {
		t.Errorf("rate = %v / %v", cfg.UpstreamRPS, cfg.UpstreamRPM)
	}
	if cfg.Description != "summary" {
		t.Errorf("description = %q", cfg.Description)
	}
	if cfg.UserAgent != "custom/1.0" {
		t.Errorf("ua = %q", cfg.UserAgent)
	}
	if cfg.DlsiteFloor != "books" {
		t.Errorf("floor = %q", cfg.DlsiteFloor)
	}
}

func TestInvalidValuesAreRejected(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{"bad ttl", "DLMA_CACHE_TTL", "not-a-duration"},
		{"negative cache size", "DLMA_CACHE_SIZE", "-1"},
		{"bad rps", "DLMA_UPSTREAM_RPS", "fast"},
		{"negative rps", "DLMA_UPSTREAM_RPS", "-3"},
		{"zero burst", "DLMA_UPSTREAM_BURST", "0"},
		{"bad retries", "DLMA_MAX_RETRIES", "-2"},
		{"bad description", "DLMA_DESCRIPTION", "everything"},
		{"bad log level", "DLMA_LOG_LEVEL", "verbose"},
		{"bad timeout", "DLMA_REQUEST_TIMEOUT", "0s"},
		{"bad port", "PORT", "http"},
		{"port out of range", "PORT", "70000"},
		{"short token", "AUTH_TOKEN", "short"},
		{"origin without scheme", "DLMA_ALLOWED_ORIGINS", "app.example"},
		{"origin with path", "DLMA_ALLOWED_ORIGINS", "https://app.example/x"},
		{"bad origin scheme", "DLMA_ALLOWED_ORIGINS", "ftp://app.example"},
		{"wildcard mixed with origin", "DLMA_ALLOWED_ORIGINS", "*,https://app.example"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFrom(envMap(map[string]string{tc.key: tc.value}))
			if err == nil {
				t.Fatalf("expected an error for %s=%s", tc.key, tc.value)
			}
			// The message must name the offending variable.
			if !strings.Contains(err.Error(), tc.key) {
				t.Errorf("error should mention %s, got: %v", tc.key, err)
			}
		})
	}
}

func TestSummaryIsInformative(t *testing.T) {
	cfg := Default()
	summary := cfg.Summary()
	for _, want := range []string{DefaultAddr, "cache_ttl", "upstream"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q should mention %q", summary, want)
		}
	}
}

func TestGenreDefaults(t *testing.T) {
	cfg, err := LoadFrom(envMap(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.ConfigDir != DefaultConfigDir {
		t.Errorf("config dir = %q", cfg.ConfigDir)
	}
	if cfg.GenreRefresh != DefaultGenreRefresh {
		t.Errorf("genre refresh = %v", cfg.GenreRefresh)
	}
	if cfg.GenreFullResync != DefaultGenreFullResync {
		t.Errorf("genre full resync = %v", cfg.GenreFullResync)
	}
	if !cfg.GenreAutoRefresh {
		t.Errorf("auto refresh should be on by default")
	}
	if cfg.GenreDetectLocale != "ja" {
		t.Errorf("detect locale = %q", cfg.GenreDetectLocale)
	}
	if len(cfg.GenreFloors) == 0 {
		t.Errorf("genre floors should default to every known floor")
	}
	// The refresh interval must be slow: the genre list changes a few times a year.
	if cfg.GenreRefresh < 24*time.Hour {
		t.Errorf("genre refresh = %v, want at least a day", cfg.GenreRefresh)
	}
}

func TestGenreOverrides(t *testing.T) {
	cfg, err := LoadFrom(envMap(map[string]string{
		"DLMA_CONFIG_DIR":            "/tmp/dlma",
		"DLMA_GENRE_REFRESH":         "72h",
		"DLMA_GENRE_FULL_RESYNC":     "240h",
		"DLMA_GENRE_AUTOREFRESH":     "false",
		"DLMA_GENRE_FLOORS":          "home, maniax ,home",
		"DLMA_GENRE_LOCALE_REFRESH":  "zh_CN",
		"DLMA_GENRE_MAX_ADDED":       "5",
		"DLMA_GENRE_MAX_REMOVED_PCT": "3",
		"DLMA_GENRE_PAGE_MIN_ITEMS":  "30",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.ConfigDir != "/tmp/dlma" {
		t.Errorf("config dir = %q", cfg.ConfigDir)
	}
	if cfg.GenreRefresh != 72*time.Hour {
		t.Errorf("refresh = %v", cfg.GenreRefresh)
	}
	if cfg.GenreAutoRefresh {
		t.Errorf("auto refresh should be off")
	}
	// Duplicates and spaces are tolerated; order is preserved.
	if len(cfg.GenreFloors) != 2 || cfg.GenreFloors[0] != "home" || cfg.GenreFloors[1] != "maniax" {
		t.Errorf("floors = %v", cfg.GenreFloors)
	}
	if cfg.GenreDetectLocale != "zh" {
		t.Errorf("detect locale = %q, want the canonical form", cfg.GenreDetectLocale)
	}
	if cfg.GenreMaxAdded != 5 || cfg.GenreMaxRemovedPct != 3 || cfg.GenrePageMinItems != 30 {
		t.Errorf("thresholds = %d/%d/%d", cfg.GenreMaxAdded, cfg.GenreMaxRemovedPct, cfg.GenrePageMinItems)
	}
}

func TestGenreInvalidValues(t *testing.T) {
	cases := []struct{ key, value string }{
		{"DLMA_GENRE_REFRESH", "-1h"},
		{"DLMA_GENRE_FULL_RESYNC", "soon"},
		{"DLMA_GENRE_AUTOREFRESH", "maybe"},
		{"DLMA_GENRE_FLOORS", "home,atlantis"},
		{"DLMA_GENRE_FLOORS", " , "},
		{"DLMA_GENRE_LOCALE_REFRESH", "klingon"},
		{"DLMA_GENRE_MAX_ADDED", "0"},
		{"DLMA_GENRE_MAX_REMOVED_PCT", "150"},
		{"DLMA_GENRE_PAGE_MIN_ITEMS", "0"},
	}
	for _, tc := range cases {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			if _, err := LoadFrom(envMap(map[string]string{tc.key: tc.value})); err == nil {
				t.Fatalf("expected %s=%q to be rejected", tc.key, tc.value)
			}
		})
	}
}

func TestSummaryMentionsGenreSettings(t *testing.T) {
	cfg, err := LoadFrom(envMap(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	summary := cfg.Summary()
	for _, want := range []string{"config=", "genres=", "auto=true", "detect=ja"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q does not mention %q", summary, want)
		}
	}
}

func TestAuthDefaults(t *testing.T) {
	cfg, err := LoadFrom(envMap(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	// Authentication is off unless a token is configured, and startup warns.
	if cfg.Token != "" {
		t.Errorf("token = %q, want empty", cfg.Token)
	}
	if summary := cfg.Summary(); !strings.Contains(summary, "auth=off") {
		t.Errorf("summary should report auth=off, got %q", summary)
	}
}

func TestAuthOverride(t *testing.T) {
	cfg, err := LoadFrom(envMap(map[string]string{"AUTH_TOKEN": "a-long-enough-token"}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Token != "a-long-enough-token" {
		t.Errorf("token = %q", cfg.Token)
	}
	// The startup line says auth is on but must never contain the secret itself.
	summary := cfg.Summary()
	if !strings.Contains(summary, "auth=on") {
		t.Errorf("summary should report auth=on, got %q", summary)
	}
	if strings.Contains(summary, cfg.Token) {
		t.Error("summary must never contain the token")
	}
}

func TestCORSDefaults(t *testing.T) {
	cfg, err := LoadFrom(envMap(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	// CORS is closed by default: no header is sent unless origins are listed.
	if len(cfg.AllowedOrigins) != 0 {
		t.Errorf("allowed origins = %v, want none", cfg.AllowedOrigins)
	}
	if summary := cfg.Summary(); !strings.Contains(summary, "cors=none") {
		t.Errorf("summary should report cors=none, got %q", summary)
	}
}

func TestCORSOverrides(t *testing.T) {
	cfg, err := LoadFrom(envMap(map[string]string{
		"DLMA_ALLOWED_ORIGINS": " https://app.example , http://localhost:3000 ",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	want := []string{"https://app.example", "http://localhost:3000"}
	if len(cfg.AllowedOrigins) != len(want) {
		t.Fatalf("origins = %v", cfg.AllowedOrigins)
	}
	for i := range want {
		if cfg.AllowedOrigins[i] != want[i] {
			t.Errorf("origin %d = %q, want %q", i, cfg.AllowedOrigins[i], want[i])
		}
	}
	summary := cfg.Summary()
	if !strings.Contains(summary, "cors=2 origin(s)") {
		t.Errorf("summary should report the origin count, got %q", summary)
	}
}

func TestWildcardOriginAloneIsAllowed(t *testing.T) {
	cfg, err := LoadFrom(envMap(map[string]string{"DLMA_ALLOWED_ORIGINS": "*"}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if len(cfg.AllowedOrigins) != 1 || cfg.AllowedOrigins[0] != "*" {
		t.Fatalf("origins = %v", cfg.AllowedOrigins)
	}
	if summary := cfg.Summary(); !strings.Contains(summary, "cors=any") {
		t.Errorf("summary should report cors=any, got %q", summary)
	}
}

func TestPortOverridesOnlyThePort(t *testing.T) {
	// PORT is what container platforms inject. It must not move the bind address.
	cfg, err := LoadFrom(envMap(map[string]string{"PORT": "9000"}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Addr != "0.0.0.0:9000" {
		t.Errorf("addr = %q, want 0.0.0.0:9000", cfg.Addr)
	}

	// A container image sets DLMA_ADDR=0.0.0.0:8787, and the platform's PORT then
	// decides the port while the host is preserved.
	cfg, err = LoadFrom(envMap(map[string]string{
		"DLMA_ADDR": "0.0.0.0:8787",
		"PORT":      "8080",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Addr != "0.0.0.0:8080" {
		t.Errorf("addr = %q, want 0.0.0.0:8080", cfg.Addr)
	}

	// IPv6 literals survive the rewrite.
	cfg, err = LoadFrom(envMap(map[string]string{
		"DLMA_ADDR": "[::1]:8787",
		"PORT":      "9001",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Addr != "[::1]:9001" {
		t.Errorf("addr = %q, want [::1]:9001", cfg.Addr)
	}
}
