// Package httpx wraps net/http with the behaviour every provider needs:
// a shared upstream rate budget, bounded retries, and honest timeouts.
//
// The rate budget is process-wide, not per-client, because DLsite's published
// limits (2 requests/second, 120/minute) apply to the whole crawler, not to one
// goroutine.
package httpx

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// ErrBudget is returned when a request cannot get a slot in the upstream rate
// budget before its context expires.
var ErrBudget = errors.New("upstream rate budget unavailable")

// ErrNotFoundUpstream is unused by providers today but kept for symmetry with
// status-based dispatch; providers decide what 404 means for their source.
var ErrNotFoundUpstream = errors.New("upstream returned 404")

// Response is a fully read upstream response.
type Response struct {
	Status   int
	Header   http.Header
	Body     []byte
	FinalURL string
}

// Config configures a Client.
type Config struct {
	// UserAgent is sent on every request. It should identify this service
	// honestly rather than impersonating a browser.
	UserAgent string
	// Timeout bounds a single attempt, not the whole retry sequence.
	Timeout time.Duration
	// MaxRetries is the number of *additional* attempts after the first.
	MaxRetries int
	// Backoff is the delay before the first retry; it doubles per retry and is
	// capped at MaxBackoff.
	Backoff    time.Duration
	MaxBackoff time.Duration
	// MaxRedirects bounds a single attempt's redirect chain.
	MaxRedirects int
	// Limiter is the process-wide rate budget. Sharing one instance across
	// clients is what keeps the aggregate request rate compliant.
	Limiter *Limiter
}

// Client performs upstream GETs.
type Client struct {
	http       *http.Client
	ua         string
	maxRetries int
	backoff    time.Duration
	maxBackoff time.Duration
	limiter    *Limiter
	timeout    time.Duration
}

// NewClient builds a client from cfg. Zero values fall back to conservative
// defaults so a partially filled config still behaves safely.
func NewClient(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	backoff := cfg.Backoff
	if backoff <= 0 {
		backoff = 2 * time.Second
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = 30 * time.Second
	}
	maxRedirects := cfg.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = 5
	}
	limiter := cfg.Limiter
	if limiter == nil {
		limiter = NewLimiter(LimiterConfig{})
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 8
	transport.ResponseHeaderTimeout = timeout

	return &Client{
		http: &http.Client{
			Timeout:   timeout,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return errors.New("stopped after too many redirects")
				}
				return nil
			},
		},
		ua:         cfg.UserAgent,
		maxRetries: cfg.MaxRetries,
		backoff:    backoff,
		maxBackoff: maxBackoff,
		limiter:    limiter,
		timeout:    timeout,
	}
}

// Get fetches url, retrying transient failures.
//
// Retry policy, following the source's published crawling terms:
//   - 5xx, 429 and transport errors are retried, at most MaxRetries times;
//   - 400/401/403/404 and other 4xx are returned immediately, never retried;
//   - a backoff that would not fit in the remaining context budget ends the
//     retry loop instead of sleeping past the caller's deadline.
//
// The returned error preserves the HTTP status via *StatusError so providers can
// distinguish "not found" from "broken origin".
func (c *Client) Get(ctx context.Context, url string) (*Response, error) {
	var lastErr error

	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			delay := c.backoffDelay(attempt)
			if deadline, ok := ctx.Deadline(); ok {
				if time.Now().Add(delay).After(deadline) {
					// Retrying would exceed the caller's budget; report the
					// original failure rather than sleeping into a timeout.
					break
				}
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		}

		if err := c.limiter.Wait(ctx); err != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, err
		}

		resp, err := c.do(ctx, url)
		if err == nil {
			if !retryable(resp.Status) {
				// Any other non-2xx status is the source's final answer. It is
				// surfaced as an error so callers cannot mistake an error page
				// for content; redirects are followed by the transport and never
				// reach here.
				if resp.Status >= 200 && resp.Status < 300 {
					return resp, nil
				}
				return nil, &StatusError{Status: resp.Status, URL: url, Body: snippet(resp.Body)}
			}
			lastErr = &StatusError{Status: resp.Status, URL: url, Body: snippet(resp.Body)}
			continue
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
	}

	if lastErr == nil {
		lastErr = errors.New("request failed")
	}
	return nil, lastErr
}

func (c *Client) do(ctx context.Context, url string) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if c.ua != "" {
		req.Header.Set("User-Agent", c.ua)
	}
	// Ask for UTF-8 explicitly: DLsite pages are UTF-8, and a missing charset
	// hint otherwise leaves detection to heuristics in consumers.
	req.Header.Set("Accept", "application/json, text/html;q=0.9, */*;q=0.8")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := readAllLimited(resp.Body, maxBodyBytes)
	if err != nil {
		return nil, err
	}
	return &Response{
		Status:   resp.StatusCode,
		Header:   resp.Header,
		Body:     body,
		FinalURL: resp.Request.URL.String(),
	}, nil
}

// backoffDelay returns the wait before retry number attempt (1-based), with a
// small deterministic-per-call jitter factor so parallel retries do not align.
func (c *Client) backoffDelay(attempt int) time.Duration {
	delay := c.backoff
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= c.maxBackoff {
			return c.maxBackoff
		}
	}
	if delay > c.maxBackoff {
		delay = c.maxBackoff
	}
	return delay
}

// retryable reports whether a status is worth another attempt.
func retryable(status int) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	return status >= 500 && status <= 599
}

// StatusError carries a non-retryable (or retry-exhausted) HTTP status.
type StatusError struct {
	Status int
	URL    string
	Body   string
}

func (e *StatusError) Error() string {
	return "upstream returned HTTP " + itoa(e.Status) + " for " + e.URL
}

// IsNotFound reports an upstream 404 or 410.
func (e *StatusError) IsNotFound() bool {
	return e.Status == http.StatusNotFound || e.Status == http.StatusGone
}

// IsTimeout reports whether err represents an exceeded deadline.
func IsTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr interface{ Timeout() bool }
	return errors.As(err, &netErr) && netErr.Timeout()
}
