package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func testClient(server *httptest.Server, retries int) *Client {
	return NewClient(Config{
		UserAgent:    "dlma-api-test",
		Timeout:      2 * time.Second,
		MaxRetries:   retries,
		Backoff:      time.Millisecond,
		MaxBackoff:   time.Millisecond,
		MaxRedirects: 3,
		Limiter:      NewLimiter(LimiterConfig{}),
	})
}

func TestGetSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != "dlma-api-test" {
			t.Errorf("User-Agent = %q", got)
		}
		_, _ = w.Write([]byte("hello"))
	}))
	defer server.Close()

	resp, err := testClient(server, 0).Get(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.Status != 200 {
		t.Errorf("status = %d", resp.Status)
	}
	if string(resp.Body) != "hello" {
		t.Errorf("body = %q", resp.Body)
	}
}

func TestRetriesServerErrors(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	_, err := testClient(server, 2).Get(context.Background(), server.URL)
	if err == nil {
		t.Fatal("expected an error")
	}
	if hits.Load() != 3 {
		t.Errorf("attempts = %d, want 3 (1 + 2 retries)", hits.Load())
	}
	statusErr, ok := err.(*StatusError)
	if !ok || statusErr.Status != http.StatusServiceUnavailable {
		t.Errorf("err = %v, want a 503 StatusError", err)
	}
}

func TestRetriesOnceThenSucceeds(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	resp, err := testClient(server, 2).Get(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(resp.Body) != "ok" {
		t.Errorf("body = %q", resp.Body)
	}
	if hits.Load() != 2 {
		t.Errorf("attempts = %d, want 2", hits.Load())
	}
}

func TestDoesNotRetry4xx(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404} {
		var hits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(status)
		}))

		_, err := testClient(server, 3).Get(context.Background(), server.URL)
		server.Close()

		if err == nil {
			t.Fatalf("status %d: expected an error", status)
		}
		if hits.Load() != 1 {
			t.Errorf("status %d: attempts = %d, want 1 (4xx must not be retried)", status, hits.Load())
		}
	}
}

func TestRetriesTooManyRequests(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	if _, err := testClient(server, 2).Get(context.Background(), server.URL); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if hits.Load() != 2 {
		t.Errorf("attempts = %d, want 2", hits.Load())
	}
}

func TestStatusErrorIsNotFound(t *testing.T) {
	cases := map[int]bool{404: true, 410: true, 500: false, 403: false}
	for status, want := range cases {
		err := &StatusError{Status: status}
		if got := err.IsNotFound(); got != want {
			t.Errorf("status %d: IsNotFound = %v, want %v", status, got, want)
		}
	}
}

func TestRespectsContextCancellation(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = w.Write([]byte("late"))
	}))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := testClient(server, 2).Get(ctx, server.URL)
	if err == nil {
		t.Fatal("expected an error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("cancellation took %v, want it to return promptly", elapsed)
	}
}

func TestRedirectLimit(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer server.Close()

	_, err := testClient(server, 0).Get(context.Background(), server.URL)
	if err == nil {
		t.Fatal("expected an error from a redirect loop")
	}
	if hits.Load() > 6 {
		t.Errorf("hits = %d, redirects were not bounded", hits.Load())
	}
}

func TestRetryStopsWhenItWouldExceedDeadline(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := NewClient(Config{
		Timeout:    2 * time.Second,
		MaxRetries: 5,
		// A backoff that cannot fit in the context budget.
		Backoff:    2 * time.Second,
		MaxBackoff: 2 * time.Second,
		Limiter:    NewLimiter(LimiterConfig{}),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	if _, err := client.Get(ctx, server.URL); err == nil {
		t.Fatal("expected an error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %v; it should give up instead of sleeping past the deadline", elapsed)
	}
	if hits.Load() != 1 {
		t.Errorf("attempts = %d, want 1", hits.Load())
	}
}

func TestIsTimeout(t *testing.T) {
	if !IsTimeout(context.DeadlineExceeded) {
		t.Error("DeadlineExceeded should be recognised")
	}
	if IsTimeout(context.Canceled) {
		t.Error("Canceled is not a timeout")
	}
}
