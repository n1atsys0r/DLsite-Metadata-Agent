package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/rosystain/dlma-api/internal/core"
)

// withMiddleware wraps h with the cross-cutting concerns. Order matters:
// recovery is outermost so a panic in any later layer still yields a 500; CORS
// sits outside auth so a browser preflight, which never carries credentials, is
// answered without a 401.
func withMiddleware(h http.Handler, logger *slog.Logger, token string, allowedOrigins []string) http.Handler {
	return recoverer(logger, requestLogger(logger, timeout(30*time.Second, cors(allowedOrigins, auth(token, h)))))
}

// healthPath is exempt from authentication so a platform probe, which cannot
// carry a token, can still tell a running process from a dead one.
const healthPath = "/healthz"

// auth enforces a shared bearer token when one is configured.
//
// The default bind is every interface, so this is the actual boundary between
// the process and the network; an empty token is allowed only because a local run
// with nothing exposed should not need setup, and startup warns when it happens.
func auth(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	// Hashing both sides makes the comparison constant-time regardless of length,
	// so a wrong token of the wrong size leaks nothing beyond "wrong".
	want := sha256.Sum256([]byte(token))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == healthPath {
			next.ServeHTTP(w, r)
			return
		}
		got, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			unauthorized(w, "missing_token")
			return
		}
		gotSum := sha256.Sum256([]byte(got))
		if subtle.ConstantTimeCompare(gotSum[:], want[:]) != 1 {
			unauthorized(w, "invalid_token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// bearerToken extracts the credential from an Authorization header value.
func bearerToken(header string) (string, bool) {
	scheme, value, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	return value, true
}

// unauthorized writes the standard error envelope plus the header a client needs
// to know which scheme to use.
func unauthorized(w http.ResponseWriter, reason string) {
	apiErr := core.NewUnauthorized()
	w.Header().Set("WWW-Authenticate", `Bearer realm="dlma-api", error="`+reason+`"`)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(apiErr.Status)
	body, err := json.Marshal(ErrorResponse{Error: apiErr})
	if err != nil {
		return
	}
	_, _ = w.Write(body)
}

// recoverer converts a panic into a 500 instead of dropping the connection.
func recoverer(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				logger.Error("panic recovered", "path", r.URL.Path, "panic", rec)
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":"internal_error","message":"internal error"}}`))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// statusRecorder captures the status code for logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// requestLogger emits one structured line per request.
func requestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		level := slog.LevelInfo
		if rec.status >= 500 {
			level = slog.LevelError
		}
		logger.Log(r.Context(), level, "http",
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"status", rec.status,
			"duration", time.Since(start).String(),
		)
	})
}

// timeout bounds the whole request, including upstream retries.
//
// The handler still receives the cancelled context, so an in-flight upstream
// request is aborted rather than left running.
func timeout(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// cors applies an allow-list. With no configured origin the header is never sent,
// which means a page on any other origin cannot read a response or spend the
// upstream budget.
//
// A wildcard is honoured only when it was requested explicitly with "*", because
// that is the one case where the operator has said the data is public.
func cors(allowed []string, next http.Handler) http.Handler {
	if len(allowed) == 0 {
		return next
	}
	allowAny := len(allowed) == 1 && allowed[0] == "*"
	set := make(map[string]bool, len(allowed))
	for _, o := range allowed {
		set[o] = true
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		permitted := origin != "" && (allowAny || set[origin])
		if permitted {
			if allowAny {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				// The response now varies by request header, so a shared cache
				// must not serve one origin's answer to another.
				w.Header().Add("Vary", "Origin")
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			// Answer the preflight either way; an origin that is not permitted
			// simply receives no CORS headers and the browser blocks the call.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
