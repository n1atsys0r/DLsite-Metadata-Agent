package main

import (
	"log/slog"
	"testing"

	"github.com/rosystain/dlma-api/internal/config"
)

// TestServerOptionsCarrySecuritySettings pins the one mapping that nothing else
// exercises: the configuration values that decide whether requests are
// authenticated. A field silently dropped here turns the token off without
// failing any other test or log line.
func TestServerOptionsCarrySecuritySettings(t *testing.T) {
	cfg := config.Default()
	cfg.Token = "a-configured-token"
	cfg.AllowedOrigins = []string{"https://app.example"}

	opts := serverOptions(cfg, nil, nil, slog.Default())

	if opts.Token != cfg.Token {
		t.Errorf("token = %q, want the configured value", opts.Token)
	}
	if len(opts.AllowedOrigins) != 1 || opts.AllowedOrigins[0] != "https://app.example" {
		t.Errorf("allowed origins = %v", opts.AllowedOrigins)
	}
}

// TestServerOptionsPreserveEmptyToken makes the opt-out explicit: with no token
// configured the mapping must not invent one.
func TestServerOptionsPreserveEmptyToken(t *testing.T) {
	cfg := config.Default()
	opts := serverOptions(cfg, nil, nil, slog.Default())
	if opts.Token != "" {
		t.Errorf("token = %q, want empty", opts.Token)
	}
}
